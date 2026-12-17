package cache

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// cupClock is a hand-driven monotonic clock with timers; Wall follows it from a fixed epoch.
type cupClock struct {
	mu     sync.Mutex
	now    time.Duration
	epoch  time.Time
	timers []*cupTimer
}

type cupTimer struct {
	at      time.Duration
	f       func()
	stopped bool
	fired   bool
}

var cupEpoch = time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)

func newCupClock() *cupClock { return &cupClock{now: 500 * time.Second, epoch: cupEpoch} }

func (c *cupClock) Mono() time.Duration { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *cupClock) Wall() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.epoch.Add(c.now - 500*time.Second)
}

func (c *cupClock) AfterFunc(d time.Duration, f func()) func() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &cupTimer{at: c.now + d, f: f}
	c.timers = append(c.timers, t)
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		was := !t.stopped && !t.fired
		t.stopped = true
		return was
	}
}

// Advance moves time and fires due timers in order, outside the lock.
func (c *cupClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now += d
	c.mu.Unlock()
	c.fire()
}

// Set moves time to an absolute reading (may go backwards) and fires due timers.
func (c *cupClock) Set(to time.Duration) {
	c.mu.Lock()
	c.now = to
	c.mu.Unlock()
	c.fire()
}

func (c *cupClock) fire() {
	for {
		c.mu.Lock()
		var due *cupTimer
		for _, t := range c.timers {
			if !t.stopped && !t.fired && t.at <= c.now && (due == nil || t.at < due.at) {
				due = t
			}
		}
		if due != nil {
			due.fired = true
		}
		c.mu.Unlock()
		if due == nil {
			return
		}
		due.f()
	}
}

// Pending is the number of timers not yet fired or stopped.
func (c *cupClock) Pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, t := range c.timers {
		if !t.stopped && !t.fired {
			n++
		}
	}
	return n
}

func (c *cupClock) clock() Clock { return Clock{Mono: c.Mono, Wall: c.Wall, AfterFunc: c.AfterFunc} }

// cupPolicy is the home tier of the Python proxy.
var cupHome = Policy{Fresh: 120 * time.Second, Stale: 24 * time.Hour, Timeout: 5 * time.Second}

func cupNew(t testing.TB, clk *cupClock, mutate ...func(*Config)) *Cache[string] {
	t.Helper()
	cfg := Config{Policy: cupHome, Entries: 512, Clock: clk.clock()}
	for _, m := range mutate {
		m(&cfg)
	}
	c := New[string](cfg)
	t.Cleanup(func() {
		c.Close()
		done := make(chan struct{})
		go func() { c.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("cache goroutines did not stop after Close")
		}
		cupNoLeak(t)
	})
	return c
}

// cupSoft is an error with a verdict, standing in for upstream.Error.
type cupSoft struct {
	text string
	v    Verdict
}

func (e *cupSoft) Error() string         { return e.text }
func (e *cupSoft) CacheVerdict() Verdict { return e.v }

var (
	cupUnavailable = &cupSoft{"unavailable", Fallback}
	cupAuth        = &cupSoft{"auth", Revoke}
	cupMissing     = &cupSoft{"missing", Gone}
)

// cupCalls records loader invocations by key, safely.
type cupCalls struct {
	mu sync.Mutex
	l  []string
}

func (c *cupCalls) add(k string) { c.mu.Lock(); c.l = append(c.l, k); c.mu.Unlock() }
func (c *cupCalls) list() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.l...)
}
func (c *cupCalls) count(k string) int {
	n := 0
	for _, v := range c.list() {
		if v == k {
			n++
		}
	}
	return n
}
func (c *cupCalls) sorted() []string { l := c.list(); sort.Strings(l); return l }

// item builds a loader that records its call, optionally waits for gate, then returns val or err.
func (c *cupCalls) item(key, val string, gate <-chan struct{}, err error) Item[string] {
	return Item[string]{Key: key, Load: func(ctx context.Context) (string, error) {
		c.add(key)
		if gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		return val, err
	}}
}

func (c *cupCalls) ok(key, val string) Item[string]        { return c.item(key, val, nil, nil) }
func (c *cupCalls) bad(key string, err error) Item[string] { return c.item(key, "", nil, err) }

func cupGet(t testing.TB, c *Cache[string], items ...Item[string]) map[string]Entry[string] {
	t.Helper()
	got, err := c.Get(context.Background(), items, Forever)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	return got
}

// cupEventually polls cond until it holds; polling is only for observing goroutines, never for ordering.
func cupEventually(t testing.TB, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		runtime.Gosched()
		time.Sleep(time.Millisecond)
	}
}

// cupAsync runs Get in a goroutine.
type cupAsync struct {
	done chan struct{}
	got  map[string]Entry[string]
	err  error
}

func cupGo(c *Cache[string], ctx context.Context, until time.Duration, items ...Item[string]) *cupAsync {
	a := &cupAsync{done: make(chan struct{})}
	go func() {
		defer close(a.done)
		a.got, a.err = c.Get(ctx, items, until)
	}()
	return a
}

func (a *cupAsync) wait(t testing.TB) {
	t.Helper()
	select {
	case <-a.done:
	case <-time.After(5 * time.Second):
		t.Fatal("Get did not return")
	}
}

func (a *cupAsync) finished() bool {
	select {
	case <-a.done:
		return true
	default:
		return false
	}
}

func cupKeys(m map[string]Entry[string]) string {
	k := make([]string, 0, len(m))
	for key := range m {
		k = append(k, key)
	}
	sort.Strings(k)
	return strings.Join(k, ",")
}

func cupWant(t testing.TB, got map[string]Entry[string], key, val string, stale bool) {
	t.Helper()
	e, ok := got[key]
	if !ok || e.Value != val || e.Stale != stale {
		t.Fatalf("%s = %+v present=%v, want %q stale=%v", key, e, ok, val, stale)
	}
}

func cupAbsent(t testing.TB, got map[string]Entry[string], key string) {
	t.Helper()
	if _, ok := got[key]; ok {
		t.Fatalf("%s present: %+v", key, got[key])
	}
}

var _ = fmt.Sprint
var _ = errors.New

// cupCacheGoroutines counts goroutines currently inside a Cache method; no dependency needed.
func cupCacheGoroutines() (int, string) {
	buf := make([]byte, 1<<20)
	buf = buf[:runtime.Stack(buf, true)]
	n := 0
	var found []string
	for _, g := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(g, "cache.(*Cache[") && !strings.Contains(g, "cupCacheGoroutines") {
			n++
			found = append(found, g)
		}
	}
	return n, strings.Join(found, "\n\n")
}

// cupNoLeak fails if a goroutine is still inside the Cache after its owner closed it.
func cupNoLeak(t testing.TB) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		n, stacks := cupCacheGoroutines()
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("%d goroutines leaked inside the cache:\n%s", n, stacks)
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}
