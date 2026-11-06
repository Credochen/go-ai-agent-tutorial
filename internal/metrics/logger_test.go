package metrics_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/metrics"

	"go.opentelemetry.io/otel/trace"
)

func TestLoggerRecordsUsageWithoutSecrets(t *testing.T) {
	var output bytes.Buffer
	logger := metrics.NewLogger(slog.New(slog.NewJSONHandler(&output, nil)))
	logger.Log(context.Background(), metrics.Event{
		TraceID: "trace-1", Operation: "chat", StatusCode: 200,
		Usage: llm.Usage{PromptTokens: 2, CompletionTokens: 3, TotalTokens: 5},
	})
	var record map[string]any
	if err := json.Unmarshal(output.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	if record["trace_id"] != "trace-1" || record["total_tokens"] != float64(5) {
		t.Fatalf("unexpected record: %+v", record)
	}
	if strings.Contains(output.String(), "api_key") || strings.Contains(output.String(), "\"prompt\"") {
		t.Fatalf("log contains sensitive fields: %s", output.String())
	}
}

func TestLoggerUsesTraceIDFromContext(t *testing.T) {
	var output bytes.Buffer
	logger := metrics.NewLogger(slog.New(slog.NewJSONHandler(&output, nil)))
	spanContext := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{1, 2, 3}, SpanID: trace.SpanID{4, 5, 6},
	})
	ctx := trace.ContextWithSpanContext(context.Background(), spanContext)
	logger.Log(ctx, metrics.Event{TraceID: "untrusted-id", Operation: "chat"})
	var record map[string]any
	if err := json.Unmarshal(output.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	if record["trace_id"] != spanContext.TraceID().String() {
		t.Fatalf("trace_id = %q, want %q", record["trace_id"], spanContext.TraceID().String())
	}
}
