package observability

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestHTTPMiddlewareCreatesRootAndChild(t *testing.T) {
	recorder := useRecorder(t)
	secret := "request-body-secret-91a2"
	handler := HTTPMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != secret {
			t.Errorf("request body was not preserved: %q, %v", body, err)
		}
		_, child := Start(r.Context(), "llm.chat", attribute.String("llm.model", "mock"))
		Finish(child, errors.New(secret))
		w.WriteHeader(http.StatusBadGateway)
	}))
	request := httptest.NewRequest(http.MethodPost, "/chat?secret="+secret, strings.NewReader(secret))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if response.Header().Get("X-Trace-ID") == "" {
		t.Fatal("root trace ID was not returned")
	}
	spans := recorder.Ended()
	if len(spans) != 2 || spans[0].Parent().SpanID() != spans[1].SpanContext().SpanID() {
		t.Fatalf("HTTP root/child relationship missing: %+v", spans)
	}
	for _, span := range spans {
		assertSpanDoesNotContain(t, span, secret)
	}
	if spans[1].Name() != "http.server /chat" || spans[1].SpanKind() != trace.SpanKindServer {
		t.Fatalf("unexpected root span: %+v", spans[1])
	}
	if got := spanAttribute(spans[1], "http.response.status_code"); got != "502" {
		t.Fatalf("HTTP status missing from root span: %q", got)
	}
}

func TestHTTPMiddlewareEndsSpanAndReturnsGeneric500(t *testing.T) {
	recorder := useRecorder(t)
	handler := HTTPMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("panic-secret-4f0b")
	}))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/chat", nil))
	if response.Code != http.StatusInternalServerError || strings.Contains(response.Body.String(), "panic-secret-4f0b") {
		t.Fatalf("panic response = %d %q", response.Code, response.Body.String())
	}
	spans := recorder.Ended()
	if len(spans) != 1 || spans[0].Status().Description != "panic" {
		t.Fatalf("panic span was not safely closed: %+v", spans)
	}
	if got := spanAttribute(spans[0], "http.response.status_code"); got != "500" {
		t.Fatalf("panic status = %q, want 500", got)
	}
	assertSpanDoesNotContain(t, spans[0], "panic-secret-4f0b")
}

func TestHTTPMiddlewareAbortsCommittedResponseWithoutOriginalPanic(t *testing.T) {
	useRecorder(t)
	handler := HTTPMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		panic("committed-panic-secret")
	}))
	defer func() {
		if recovered := recover(); recovered != http.ErrAbortHandler {
			t.Fatalf("panic = %#v, want http.ErrAbortHandler", recovered)
		}
	}()
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/chat/stream", nil))
}

func TestHTTPMiddlewareAbortsImplicitlyCommittedResponse(t *testing.T) {
	useRecorder(t)
	handler := HTTPMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "partial")
		panic("implicit-write-panic-secret")
	}))
	defer func() {
		if recovered := recover(); recovered != http.ErrAbortHandler {
			t.Fatalf("panic = %#v, want http.ErrAbortHandler", recovered)
		}
	}()
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/chat/stream", nil))
}

func TestHTTPMiddlewarePanicDoesNotLeakToServerLog(t *testing.T) {
	useRecorder(t)
	const secret = "server-log-panic-secret-72ac"
	var logs bytes.Buffer
	server := httptest.NewUnstartedServer(HTTPMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(secret)
	})))
	server.Config.ErrorLog = log.New(&logs, "", 0)
	server.Start()
	defer server.Close()
	response, err := server.Client().Get(server.URL)
	if err == nil {
		_ = response.Body.Close()
	}
	if strings.Contains(logs.String(), secret) {
		t.Fatalf("server log leaked original panic: %s", logs.String())
	}
}

func TestHTTPMiddlewareExtractsRemoteParent(t *testing.T) {
	recorder := useRecorder(t)
	parent := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{1, 2, 3}, SpanID: trace.SpanID{4, 5, 6},
		TraceFlags: trace.FlagsSampled, Remote: true,
	})
	ctx := trace.ContextWithRemoteSpanContext(context.Background(), parent)
	request := httptest.NewRequest(http.MethodPost, "/chat", nil).WithContext(ctx)
	otel.GetTextMapPropagator().Inject(ctx, propagationHeader(request.Header))
	HTTPMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})).ServeHTTP(httptest.NewRecorder(), request)
	spans := recorder.Ended()
	if len(spans) != 1 || spans[0].Parent().TraceID() != parent.TraceID() {
		t.Fatalf("remote parent not preserved: %+v", spans)
	}
}

