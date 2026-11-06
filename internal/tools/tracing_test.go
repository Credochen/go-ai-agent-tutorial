package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"go-ai-agent/internal/identity"
	"go-ai-agent/internal/observability"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestRegistryTracingCoversOutcomesAndRedactsContent(t *testing.T) {
	for _, test := range []struct {
		name    string
		context func() context.Context
		tool    string
		args    string
		kind    string
	}{
		{name: "success", context: tracedActor, tool: "safe", args: `{"value":"argument-secret-19c"}`},
		{name: "unauthenticated", context: context.Background, tool: "safe", args: `{}`, kind: "unauthenticated"},
		{name: "unknown tool", context: tracedActor, tool: "missing", args: `{}`, kind: "unknown_tool"},
		{name: "permission denied", context: func() context.Context {
			return identity.NewContext(context.Background(), identity.Identity{Subject: "user", TenantID: "tenant"})
		}, tool: "safe", args: `{}`, kind: "permission_denied"},
		{name: "invalid schema", context: tracedActor, tool: "safe", args: `{"value":1}`, kind: "invalid_arguments"},
		{name: "execution error", context: tracedActor, tool: "fails", args: `{"value":"ok"}`, kind: "execution"},
		{name: "output too large", context: tracedActor, tool: "large", args: `{"value":"ok"}`, kind: "output_too_large"},
		{name: "timeout", context: tracedActor, tool: "slow", args: `{"value":"ok"}`, kind: "timeout"},
		{name: "canceled", context: canceledTracedActor, tool: "slow", args: `{"value":"ok"}`, kind: "canceled"},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorder := useToolsRecorder(t)
			registry := NewRegistry(10*time.Millisecond, 16, nil)
			registerTracedTool(t, registry, tracedTool{name: "safe", result: map[string]string{"safe": "ok"}})
			registerTracedTool(t, registry, tracedTool{name: "fails", err: errors.New("tool-error-secret-82e")})
			registerTracedTool(t, registry, tracedTool{name: "large", result: map[string]string{"secret": "tool-output-secret-53a"}})
			registerTracedTool(t, registry, tracedTool{name: "slow", block: true})
			ctx, root := observability.Start(test.context(), "test.root")
			_, err := registry.Execute(ctx, test.tool, json.RawMessage(test.args))
			observability.Finish(root, nil)
			span := findToolSpan(t, recorder.Ended())
			if span.Parent().SpanID() != root.SpanContext().SpanID() {
				t.Fatal("tool span lost parent")
			}
			if test.kind == "" && err != nil {
				t.Fatal(err)
			}
			if test.kind != "" {
				if err == nil {
					t.Fatal("expected tool error")
				}
				if got := toolSpanAttribute(span, "error.kind"); got != test.kind {
					t.Fatalf("error kind = %q, want %q", got, test.kind)
				}
			}
			for _, secret := range []string{"argument-secret-19c", "tool-error-secret-82e", "tool-output-secret-53a"} {
				assertToolSpanSafe(t, span, secret)
			}
		})
	}
}

type tracedTool struct {
	name   string
	result any
	err    error
	block  bool
}

func (t tracedTool) Name() string      { return t.name }
func (tracedTool) Description() string { return "traced test tool" }
func (tracedTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"value":{"type":"string"}},"required":["value"]}`)
}
func (tracedTool) ReadOnly() bool { return true }
func (t tracedTool) Execute(ctx context.Context, _ json.RawMessage) (any, error) {
	if t.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return t.result, t.err
}

func registerTracedTool(t *testing.T, registry *Registry, tool Tool) {
	t.Helper()
	if err := registry.Register(tool, "repo:read"); err != nil {
		t.Fatal(err)
	}
}

func tracedActor() context.Context {
	return identity.NewContext(context.Background(), identity.Identity{
		Subject: "tester", TenantID: "tenant", Permissions: map[string]bool{"repo:read": true},
	})
}

func canceledTracedActor() context.Context {
	ctx, cancel := context.WithCancel(tracedActor())
	cancel()
	return ctx
}

func useToolsRecorder(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		_ = provider.Shutdown(context.Background())
	})
	return recorder
}

func findToolSpan(t *testing.T, spans []sdktrace.ReadOnlySpan) sdktrace.ReadOnlySpan {
	t.Helper()
	for _, span := range spans {
		if span.Name() == "tool.execute" {
			return span
		}
	}
	t.Fatalf("tool.execute span missing: %+v", spans)
	return nil
}

func toolSpanAttribute(span sdktrace.ReadOnlySpan, key string) string {
	for _, item := range span.Attributes() {
		if string(item.Key) == key {
			return fmt.Sprint(item.Value.AsInterface())
		}
	}
	return ""
}

func assertToolSpanSafe(t *testing.T, span sdktrace.ReadOnlySpan, secret string) {
	t.Helper()
	if strings.Contains(span.Status().Description, secret) {
		t.Fatalf("secret entered status: %+v", span)
	}
	for _, item := range span.Attributes() {
		if strings.Contains(fmt.Sprint(item.Value.AsInterface()), secret) {
			t.Fatalf("secret entered attributes: %+v", span)
		}
	}
}
