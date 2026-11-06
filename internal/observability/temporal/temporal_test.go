package temporalobs

import (
	"context"
	"errors"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestSafeSpanDropsRawErrorsEventsAndAttributes(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	secret := "temporal-activity-error-secret-3fb"
	_, span := provider.Tracer("test").Start(context.Background(), "RunActivity:SecretActivity")
	wrapped := &safeSpan{Span: span}
	wrapped.SetAttributes(attribute.String("secret", secret))
	wrapped.AddEvent(secret)
	wrapped.RecordError(errors.New(secret))
	wrapped.SetStatus(codes.Error, secret)
	wrapped.End()

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("got %d spans, want 1", len(spans))
	}
	if spans[0].Status().Description != "internal" {
		t.Fatalf("raw Temporal error status = %q", spans[0].Status().Description)
	}
	if len(spans[0].Attributes()) != 0 || len(spans[0].Events()) != 0 {
		t.Fatalf("unsafe Temporal attributes/events were exported: %+v", spans[0])
	}
	for _, event := range spans[0].Events() {
		if strings.Contains(event.Name, secret) {
			t.Fatal("secret entered Temporal event")
		}
	}
	if err := provider.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestSafeSpanPreservesSuccessStatus(t *testing.T) {
	provider := sdktrace.NewTracerProvider()
	_, span := provider.Tracer("test").Start(context.Background(), "RunWorkflow:ChangeWorkflow")
	wrapped := &safeSpan{Span: span}
	wrapped.SetStatus(codes.Ok, "raw-success-description")
	wrapped.SetStatus(codes.Ok, "")
	wrapped.End()
}
