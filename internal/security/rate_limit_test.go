package security

import (
	"math"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRateLimiterRejectsNonFiniteRefill(t *testing.T) {
	for _, refill := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, err := NewRateLimiter(1, refill); err == nil {
			t.Fatalf("refill %v was accepted", refill)
		}
	}
}

func TestRateLimiterBoundsRequestsAndRefills(t *testing.T) {
	limiter, err := NewRateLimiter(2, 10)
	if err != nil {
		t.Fatal(err)
	}
	current := time.Unix(100, 0)
	limiter.now = func() time.Time { return current }
	limiter.last = current
	if !limiter.Allow() || !limiter.Allow() || limiter.Allow() {
		t.Fatal("token bucket did not enforce its capacity")
	}
	current = current.Add(100 * time.Millisecond)
	if !limiter.Allow() {
		t.Fatal("token bucket did not refill")
	}
}

func TestRateLimiterConcurrentAllowDoesNotOversell(t *testing.T) {
	limiter, err := NewRateLimiter(8, 0.001)
	if err != nil {
		t.Fatal(err)
	}
	var allowed atomic.Int32
	var wait sync.WaitGroup
	for i := 0; i < 64; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			if limiter.Allow() {
				allowed.Add(1)
			}
		}()
	}
	wait.Wait()
	if allowed.Load() != 8 {
		t.Fatalf("concurrent allowed = %d, want 8", allowed.Load())
	}
}

func TestRateLimitMiddlewareReturnsGeneric429(t *testing.T) {
	limiter, err := NewRateLimiter(1, 0.001)
	if err != nil {
		t.Fatal(err)
	}
	handler := RateLimitMiddleware(limiter, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	if response := httptest.NewRecorder(); true {
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/chat", nil))
		if response.Code != http.StatusNoContent {
			t.Fatalf("first request status = %d", response.Code)
		}
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/chat", nil))
	if response.Code != http.StatusTooManyRequests || response.Body.String() != "rate limit exceeded\n" {
		t.Fatalf("429 response = %d %q", response.Code, response.Body.String())
	}
}
