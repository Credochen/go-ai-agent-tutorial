package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	mcpclient "go-ai-agent/internal/mcp"
	"go-ai-agent/internal/observability"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestMCPTracingCoversToolResourcePromptWithoutBodies(t *testing.T) {
	recorder := useMCPRecorder(t)
	host := connectInMemory(t, testActor())
	ctx, root := observability.Start(context.Background(), "test.root")
	result, err := host.CallTool(ctx, &sdk.CallToolParams{
		Name: "get_ticket", Arguments: map[string]any{"ticket_id": "TCK-1001"},
	})
	if err != nil || result.IsError {
		t.Fatalf("CallTool result = %+v, %v", result, err)
	}
	if _, err := host.ReadResource(ctx, &sdk.ReadResourceParams{URI: "ticket://runbook"}); err != nil {
		t.Fatal(err)
	}
	if _, err := host.GetPrompt(ctx, &sdk.GetPromptParams{
		Name: "diagnose_ticket", Arguments: map[string]string{"ticket_id": "TCK-1001"},
	}); err != nil {
		t.Fatal(err)
	}
	observability.Finish(root, nil)
	for _, name := range []string{"mcp.tool.call", "mcp.resource.read", "mcp.prompt.get"} {
		span := findMCPSpan(t, recorder.Ended(), name)
		if span.Parent().SpanID() != root.SpanContext().SpanID() {
			t.Fatalf("%s lost root parent", name)
		}
		assertMCPSpanSafe(t, span, "TCK-1001")
	}
}

func TestMCPAdapterAndRemoteErrorTracing(t *testing.T) {
	recorder := useMCPRecorder(t)
	host := connectInMemory(t, testActor())
	ctx, root := observability.Start(context.Background(), "test.root")
	adapter := mcpclient.NewToolAdapter(host.Session(), &sdk.Tool{Name: "get_ticket"}, true)
	if _, err := adapter.Execute(ctx, json.RawMessage(`{"ticket_id":"TCK-1001"}`)); err != nil {
		t.Fatal(err)
	}
	_, err := host.CallTool(ctx, &sdk.CallToolParams{
		Name: "get_ticket", Arguments: map[string]any{"ticket_id": "TCK-2001"},
	})
	if !errors.Is(err, mcpclient.ErrRemoteTool) {
		t.Fatalf("remote error = %v, want ErrRemoteTool", err)
	}
	observability.Finish(root, nil)
	var adapterSpan, errorSpan bool
	for _, span := range recorder.Ended() {
		if span.Name() != "mcp.tool.call" {
			continue
		}
		if span.Parent().SpanID() != root.SpanContext().SpanID() {
			t.Fatal("MCP span lost root parent")
		}
		if span.Status().Description == "" {
			adapterSpan = true
		} else {
			errorSpan = true
		}
		assertMCPSpanSafe(t, span, "TCK-2001")
		assertMCPSpanSafe(t, span, "tenant-b confidential")
	}
	if !adapterSpan || !errorSpan {
		t.Fatalf("adapter or remote error span missing: adapter=%v error=%v", adapterSpan, errorSpan)
	}
}

func TestMCPTracingOmitsUntrustedToolNames(t *testing.T) {
	recorder := useMCPRecorder(t)
	host := connectInMemory(t, testActor())
	secret := "tool-name-secret-734fa"
	ctx, root := observability.Start(context.Background(), "test.root")
	_, _ = host.CallTool(ctx, &sdk.CallToolParams{Name: secret})
	adapter := mcpclient.NewToolAdapter(host.Session(), &sdk.Tool{Name: secret}, true)
	_, _ = adapter.Execute(ctx, json.RawMessage(`{}`))
	observability.Finish(root, nil)
	for _, span := range recorder.Ended() {
		assertMCPSpanSafe(t, span, secret)
	}
}

func useMCPRecorder(t *testing.T) *tracetest.SpanRecorder {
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

func findMCPSpan(t *testing.T, spans []sdktrace.ReadOnlySpan, name string) sdktrace.ReadOnlySpan {
	t.Helper()
	for _, span := range spans {
		if span.Name() == name {
			return span
		}
	}
	t.Fatalf("span %q missing: %+v", name, spans)
	return nil
}

func assertMCPSpanSafe(t *testing.T, span sdktrace.ReadOnlySpan, secret string) {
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
