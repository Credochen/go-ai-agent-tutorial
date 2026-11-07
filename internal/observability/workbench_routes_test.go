package observability_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"go-ai-agent/internal/observability"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestWorkbenchRoutesUseLowCardinalityTraceNames(t *testing.T) {
	tests := map[string]string{
		"/api/runs":                               "http.server /api/runs",
		"/api/tools":                              "http.server /api/tools",
		"/api/runs/run-secret":                    "http.server /api/runs/{run}",
		"/api/runs/run-secret/events":             "http.server /api/runs/{run}/events",
		"/api/approvals/approval-secret/decision": "http.server /api/approvals/{approval}/decision",
	}
	for path, expected := range tests {
		t.Run(path, func(t *testing.T) {
			recorder := useWorkbenchRecorder(t)
			handler := observability.HTTPMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
			handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil))
			spans := recorder.Ended()
			if len(spans) != 1 || spans[0].Name() != expected {
				t.Fatalf("span = %+v, want %s", spans, expected)
			}
		})
	}
}

func useWorkbenchRecorder(t *testing.T) *tracetest.SpanRecorder {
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
