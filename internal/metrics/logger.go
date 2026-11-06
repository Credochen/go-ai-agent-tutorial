package metrics

import (
	"context"
	"log/slog"
	"time"

	"go-ai-agent/internal/llm"
	"go-ai-agent/internal/observability"
)

type Event struct {
	TraceID    string
	Operation  string
	Duration   time.Duration
	Usage      llm.Usage
	ErrorKind  llm.ErrorKind
	StatusCode int
}

type Logger struct {
	logger *slog.Logger
}

func NewLogger(logger *slog.Logger) *Logger {
	if logger == nil {
		logger = slog.Default()
	}
	return &Logger{logger: logger}
}

func (l *Logger) Log(ctx context.Context, event Event) {
	if traceID := observability.TraceID(ctx); traceID != "" {
		event.TraceID = traceID
	}
	attrs := []any{
		slog.String("trace_id", event.TraceID),
		slog.String("operation", event.Operation),
		slog.Duration("duration", event.Duration),
		slog.Int("status", event.StatusCode),
		slog.Int("prompt_tokens", event.Usage.PromptTokens),
		slog.Int("completion_tokens", event.Usage.CompletionTokens),
		slog.Int("total_tokens", event.Usage.TotalTokens),
	}
	if event.ErrorKind != "" {
		attrs = append(attrs, slog.String("error_kind", string(event.ErrorKind)))
		l.logger.Error("llm request completed", attrs...)
		return
	}
	l.logger.Info("llm request completed", attrs...)
}
