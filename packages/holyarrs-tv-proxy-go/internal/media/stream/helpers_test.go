package stream

import (
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/media/token"
	"holyarrs-tv-proxy-go/internal/media/transport"
)

// part is one step of a fake body: bytes to hand out, an error to return, or a hook to run.
type part struct {
	data []byte
	gen  int
	err  error
	hook func()
}

// fakeBody plays parts back. Each Read hands out at most what is left of the current data part
// (and at most max bytes, when set), so tests control exactly where reads split.
type fakeBody struct {
	mu        sync.Mutex
	parts     []part
	pending   []byte
	gen       int
	max       int
	reads     int
	deadlines []time.Time
	closed    bool
	closes    int
	block     chan struct{} // when set, a Read with nothing pending waits on it or on Close
	blocked   chan struct{} // closed when a Read starts waiting on block
}

func (b *fakeBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	b.reads++
	for {
		if b.closed {
			b.mu.Unlock()
			return 0, transport.ErrRead
		}
		if b.gen > 0 {
			n := min(len(p), b.gen)
			if b.max > 0 && n > b.max {
				n = b.max
			}
			clear(p[:n])
			b.gen -= n
			b.mu.Unlock()
			return n, nil
		}
		if len(b.pending) > 0 {
			n := copy(p, b.pending)
			if b.max > 0 && n > b.max {
				n = b.max
			}
			b.pending = b.pending[n:]
			b.mu.Unlock()
			return n, nil
		}
		if len(b.parts) == 0 {
			if b.block != nil {
				block := b.block
				if b.blocked != nil {
					close(b.blocked)
					b.blocked = nil
				}
				b.mu.Unlock()
				<-block
				b.mu.Lock()
				continue
			}
			b.mu.Unlock()
			return 0, io.EOF
		}
		next := b.parts[0]
		b.parts = b.parts[1:]
		switch {
		case next.hook != nil:
			b.mu.Unlock()
			next.hook()
			b.mu.Lock()
		case next.err != nil:
			b.mu.Unlock()
			return 0, next.err
		case next.gen > 0:
			b.gen = next.gen
		default:
			b.pending = next.data
		}
	}
}

func (b *fakeBody) SetReadDeadline(t time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.deadlines = append(b.deadlines, t)
	return nil
}

func (b *fakeBody) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closes++
	if !b.closed && b.block != nil {
		close(b.block)
	}
	b.closed = true
	return nil
}

func (b *fakeBody) isClosed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closed
}

func data(s string) part      { return part{data: []byte(s)} }
func bytesPart(p []byte) part { return part{data: p} }
func fail(err error) part     { return part{err: err} }
func hook(f func()) part      { return part{hook: f} }
func repeat(c byte, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = c
	}
	return b
}

// zeros hands out n bytes without holding them all: a part of a long body.
func zeros(n int) part { return part{gen: n} }

// clock is an injected wall clock; nothing here reads the real time.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func newTestClock() *clock { return &clock{now: time.Unix(1_800_000_000, 0)} }

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// held is a live token entry from a real table, and the table to revoke it with.
type held struct {
	table *token.Table
	entry token.Entry
}

type counter struct{ n byte }

func (c *counter) Read(p []byte) (int, error) {
	for i := range p {
		c.n++
		p[i] = c.n
	}
	return len(p), nil
}

func newHeld(t testing.TB) held {
	t.Helper()
	wall := time.Unix(1_800_000_000, 0)
	table, err := token.New(token.Config{Wall: func() time.Time { return wall },
		Mono: func() time.Duration { return time.Hour }, Rand: &counter{}})
	if err != nil {
		t.Fatal(err)
	}
	e, _, err := table.Hold(table.Ticket(), "movie:603", token.Source{URL: "https://rr1.googlevideo.com/v?SECRETURL",
		Expires: wall.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	return held{table: table, entry: e}
}

// spend leaves exactly left bytes in the entry's allowance.
func (h held) spend(left int64) held {
	a := h.entry.Allowance()
	a.Take(a.Left() - left)
	return h
}

// lives is a scripted Live callback: each call pops the next answer (true once the script ends)
// and counts calls.
type lives struct {
	mu     sync.Mutex
	script []bool
	calls  int
}

func (l *lives) Live(token.Entry) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls++
	if len(l.script) == 0 {
		return true
	}
	v := l.script[0]
	l.script = l.script[1:]
	return v
}

func (l *lives) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.calls
}

// sink is the TV side: it records every write and its deadline, and can fail on a given write.
type sink struct {
	mu        sync.Mutex
	writes    [][]byte
	total     int64
	deadlines []time.Time
	failAt    int // 1-based write number to fail; 0 never
	short     bool
	onWrite   func(n int)
}

func (s *sink) Write(p []byte) (int, error) {
	s.mu.Lock()
	n := len(s.writes) + 1
	if s.failAt == n {
		s.mu.Unlock()
		if s.short {
			return len(p) / 2, nil
		}
		return 0, errors.New("SENTINEL write to 10.0.0.1:443 failed")
	}
	s.writes = append(s.writes, append([]byte(nil), p...))
	s.total += int64(len(p))
	hook := s.onWrite
	s.mu.Unlock()
	if hook != nil {
		hook(n)
	}
	return len(p), nil
}

func (s *sink) SetWriteDeadline(t time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deadlines = append(s.deadlines, t)
	return nil
}

func (s *sink) body() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []byte
	for _, w := range s.writes {
		out = append(out, w...)
	}
	return out
}

func (s *sink) sizes() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []int
	for _, w := range s.writes {
		out = append(out, len(w))
	}
	return out
}
