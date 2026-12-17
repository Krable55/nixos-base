package token

import (
	"sync"
	"time"
)

// fakeClock is an injected wall + monotonic clock; nothing here reads the real time.
type fakeClock struct {
	mu   sync.Mutex
	mono time.Duration
	wall time.Time
}

func newClock() *fakeClock {
	return &fakeClock{mono: 1000 * time.Second, wall: time.Unix(1_700_000_000, 0)}
}

func (c *fakeClock) Mono() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mono
}

func (c *fakeClock) Wall() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.wall
}

// Advance moves both clocks together.
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mono += d
	c.wall = c.wall.Add(d)
}

// counterReader is a deterministic entropy source: each 24-byte block is its counter.
type counterReader struct {
	mu sync.Mutex
	n  uint64
}

func (r *counterReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range p {
		p[i] = byte(r.n >> (8 * uint(i%8)))
		if i%8 == 7 {
			r.n++
		}
	}
	if len(p)%8 != 0 {
		r.n++
	}
	return len(p), nil
}
