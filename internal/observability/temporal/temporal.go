package temporalobs

import (
	"context"

	temporalotel "go.temporal.io/sdk/contrib/opentelemetry"
	"go.temporal.io/sdk/interceptor"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

func NewTracingInterceptor() (interceptor.Interceptor, error) {
	return temporalotel.NewTracingInterceptor(temporalotel.TracerOptions{
		DisableBaggage:    true,
		TextMapPropagator: propagation.TraceContext{},
		SpanStarter: func(
			ctx context.Context,
			tracer trace.Tracer,
			name string,
			options ...trace.SpanStartOption,
		) trace.Span {
			_, span := tracer.Start(ctx, name, options...)
			return &safeSpan{Span: span}
		},
	})
}

type safeSpan struct {
	trace.Span
}

func (s *safeSpan) SetAttributes(...attribute.KeyValue) {}

func (s *safeSpan) AddEvent(string, ...trace.EventOption) {}

func (s *safeSpan) RecordError(error, ...trace.EventOption) {}

func (s *safeSpan) SetStatus(code codes.Code, description string) {
	if code == codes.Error {
		description = "internal"
	} else {
		description = ""
	}
	s.Span.SetStatus(code, description)
}
