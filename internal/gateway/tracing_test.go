package gateway_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"go-ai-agent/internal/gateway"
	"go-ai-agent/internal/llm/mock"
	"go-ai-agent/internal/llm/openai"
	"go-ai-agent/internal/observability"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestHTTPMiddlewareTraceIDMatchesChatResponse(t *testing.T) {
	useGatewayTraceRecorder(t)
	handler := observability.HTTPMiddleware(gateway.NewHandler(mock.DefaultChatModel(), nil, testLogger(), 4096))
	response := postChat(t, handler, "/chat", `{"message":"trace"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	var body struct {
		TraceID string `json:"trace_id"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.TraceID == "" || body.TraceID != response.Header().Get("X-Trace-ID") {
		t.Fatalf("response trace ID differs from OTel root: body=%q header=%q", body.TraceID, response.Header().Get("X-Trace-ID"))
	}
}

func TestErrorResponsesUseHTTPRootTraceID(t *testing.T) {
	useGatewayTraceRecorder(t)
	handler := observability.HTTPMiddleware(gateway.NewHandler(mock.DefaultChatModel(), nil, testLogger(), 4096))
	for _, test := range []struct {
		path   string
		method string
	}{
		{path: "/chat", method: http.MethodGet},
		{path: "/missing", method: http.MethodPost},
	} {
		request := httptest.NewRequest(test.method, test.path, nil)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		var body struct {
			TraceID string `json:"trace_id"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body.TraceID == "" || body.TraceID != response.Header().Get("X-Trace-ID") {
			t.Fatalf("error trace ID mismatch: body=%q header=%q", body.TraceID, response.Header().Get("X-Trace-ID"))
		}
	}
}

func TestRealModelSharesHTTPRootTrace(t *testing.T) {
	recorder := useGatewayTraceRecorder(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer server.Close()
	client, err := openai.NewClient(openai.Config{
		BaseURL: server.URL, APIKey: "test-key", Model: "test-model", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := observability.HTTPMiddleware(gateway.NewHandler(client, nil, testLogger(), 4096))
	response := postChat(t, handler, "/chat", `{"message":"trace"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	spans := recorder.Ended()
	var root, chat, attempt sdktrace.ReadOnlySpan
	for _, span := range spans {
		switch span.Name() {
		case "http.server /chat":
			root = span
		case "llm.chat":
			chat = span
		case "llm.chat.attempt":
			attempt = span
		}
	}
	if root == nil || chat == nil || attempt == nil {
		t.Fatalf("real HTTP trace chain missing: %+v", spans)
	}
	if chat.Parent().SpanID() != root.SpanContext().SpanID() ||
		attempt.Parent().SpanID() != chat.SpanContext().SpanID() {
		t.Fatalf("real HTTP parent chain missing: %+v", spans)
	}
}

func useGatewayTraceRecorder(t *testing.T) *tracetest.SpanRecorder {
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
