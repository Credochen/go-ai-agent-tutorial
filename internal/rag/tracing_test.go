package rag_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/llm/mock"
	"go-ai-agent/internal/observability"
	"go-ai-agent/internal/rag"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestRAGTracingUsesCountsWithoutContent(t *testing.T) {
	recorder := useRAGRecorder(t)
	secret := "rag-document-secret-0f52"
	ctx, root := observability.Start(context.Background(), "test.root")
	embedder := mock.Embedder{Dimensions: 8}
	chunks, err := rag.Ingest(ctx, embedder, []rag.Document{{
		ID: "runbook", Version: "v1", TenantID: "tenant-a", Title: "secret", Content: secret,
	}})
	if err != nil {
		t.Fatal(err)
	}
	results, err := rag.NewRetriever(chunks, embedder, nil).Search(ctx, rag.SearchRequest{
		Query: secret, TenantID: "tenant-a", Mode: rag.ModeHybrid, TopK: 1,
	})
	if err != nil || len(results) != 1 {
		t.Fatalf("Search results = %+v, %v", results, err)
	}
	model := mock.NewChatModel(mock.ChatStep{Response: llm.ChatResponse{
		Message: llm.Message{Role: llm.RoleAssistant, Content: "回答 [1]"},
	}})
	if _, err := rag.NewAnswerer(model).Answer(ctx, secret, results); err != nil {
		t.Fatal(err)
	}
	observability.Finish(root, nil)
	for _, name := range []string{"rag.ingest", "rag.search", "rag.answer"} {
		span := findRAGSpan(t, recorder.Ended(), name)
		if span.Parent().SpanID() != root.SpanContext().SpanID() {
			t.Fatalf("%s lost root parent", name)
		}
		assertRAGSpanSafe(t, span, secret)
	}
	if got := ragSpanAttribute(t, recorder.Ended(), "rag.search", "rag.result_count"); got != "1" {
		t.Fatalf("result count = %q, want 1", got)
	}
}

func TestRAGTracingNormalizesUnknownMode(t *testing.T) {
	recorder := useRAGRecorder(t)
	secret := "rag-mode-secret-66fc"
	_, _ = rag.NewRetriever(nil, mock.Embedder{Dimensions: 4}, nil).Search(
		context.Background(), rag.SearchRequest{TenantID: "tenant-a", Mode: rag.Mode(secret)},
	)
	span := findRAGSpan(t, recorder.Ended(), "rag.search")
	if got := ragSpanAttribute(t, recorder.Ended(), "rag.search", "rag.mode"); got != "_unknown" {
		t.Fatalf("rag.mode = %q, want _unknown", got)
	}
	assertRAGSpanSafe(t, span, secret)
}

func useRAGRecorder(t *testing.T) *tracetest.SpanRecorder {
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

func findRAGSpan(t *testing.T, spans []sdktrace.ReadOnlySpan, name string) sdktrace.ReadOnlySpan {
	t.Helper()
	for _, span := range spans {
		if span.Name() == name {
			return span
		}
	}
	t.Fatalf("span %q missing: %+v", name, spans)
	return nil
}

func ragSpanAttribute(t *testing.T, spans []sdktrace.ReadOnlySpan, name, key string) string {
	t.Helper()
	for _, item := range findRAGSpan(t, spans, name).Attributes() {
		if string(item.Key) == key {
			return fmt.Sprint(item.Value.AsInterface())
		}
	}
	return ""
}

func assertRAGSpanSafe(t *testing.T, span sdktrace.ReadOnlySpan, secret string) {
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
