package security

import (
	"sync"
	"time"
)

// RateLimiter implements a fixed-window per-client request rate limiter.
// A limit <= 0 disables rate limiting.
type RateLimiter struct {
	mu          sync.Mutex
	limitPerSec int
	windowStart time.Time
	count       int
}

// NewRateLimiter creates a RateLimiter allowing up to limitPerSec requests per
// second.
func NewRateLimiter(limitPerSec int) *RateLimiter {
	return &RateLimiter{
		limitPerSec: limitPerSec,
	}
}

// Allow reports whether a request arriving at now is within the configured rate.
func (r *RateLimiter) Allow(now time.Time) bool {
	if r == nil || r.limitPerSec <= 0 {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.windowStart.IsZero() || now.Sub(r.windowStart) >= time.Second {
		r.windowStart = now
		r.count = 1
		return true
	}
	if r.count >= r.limitPerSec {
		return false
	}
	r.count++
	return true
}
