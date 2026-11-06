package openai_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go-ai-agent/internal/llm"
	client "go-ai-agent/internal/llm/openai"
	"go-ai-agent/internal/observability"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestChatTracingKeepsRetriesUnderSafeParent(t *testing.T) {
	recorder := useTraceRecorder(t)
	secret := "upstream-secret-chat-91a"
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("traceparent") == "" {
			t.Error("W3C traceparent was not propagated")
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprintf(w, `{"error":{"message":%q}}`, secret)
			return
		}
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q}}],"usage":{"total_tokens":3}}`, secret)
	}))
	defer server.Close()
	client := newClient(server, 1)
	ctx, root := observability.Start(context.Background(), "test.root")
	_, err := client.Chat(ctx, llm.ChatRequest{Messages: []llm.Message{{Role: llm.RoleUser, Content: secret}}})
	if err != nil {
		t.Fatal(err)
	}
	observability.Finish(root, nil)

	spans := recorder.Ended()
	chat := findSpan(t, spans, "llm.chat")
	attempts := 0
	for _, span := range spans {
		assertNoTraceSecret(t, span, secret)
		if span.Name() == "llm.chat.attempt" {
			attempts++
			if span.Parent().SpanID() != chat.SpanContext().SpanID() {
				t.Fatalf("retry escaped llm.chat parent: %+v", span)
			}
		}
	}
	if attempts != 2 {
		t.Fatalf("got %d attempt spans, want 2", attempts)
	}
}

func TestStreamTracingEndsAtEOFAndRedactsChunks(t *testing.T) {
	recorder := useTraceRecorder(t)
	secret := "stream-chunk-secret-37b"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("traceparent") == "" {
			t.Error("W3C traceparent was not propagated")
		}
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\ndata: [DONE]\n\n", secret)
	}))
	defer server.Close()
	ctx, root := observability.Start(context.Background(), "test.root")
	stream, err := newClient(server, 0).Stream(ctx, llm.ChatRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(recorder.Ended()) != 0 {
		t.Fatal("stream span ended before the stream was consumed")
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != io.EOF {
		t.Fatalf("second Recv error = %v, want EOF", err)
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	observability.Finish(root, nil)
	streamSpan := findSpan(t, recorder.Ended(), "llm.stream")
	if streamSpan.Status().Description != "" {
		t.Fatalf("normal EOF marked as error: %+v", streamSpan.Status())
	}
	if streamSpan.Parent().SpanID() != root.SpanContext().SpanID() {
		t.Fatal("stream span lost root parent")
	}
	for _, span := range recorder.Ended() {
		assertNoTraceSecret(t, span, secret)
	}
}

func TestStreamTracingEndsOnProtocolError(t *testing.T) {
	recorder := useTraceRecorder(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "data: {malformed-secret-json}\n\n")
	}))
	defer server.Close()
	stream, err := newClient(server, 0).Stream(context.Background(), llm.ChatRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err == nil {
		t.Fatal("expected malformed stream error")
	}
	_ = stream.Close()
	if got := findSpan(t, recorder.Ended(), "llm.stream").Status().Description; got != "protocol" {
		t.Fatalf("stream error kind = %q, want protocol", got)
	}
	assertNoTraceSecret(t, findSpan(t, recorder.Ended(), "llm.stream"), "malformed-secret-json")
}

func TestStreamTracingEndsOnEarlyClose(t *testing.T) {
	recorder := useTraceRecorder(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "data: {\"choices\":[]}\n\n")
	}))
	defer server.Close()
	stream, err := newClient(server, 0).Stream(context.Background(), llm.ChatRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	if got := findSpan(t, recorder.Ended(), "llm.stream").Status().Description; got != "canceled" {
		t.Fatalf("early close status = %q, want canceled", got)
	}
}

func TestChatTracingRecordsCancellation(t *testing.T) {
	recorder := useTraceRecorder(t)
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := newClient(server, 0).Chat(ctx, llm.ChatRequest{})
	if err == nil {
		t.Fatal("expected cancellation")
	}
	if got := findSpan(t, recorder.Ended(), "llm.chat").Status().Description; got != "canceled" {
		t.Fatalf("chat cancellation status = %q", got)
	}
}

func TestEmbedTracingCreatesSafeAttempt(t *testing.T) {
	recorder := useTraceRecorder(t)
	secret := "embedding-secret-824"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("traceparent") == "" {
			t.Error("embedding traceparent missing")
		}
		fmt.Fprintf(w, `{"data":[{"index":0,"embedding":[0.1]}],"usage":{"total_tokens":2},"model":%q}`, secret)
	}))
	defer server.Close()
	response, err := newClient(server, 0).Embed(context.Background(), llm.EmbedRequest{Input: []string{secret}})
	if err != nil || len(response.Embeddings) != 1 {
		t.Fatalf("Embed response = %+v, %v", response, err)
	}
	spans := recorder.Ended()
	embed := findSpan(t, spans, "llm.embed")
	attempt := findSpan(t, spans, "llm.embed.attempt")
	if attempt.Parent().SpanID() != embed.SpanContext().SpanID() {
		t.Fatal("embedding attempt lost parent")
	}
	for _, span := range spans {
		assertNoTraceSecret(t, span, secret)
	}
}

func TestEmbedTimeoutHasStableErrorKind(t *testing.T) {
	recorder := useTraceRecorder(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(100 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	httpClient := server.Client()
	httpClient.Timeout = 20 * time.Millisecond
	model, err := client.NewClient(client.Config{
		BaseURL: server.URL, APIKey: "test", Model: "test", HTTPClient: httpClient,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = model.Embed(context.Background(), llm.EmbedRequest{Input: []string{"text"}})
	if llm.KindOf(err) != llm.ErrorTimeout || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("embedding timeout = %v, kind = %q", err, llm.KindOf(err))
	}
	if got := findSpan(t, recorder.Ended(), "llm.embed").Status().Description; got != "timeout" {
		t.Fatalf("embedding timeout span = %q", got)
	}
}

func TestResponseBodyTimeoutHasStableErrorKind(t *testing.T) {
	for _, operation := range []string{"chat", "embed"} {
		t.Run(operation, func(t *testing.T) {
			recorder := useTraceRecorder(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.(http.Flusher).Flush()
				time.Sleep(100 * time.Millisecond)
			}))
			defer server.Close()
			httpClient := server.Client()
			httpClient.Timeout = 20 * time.Millisecond
			model, err := client.NewClient(client.Config{
				BaseURL: server.URL, APIKey: "test", Model: "test", HTTPClient: httpClient,
			})
			if err != nil {
				t.Fatal(err)
			}
			if operation == "chat" {
				_, err = model.Chat(context.Background(), llm.ChatRequest{})
			} else {
				_, err = model.Embed(context.Background(), llm.EmbedRequest{Input: []string{"text"}})
			}
			if llm.KindOf(err) != llm.ErrorTimeout || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("body timeout = %v, kind = %q", err, llm.KindOf(err))
			}
			spanName := "llm." + operation
			if got := findSpan(t, recorder.Ended(), spanName).Status().Description; got != "timeout" {
				t.Fatalf("body timeout span = %q", got)
			}
		})
	}
}

func TestStreamTimeoutIsIndependentFromChatTimeout(t *testing.T) {
	recorder := useTraceRecorder(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"first\"}}]}\n\n")
		w.(http.Flusher).Flush()
		time.Sleep(100 * time.Millisecond)
	}))
	defer server.Close()
	model, err := client.NewClient(client.Config{
		BaseURL: server.URL, APIKey: "test", Model: "test", HTTPClient: server.Client(),
		Timeout: 10 * time.Millisecond, StreamTimeout: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := model.Stream(context.Background(), llm.ChatRequest{})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	_, err = stream.Recv()
	if llm.KindOf(err) != llm.ErrorTimeout || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("stream deadline = %v, kind = %q", err, llm.KindOf(err))
	}
	if elapsed := time.Since(started); elapsed < 30*time.Millisecond {
		t.Fatalf("stream inherited shorter chat timeout: %v", elapsed)
	}
	if got := findSpan(t, recorder.Ended(), "llm.stream").Status().Description; got != "timeout" {
		t.Fatalf("stream timeout span = %q", got)
	}
}

func useTraceRecorder(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previousTracer := otel.GetTracerProvider()
	previousPropagator := otel.GetTextMapPropagator()
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(previousTracer)
		otel.SetTextMapPropagator(previousPropagator)
		_ = provider.Shutdown(context.Background())
	})
	return recorder
}

func findSpan(t *testing.T, spans []sdktrace.ReadOnlySpan, name string) sdktrace.ReadOnlySpan {
	t.Helper()
	for _, span := range spans {
		if span.Name() == name {
			return span
		}
	}
	t.Fatalf("span %q not found in %+v", name, spans)
	return nil
}

func assertNoTraceSecret(t *testing.T, span sdktrace.ReadOnlySpan, secret string) {
	t.Helper()
	if strings.Contains(span.Status().Description, secret) {
		t.Fatalf("secret entered span status: %+v", span)
	}
	for _, item := range span.Attributes() {
		if strings.Contains(fmt.Sprint(item.Value.AsInterface()), secret) {
			t.Fatalf("secret entered span attributes: %+v", span)
		}
	}
}
