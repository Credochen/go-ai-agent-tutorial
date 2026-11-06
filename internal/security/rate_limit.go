package security

import (
	"errors"
	"math"
	"net/http"
	"sync"
	"time"
)

type RateLimiter struct {
	mu              sync.Mutex
	capacity        float64
	tokens          float64
	refillPerSecond float64
	last            time.Time
	now             func() time.Time
}

func NewRateLimiter(capacity int, refillPerSecond float64) (*RateLimiter, error) {
	if capacity <= 0 || refillPerSecond <= 0 || math.IsNaN(refillPerSecond) || math.IsInf(refillPerSecond, 0) {
		return nil, errors.New("rate limit capacity and refill rate must be positive")
	}
	return &RateLimiter{
		capacity: float64(capacity), tokens: float64(capacity), refillPerSecond: refillPerSecond,
		last: time.Now(), now: time.Now,
	}, nil
}

func (l *RateLimiter) Allow() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	elapsed := now.Sub(l.last).Seconds()
	if elapsed > 0 {
		l.tokens = min(l.capacity, l.tokens+elapsed*l.refillPerSecond)
		l.last = now
	}
	if l.tokens < 1 {
		return false
	}
	l.tokens--
	return true
}

func RateLimitMiddleware(limiter *RateLimiter, next http.Handler) http.Handler {
	if next == nil {
		next = http.NotFoundHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if limiter == nil || limiter.Allow() {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Retry-After", "1")
		http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
	})
}
