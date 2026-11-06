package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"go-ai-agent/internal/identity"
	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/observability"

	"go.opentelemetry.io/otel/attribute"
)

// Tool implementations must honor Context cancellation; Go cannot forcibly stop an uncooperative Execute call.
type Tool interface {
	Name() string
	Description() string
	Schema() json.RawMessage
	ReadOnly() bool
	Execute(context.Context, json.RawMessage) (any, error)
}

type AuditEvent struct {
	Tool     string
	Subject  string
	TenantID string
	Status   string
	Duration time.Duration
}

type Auditor interface {
	Record(context.Context, AuditEvent)
}

type registryEntry struct {
	tool       Tool
	permission string
}

type Registry struct {
	tools     map[string]registryEntry
	timeout   time.Duration
	maxOutput int
	auditor   Auditor
}

func NewRegistry(timeout time.Duration, maxOutput int, auditor Auditor) *Registry {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if maxOutput <= 0 {
		maxOutput = 64 << 10
	}
	return &Registry{tools: make(map[string]registryEntry), timeout: timeout, maxOutput: maxOutput, auditor: auditor}
}

func (r *Registry) Register(tool Tool, permission string) error {
	if tool == nil || tool.Name() == "" || permission == "" {
		return errors.New("tool and permission are required")
	}
	if _, exists := r.tools[tool.Name()]; exists {
		return fmt.Errorf("tool %q already registered", tool.Name())
	}
	var raw any
	if err := json.Unmarshal(tool.Schema(), &raw); err != nil {
		return fmt.Errorf("invalid schema for %s: %w", tool.Name(), err)
	}
	r.tools[tool.Name()] = registryEntry{tool: tool, permission: permission}
	return nil
}

func (r *Registry) Specs(identity identity.Identity) []llm.ToolSpec {
	names := make([]string, 0, len(r.tools))
	for name, entry := range r.tools {
		if identity.Has(entry.permission) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	specs := make([]llm.ToolSpec, 0, len(names))
	for _, name := range names {
		tool := r.tools[name].tool
		specs = append(specs, llm.ToolSpec{Type: "function", Function: llm.ToolFunctionSpec{
			Name: name, Description: tool.Description(), Parameters: tool.Schema(),
		}})
	}
	return specs
}

func (r *Registry) ReadOnly(name string) bool {
	entry, ok := r.tools[name]
	return ok && entry.tool.ReadOnly()
}

func (r *Registry) Execute(ctx context.Context, name string, args json.RawMessage) (result json.RawMessage, err error) {
	started := time.Now()
	spanToolName := "_unknown"
	if _, registered := r.tools[name]; registered {
		spanToolName = name
	}
	ctx, span := observability.Start(ctx, "tool.execute", attribute.String("tool.name", spanToolName))
	defer func() { observability.FinishKind(span, toolErrorKind(err)) }()
	actor, ok := identity.FromContext(ctx)
	status := "success"
	defer func() {
		if err != nil {
			status = "error"
		}
		if r.auditor != nil {
			r.auditor.Record(ctx, AuditEvent{Tool: name, Subject: actor.Subject, TenantID: actor.TenantID, Status: status, Duration: time.Since(started)})
		}
	}()
	if !ok || actor.Subject == "" || actor.TenantID == "" {
		return nil, &Error{Code: CodeUnauthenticated, Tool: name, Err: errors.New("trusted identity is required")}
	}
	entry, ok := r.tools[name]
	if !ok {
		return nil, &Error{Code: CodeUnknownTool, Tool: name, Err: errors.New("tool is not registered")}
	}
	span.SetAttributes(attribute.Bool("tool.read_only", entry.tool.ReadOnly()))
	if !actor.Has(entry.permission) {
		return nil, &Error{Code: CodePermissionDenied, Tool: name, Err: fmt.Errorf("permission %s is required", entry.permission)}
	}
	if err := validateArguments(entry.tool.Schema(), args); err != nil {
		return nil, &Error{Code: CodeInvalidArguments, Tool: name, Err: err}
	}

	executeCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	value, err := callSafely(executeCtx, entry.tool, args)
	if err != nil {
		code := CodeExecution
		if errors.Is(executeCtx.Err(), context.DeadlineExceeded) {
			code = CodeTimeout
		}
		return nil, &Error{Code: code, Tool: name, Err: err}
	}
	result, err = json.Marshal(value)
	if err != nil {
		return nil, &Error{Code: CodeExecution, Tool: name, Err: err}
	}
	if len(result) > r.maxOutput {
		return nil, &Error{Code: CodeOutputTooLarge, Tool: name, Err: fmt.Errorf("output exceeds %d bytes", r.maxOutput)}
	}
	return result, nil
}

func toolErrorKind(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	var toolErr *Error
	if errors.As(err, &toolErr) {
		switch toolErr.Code {
		case CodeUnauthenticated, CodePermissionDenied, CodeUnknownTool,
			CodeInvalidArguments, CodeTimeout, CodeExecution, CodeOutputTooLarge:
			return string(toolErr.Code)
		}
	}
	return "internal"
}

func callSafely(ctx context.Context, tool Tool, args json.RawMessage) (any, error) {
	type response struct {
		value any
		err   error
	}
	completed := make(chan response, 1)
	go func() {
		var result response
		defer func() {
			if recovered := recover(); recovered != nil {
				result.err = fmt.Errorf("tool panicked: %v", recovered)
			}
			completed <- result
		}()
		result.value, result.err = tool.Execute(ctx, args)
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case result := <-completed:
		return result.value, result.err
	}
}

func (r *Registry) Key(name, args string) string {
	return name + ":" + canonicalJSON(args)
}
