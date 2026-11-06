package llm

import (
	"context"
	"errors"
	"math/rand"
	"time"
)

type RetryPolicy struct {
	MaxRetries int
	BaseDelay  time.Duration
	MaxDelay   time.Duration
	Rand       *rand.Rand
}

func (p RetryPolicy) Do(ctx context.Context, operation func() error) error {
	for attempt := 0; ; attempt++ {
		err := operation()
		if err == nil || attempt >= p.MaxRetries || !Retryable(err) {
			return err
		}

		delay := p.delay(attempt)
		var llmErr *Error
		if errors.As(err, &llmErr) && llmErr.RetryAfter > 0 {
			delay = llmErr.RetryAfter
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (p RetryPolicy) delay(attempt int) time.Duration {
	if p.BaseDelay <= 0 {
		return 0
	}
	maxDelay := p.MaxDelay
	if maxDelay <= 0 {
		maxDelay = 2 * time.Second
	}
	delay := p.BaseDelay << attempt
	if delay > maxDelay || delay < p.BaseDelay {
		delay = maxDelay
	}
	if p.Rand == nil {
		return time.Duration(rand.Int63n(int64(delay) + 1))
	}
	return time.Duration(p.Rand.Int63n(int64(delay) + 1))
}
