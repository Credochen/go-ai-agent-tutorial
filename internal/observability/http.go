package observability

import (
	"net/http"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	if status >= 100 && status < 200 && status != http.StatusSwitchingProtocols {
		w.ResponseWriter.WriteHeader(status)
		return
	}
	if w.status != 0 {
		return
	}
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(data)
}

func (w *statusWriter) Flush() {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *statusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func HTTPMiddleware(next http.Handler) http.Handler {
	if next == nil {
		next = http.NotFoundHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		ctx, span := otel.Tracer("go-ai-agent").Start(ctx, "http.server",
			trace.WithSpanKind(trace.SpanKindServer),
			trace.WithAttributes(
				attribute.String("http.request.method", safeMethod(r.Method)),
				attribute.String("http.route", safeRoute(r.URL.Path)),
			),
		)
		span.SetName("http.server " + safeRoute(r.URL.Path))
		writer := &statusWriter{ResponseWriter: w}
		if traceID := TraceID(ctx); traceID != "" {
			writer.Header().Set("X-Trace-ID", traceID)
		}
		defer func() {
			if recovered := recover(); recovered != nil {
				if writer.status == 0 {
					http.Error(writer, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
					span.SetAttributes(attribute.Int("http.response.status_code", http.StatusInternalServerError))
					FinishKind(span, "panic")
					return
				}
				span.SetAttributes(attribute.Int("http.response.status_code", writer.status))
				FinishKind(span, "panic")
				panic(http.ErrAbortHandler)
			}
			status := writer.status
			if status == 0 {
				status = http.StatusOK
			}
			span.SetAttributes(attribute.Int("http.response.status_code", status))
			kind := ""
			switch {
			case status == http.StatusTooManyRequests:
				kind = "rate_limit"
			case status == http.StatusNotFound:
				kind = "not_found"
			case status >= 500:
				kind = "internal"
			case status >= 400:
				kind = "invalid_request"
			}
			FinishKind(span, kind)
		}()
		next.ServeHTTP(writer, r.WithContext(ctx))
	})
}

func safeMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
		http.MethodPatch, http.MethodDelete, http.MethodOptions:
		return method
	default:
		return "_OTHER"
	}
}

func safeRoute(path string) string {
	switch path {
	case "/chat", "/chat/stream", "/changes", "/api/runs", "/api/tools":
		return path
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) >= 2 && parts[0] == "changes" && parts[1] != "" {
		if len(parts) == 2 {
			return "/changes/{change}"
		}
		if len(parts) == 3 && parts[2] == "approval" {
			return "/changes/{change}/approval"
		}
	}
	if len(parts) >= 3 && parts[0] == "api" && parts[2] != "" {
		if parts[1] == "runs" {
			if len(parts) == 3 {
				return "/api/runs/{run}"
			}
			if len(parts) == 4 && parts[3] == "events" {
				return "/api/runs/{run}/events"
			}
		}
		if parts[1] == "approvals" && len(parts) == 4 && parts[3] == "decision" {
			return "/api/approvals/{approval}/decision"
		}
	}
	return "not_found"
}
