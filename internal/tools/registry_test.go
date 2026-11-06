package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go-ai-agent/internal/identity"
	"go-ai-agent/internal/tools"
)

type fakeTool struct {
	name     string
	readOnly bool
	execute  func(context.Context, json.RawMessage) (any, error)
}

func (t fakeTool) Name() string        { return t.name }
func (t fakeTool) Description() string { return "fake" }
func (t fakeTool) ReadOnly() bool      { return t.readOnly }
func (t fakeTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"value":{"type":"string"}},"required":["value"],"additionalProperties":false}`)
}
func (t fakeTool) Execute(ctx context.Context, args json.RawMessage) (any, error) {
	return t.execute(ctx, args)
}

func actorContext() context.Context {
	return identity.NewContext(context.Background(), identity.Identity{
		Subject: "tester", TenantID: "tenant-a", Permissions: map[string]bool{"ops:read": true},
	})
}

func successfulTool(name string) fakeTool {
	return fakeTool{name: name, readOnly: true, execute: func(context.Context, json.RawMessage) (any, error) {
		return map[string]string{"result": "ok"}, nil
	}}
}

func TestRegistryFiltersSpecsAndExecutes(t *testing.T) {
	registry := tools.NewRegistry(time.Second, 1024, nil)
	if err := registry.Register(successfulTool("b_tool"), "ops:read"); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(successfulTool("a_tool"), "admin:write"); err != nil {
		t.Fatal(err)
	}
	actor, _ := identity.FromContext(actorContext())
	specs := registry.Specs(actor)
	if len(specs) != 1 || specs[0].Function.Name != "b_tool" {
		t.Fatalf("specs = %+v", specs)
	}
	output, err := registry.Execute(actorContext(), "b_tool", json.RawMessage(`{"value":"x"}`))
	if err != nil || !strings.Contains(string(output), "ok") {
		t.Fatalf("output = %s, error = %v", output, err)
	}
}

func TestRegistryRejectsUnsafeCalls(t *testing.T) {
	registry := tools.NewRegistry(time.Second, 1024, nil)
	_ = registry.Register(successfulTool("read"), "ops:read")
	tests := []struct {
		name string
		ctx  context.Context
		tool string
		args string
		code tools.ErrorCode
	}{
		{name: "unauthenticated", ctx: context.Background(), tool: "read", args: `{"value":"x"}`, code: tools.CodeUnauthenticated},
		{name: "unknown", ctx: actorContext(), tool: "missing", args: `{"value":"x"}`, code: tools.CodeUnknownTool},
		{name: "missing argument", ctx: actorContext(), tool: "read", args: "{}", code: tools.CodeInvalidArguments},
		{name: "wrong type", ctx: actorContext(), tool: "read", args: `{"value":1}`, code: tools.CodeInvalidArguments},
		{name: "trailing JSON", ctx: actorContext(), tool: "read", args: "{\"value\":\"x\"} {}", code: tools.CodeInvalidArguments},
		{name: "unknown argument", ctx: actorContext(), tool: "read", args: `{"value":"x","tenant_id":"other"}`, code: tools.CodeInvalidArguments},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := registry.Execute(tt.ctx, tt.tool, json.RawMessage(tt.args))
			var toolErr *tools.Error
			if !errors.As(err, &toolErr) || toolErr.Code != tt.code {
				t.Fatalf("error = %v, want code %s", err, tt.code)
			}
		})
	}

	denied := identity.NewContext(context.Background(), identity.Identity{Subject: "u", TenantID: "t"})
	_, err := registry.Execute(denied, "read", json.RawMessage(`{"value":"x"}`))
	var toolErr *tools.Error
	if !errors.As(err, &toolErr) || toolErr.Code != tools.CodePermissionDenied {
		t.Fatalf("permission error = %v", err)
	}
}

func TestRegistryTimeoutOutputLimitAndAudit(t *testing.T) {
	auditor := &tools.MemoryAuditor{}
	registry := tools.NewRegistry(10*time.Millisecond, 8, auditor)
	var calls atomic.Int32
	_ = registry.Register(fakeTool{name: "slow", execute: func(ctx context.Context, _ json.RawMessage) (any, error) {
		calls.Add(1)
		<-ctx.Done()
		return nil, ctx.Err()
	}}, "ops:read")
	_, err := registry.Execute(actorContext(), "slow", json.RawMessage(`{"value":"x"}`))
	var toolErr *tools.Error
	if !errors.As(err, &toolErr) || toolErr.Code != tools.CodeTimeout {
		t.Fatalf("timeout error = %v", err)
	}

	_ = registry.Register(successfulTool("large"), "ops:read")
	_, err = registry.Execute(actorContext(), "large", json.RawMessage(`{"value":"x"}`))
	if !errors.As(err, &toolErr) || toolErr.Code != tools.CodeOutputTooLarge {
		t.Fatalf("output error = %v", err)
	}
	events := auditor.Events()
	if len(events) != 2 || events[0].Status != "error" || events[0].TenantID != "tenant-a" {
		t.Fatalf("audit events = %+v", events)
	}
	if calls.Load() != 1 {
		t.Fatalf("tool calls = %d", calls.Load())
	}
}

func TestRegistryRecoversPanic(t *testing.T) {
	registry := tools.NewRegistry(time.Second, 1024, nil)
	_ = registry.Register(fakeTool{name: "panic", execute: func(context.Context, json.RawMessage) (any, error) {
		panic("boom")
	}}, "ops:read")
	_, err := registry.Execute(actorContext(), "panic", json.RawMessage(`{"value":"x"}`))
	var toolErr *tools.Error
	if !errors.As(err, &toolErr) || toolErr.Code != tools.CodeExecution {
		t.Fatalf("panic error = %v", err)
	}
}
