package pair

import (
	"errors"
	"sync"
	"testing"
	"time"
)

// fakeClock is an injected monotonic clock; nothing here reads the real time.
type fakeClock struct {
	mu  sync.Mutex
	now time.Duration
}

func newClock() *fakeClock { return &fakeClock{now: 1000 * time.Second} }

func (c *fakeClock) Now() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now += d
}

// counterReader is a deterministic entropy source that never repeats a byte run.
type counterReader struct {
	mu sync.Mutex
	n  uint64
}

func (r *counterReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range p {
		r.n++
		p[i] = byte(r.n*2654435761>>13) ^ byte(r.n)
	}
	return len(p), nil
}

// failReader fails every read once armed.
type failReader struct {
	mu    sync.Mutex
	armed bool
	inner counterReader
}

func (r *failReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	armed := r.armed
	r.mu.Unlock()
	if armed {
		return 0, errors.New("no entropy")
	}
	return r.inner.Read(p)
}

func (r *failReader) Arm() {
	r.mu.Lock()
	r.armed = true
	r.mu.Unlock()
}

func newStore(t *testing.T, c *fakeClock, mod func(*Config)) *Store {
	t.Helper()
	cfg := Config{Now: c.Now, Rand: &counterReader{}}
	if mod != nil {
		mod(&cfg)
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// pairOne runs a full start/approve/poll/consume and returns the token.
func pairOne(t *testing.T, s *Store, c *fakeClock) string {
	t.Helper()
	st, err := s.Start()
	if err != nil {
		t.Fatal(err)
	}
	n, err := s.Nonce(st.UserCode)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Decide(st.UserCode, n, true); err != nil {
		t.Fatal(err)
	}
	c.Advance(Interval)
	if got := s.Poll(st.DeviceCode); got != Approved {
		t.Fatalf("poll = %v, want approved", got)
	}
	tok, ok := s.Consume(st.DeviceCode)
	if !ok {
		t.Fatal("consume refused")
	}
	return tok
}