func TestHTTPMiddlewarePreservesStreaming(t *testing.T) {
	recorder := useRecorder(t)
	handler := HTTPMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		fmt.Fprint(w, "data: safe\n\n")
		flusher.Flush()
	}))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/chat/stream", nil))
	if response.Code != http.StatusOK || response.Body.String() != "data: safe\n\n" || !response.Flushed {
		t.Fatalf("streaming response changed: code=%d body=%q flushed=%v", response.Code, response.Body.String(), response.Flushed)
	}
	if got := spanAttribute(recorder.Ended()[0], "http.response.status_code"); got != "200" {
		t.Fatalf("stream status missing: %q", got)
	}
}

func TestHTTPMiddlewareHandlesInformationalAndErrorStatuses(t *testing.T) {
	t.Run("early hints", func(t *testing.T) {
		recorder := useRecorder(t)
		writer := &statusCaptureWriter{header: http.Header{}}
		HTTPMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusEarlyHints)
			w.WriteHeader(http.StatusNoContent)
			w.WriteHeader(http.StatusOK)
		})).ServeHTTP(writer, httptest.NewRequest(http.MethodPost, "/chat", nil))
		if fmt.Sprint(writer.statuses) != "[103 204]" {
			t.Fatalf("informational/final statuses changed: %v", writer.statuses)
		}
		if got := spanAttribute(recorder.Ended()[0], "http.response.status_code"); got != "204" {
			t.Fatalf("final status not recorded: %q", got)
		}
	})

	for _, test := range []struct {
		status int
		kind   string
	}{
		{status: http.StatusNotFound, kind: "not_found"},
		{status: http.StatusMethodNotAllowed, kind: "invalid_request"},
		{status: http.StatusTooManyRequests, kind: "rate_limit"},
		{status: http.StatusInternalServerError, kind: "internal"},
	} {
		t.Run(fmt.Sprint(test.status), func(t *testing.T) {
			recorder := useRecorder(t)
			HTTPMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.status)
			})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/unknown", nil))
			span := recorder.Ended()[0]
			if got := spanAttribute(span, "http.response.status_code"); got != fmt.Sprint(test.status) {
				t.Fatalf("status = %q, want %d", got, test.status)
			}
			if got := spanAttribute(span, "error.kind"); got != test.kind {
				t.Fatalf("error kind = %q, want %q", got, test.kind)
			}
		})
	}
}

func TestHTTPMiddlewareConcurrentRequestsStayIsolated(t *testing.T) {
	recorder := useRecorder(t)
	handler := HTTPMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, child := Start(r.Context(), "work")
		Finish(child, nil)
		w.WriteHeader(http.StatusNoContent)
	}))
	const requests = 16
	var wait sync.WaitGroup
	traceIDs := make(chan string, requests)
	for i := 0; i < requests; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/chat", nil))
			traceIDs <- response.Header().Get("X-Trace-ID")
		}()
	}
	wait.Wait()
	close(traceIDs)
	unique := map[string]bool{}
	for traceID := range traceIDs {
		unique[traceID] = true
	}
	if len(unique) != requests || len(recorder.Ended()) != requests*2 {
		t.Fatalf("concurrent traces mixed: ids=%d spans=%d", len(unique), len(recorder.Ended()))
	}
}

type statusCaptureWriter struct {
	header   http.Header
	statuses []int
}

func (w *statusCaptureWriter) Header() http.Header { return w.header }
func (w *statusCaptureWriter) Write(data []byte) (int, error) {
	return len(data), nil
}
func (w *statusCaptureWriter) WriteHeader(status int) {
	w.statuses = append(w.statuses, status)
}

func spanAttribute(span sdktrace.ReadOnlySpan, key attribute.Key) string {
	for _, item := range span.Attributes() {
		if item.Key == key {
			return fmt.Sprint(item.Value.AsInterface())
		}
	}
	return ""
}

func propagationHeader(header http.Header) propagation.HeaderCarrier {
	return propagation.HeaderCarrier(header)
}

func useRecorder(t *testing.T) *tracetest.SpanRecorder {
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
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return recorder
}
