package observability

import (
	"context"
	"errors"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

func TestStartFinishCreatesSafeParentChildSpans(t *testing.T) {
	recorder := useRecorder(t)
	ctx, root := Start(context.Background(), "http.server", attribute.String("http.route", "/chat"))
	ctx, child := Start(ctx, "llm.chat", attribute.String("llm.model", "mock-model"))
	if got := TraceID(ctx); got != root.SpanContext().TraceID().String() {
		t.Fatalf("TraceID mismatch: %q", got)
	}
	secret := "prompt-secret-7f3f"
	Finish(child, errors.New("upstream body contains "+secret))
	Finish(root, nil)

	spans := recorder.Ended()
	if len(spans) != 2 {
		t.Fatalf("got %d spans, want 2", len(spans))
	}
	if spans[0].Parent().SpanID() != spans[1].SpanContext().SpanID() {
		t.Fatalf("child parent not preserved: %+v", spans)
	}
	for _, span := range spans {
		assertSpanDoesNotContain(t, span, secret)
	}
	if got := spans[0].Status().Description; got != "upstream" {
		t.Fatalf("raw error must map to a stable kind, got %q", got)
	}
}

func TestSetupExtractsAndInjectsW3CTraceContext(t *testing.T) {
	previousTracer := otel.GetTracerProvider()
	previousPropagator := otel.GetTextMapPropagator()
	t.Cleanup(func() {
		otel.SetTracerProvider(previousTracer)
		otel.SetTextMapPropagator(previousPropagator)
	})
	provider, err := Setup("test-service", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	traceID, err := trace.TraceIDFromHex("0102030405060708090a0b0c0d0e0f10")
	if err != nil {
		t.Fatal(err)
	}
	spanID, err := trace.SpanIDFromHex("0102030405060708")
	if err != nil {
		t.Fatal(err)
	}
	remote := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: traceID, SpanID: spanID, TraceFlags: trace.FlagsSampled, Remote: true,
	})
	ctx := trace.ContextWithRemoteSpanContext(context.Background(), remote)
	carrier := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	if carrier.Get("traceparent") == "" {
		t.Fatal("W3C traceparent was not injected")
	}
	extracted := otel.GetTextMapPropagator().Extract(context.Background(), carrier)
	if trace.SpanContextFromContext(extracted).TraceID() != traceID {
		t.Fatal("W3C trace context was not extracted")
	}
}

func assertSpanDoesNotContain(t *testing.T, span sdktrace.ReadOnlySpan, secret string) {
	t.Helper()
	for _, attribute := range span.Attributes() {
		if strings.Contains(attribute.Value.AsString(), secret) {
			t.Fatalf("secret entered span attribute: %+v", attribute)
		}
	}
	if strings.Contains(span.Status().Description, secret) {
		t.Fatalf("secret entered span status: %+v", span)
	}
	for _, event := range span.Events() {
		if strings.Contains(event.Name, secret) {
			t.Fatalf("secret entered span event/status: %+v", span)
		}
		for _, attribute := range event.Attributes {
			if strings.Contains(attribute.Value.AsString(), secret) {
				t.Fatalf("secret entered event attribute: %+v", attribute)
			}
		}
	}
}
