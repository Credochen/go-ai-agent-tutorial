package llm_test

import (
	"context"
	"errors"
	"testing"

	"go-ai-agent/internal/llm"
)

func TestRetryPolicyRetriesUntilSuccess(t *testing.T) {
	attempts := 0
	policy := llm.RetryPolicy{MaxRetries: 2}
	err := policy.Do(context.Background(), func() error {
		attempts++
		if attempts < 3 {
			return &llm.Error{Kind: llm.ErrorRateLimit}
		}
		return nil
	})
	if err != nil || attempts != 3 {
		t.Fatalf("attempts = %d, error = %v", attempts, err)
	}
}

func TestRetryPolicyDoesNotRetryPermanentError(t *testing.T) {
	attempts := 0
	want := &llm.Error{Kind: llm.ErrorAuthentication}
	err := (llm.RetryPolicy{MaxRetries: 3}).Do(context.Background(), func() error {
		attempts++
		return want
	})
	if !errors.Is(err, want) || attempts != 1 {
		t.Fatalf("attempts = %d, error = %v", attempts, err)
	}
}
