// Package ratelimit holds the small limits of the search path, ported from the
// Python proxy: a token bucket on an injected monotonic clock, a non-blocking
// slot pool and a bounded refusal counter. It reads no clock of its own.
package ratelimit

import (
	"math"
	"sync"
	"time"
)

// Bucket is a token bucket: capacity tokens, refilled at rate a second by the
// injected clock. It matches search.Bucket of the Python proxy exactly: the
// stamp always follows the clock, so a clock that goes back gives nothing, and
// refill never exceeds capacity.
type Bucket struct {
	mu       sync.Mutex
	capacity float64
	rate     float64
	now      func() time.Duration
	tokens   float64
	stamp    time.Duration
}

// NewBucket starts full. now is a monotonic reading; nil means a clock that never
// advances (the bucket then never refills). A negative or NaN rate and a
// negative capacity count as zero.
func NewBucket(capacity int, rate float64, now func() time.Duration) *Bucket {
	if now == nil {
		now = func() time.Duration { return 0 }
	}
	if capacity < 0 {
		capacity = 0
	}
	if math.IsNaN(rate) || rate < 0 {
		rate = 0
	}
	b := &Bucket{capacity: float64(capacity), rate: rate, now: now}
	b.tokens, b.stamp = b.capacity, now()
	return b
}

// Take spends one token if one is whole. Cache hits and shared calls must not call it.
func (b *Bucket) Take() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	if elapsed := now - b.stamp; elapsed > 0 {
		b.tokens = math.Min(b.capacity, b.tokens+elapsed.Seconds()*b.rate)
	}
	b.stamp = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
