package observability

import (
	"context"
	"errors"

	"go-ai-agent/internal/llm"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

func Setup(serviceName string, exporter sdktrace.SpanExporter) (*sdktrace.TracerProvider, error) {
	if serviceName == "" {
		serviceName = "go-ai-agent"
	}
	options := []sdktrace.TracerProviderOption{
		sdktrace.WithResource(resource.NewSchemaless(attribute.String("service.name", serviceName))),
	}
	if exporter != nil {
		options = append(options, sdktrace.WithBatcher(exporter))
	}
	provider := sdktrace.NewTracerProvider(options...)
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	return provider, nil
}

func Start(
	ctx context.Context,
	operation string,
	attributes ...attribute.KeyValue,
) (context.Context, trace.Span) {
	return otel.Tracer("go-ai-agent").Start(ctx, operation, trace.WithAttributes(attributes...))
}

func Finish(span trace.Span, err error) {
	if err == nil {
		FinishKind(span, "")
		return
	}
	kind := string(llm.KindOf(err))
	if errors.Is(err, context.Canceled) {
		kind = string(llm.ErrorCanceled)
	} else if errors.Is(err, context.DeadlineExceeded) {
		kind = string(llm.ErrorTimeout)
	}
	FinishKind(span, kind)
}

func FinishKind(span trace.Span, kind string) {
	if span == nil {
		return
	}
	kind = safeKind(kind)
	if kind == "" {
		span.SetStatus(codes.Ok, "")
	} else {
		span.SetAttributes(attribute.String("error.kind", kind))
		span.SetStatus(codes.Error, kind)
	}
	span.End()
}

func TraceID(ctx context.Context) string {
	spanContext := trace.SpanContextFromContext(ctx)
	if !spanContext.TraceID().IsValid() {
		return ""
	}
	return spanContext.TraceID().String()
}

func safeKind(kind string) string {
	switch kind {
	case "":
		return ""
	case "invalid_request", "authentication", "rate_limit", "timeout", "canceled",
		"upstream", "protocol", "response_too_large", "permission_denied",
		"unauthenticated", "unknown_tool", "invalid_schema", "invalid_arguments", "output_too_large",
		"tool_execution", "execution", "not_found", "panic", "internal":
		return kind
	default:
		return "internal"
	}
}
