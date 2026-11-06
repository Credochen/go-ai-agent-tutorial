package llm

import (
	"context"
	"errors"
	"fmt"
	"time"
)

type ErrorKind string

const (
	ErrorInvalidRequest   ErrorKind = "invalid_request"
	ErrorAuthentication   ErrorKind = "authentication"
	ErrorRateLimit        ErrorKind = "rate_limit"
	ErrorTimeout          ErrorKind = "timeout"
	ErrorCanceled         ErrorKind = "canceled"
	ErrorUpstream         ErrorKind = "upstream"
	ErrorProtocol         ErrorKind = "protocol"
	ErrorResponseTooLarge ErrorKind = "response_too_large"
)

type Error struct {
	Op         string
	Kind       ErrorKind
	StatusCode int
	RetryAfter time.Duration
	Err        error
}

func (e *Error) Error() string {
	if e.StatusCode != 0 {
		return fmt.Sprintf("llm %s: %s (status %d): %v", e.Op, e.Kind, e.StatusCode, e.Err)
	}
	return fmt.Sprintf("llm %s: %s: %v", e.Op, e.Kind, e.Err)
}

func (e *Error) Unwrap() error { return e.Err }

func KindOf(err error) ErrorKind {
	var llmErr *Error
	if errors.As(err, &llmErr) {
		return llmErr.Kind
	}
	if errors.Is(err, context.Canceled) {
		return ErrorCanceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrorTimeout
	}
	return ErrorUpstream
}

func Retryable(err error) bool {
	var llmErr *Error
	if !errors.As(err, &llmErr) {
		return false
	}
	return llmErr.Kind == ErrorRateLimit || llmErr.Kind == ErrorTimeout || llmErr.Kind == ErrorUpstream
}
