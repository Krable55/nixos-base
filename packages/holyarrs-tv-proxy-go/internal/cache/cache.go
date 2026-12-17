// Package cache is the fresh/stale shared cache of the HolyArrs proxy, a direct
// port of proxy.Catalog (cached, fly, settle, stale) from the Python proxy.
//
// A key has at most one call in flight, shared by every caller that wants it.
// Answers come in tiers: fresh (age < Fresh, served without a call) and stale
// (age <= Stale, served when a call fails or runs out of time). Clocks and timers
// are injected; the package starts no goroutine of its own except one per flight
// and never reads the global clock unless the caller leaves the Clock empty.
package cache

import (
	"container/list"
	"context"
	"errors"
	"sync"
	"time"
)

// Verdict says what a failed call means for the entry it was refreshing.
type Verdict int

const (
	// Propagate: a bug or unknown failure. Every waiter gets the error; nothing is kept
	// or evicted (Python: any non-UpstreamError exception).
	Propagate Verdict = iota
	// Fallback: an outage. Serve the stale value, if there is one (Python: UpstreamError).
	Fallback
	// Revoke: the key was refused. Evict the entry so it cannot be served as stale
	// either, then serve nothing (Python: UpstreamError kind "auth").
	Revoke
	// Gone: the thing does not exist upstream (Python: explore.Missing). Evict, even if
	// a newer call replaced this one, and give every waiter the error.
	Gone
)

// Verdicted is implemented by errors that know their verdict.
type Verdicted interface {
	error
	CacheVerdict() Verdict
}

type verdictError struct {
	err error
	v   Verdict
}

func (e *verdictError) Error() string         { return e.err.Error() }
func (e *verdictError) Unwrap() error         { return e.err }
func (e *verdictError) CacheVerdict() Verdict { return e.v }

// WithVerdict attaches a verdict to err without changing its text or identity (errors.Is, As).
func WithVerdict(err error, v Verdict) error {
	if err == nil {
		return nil
	}
	return &verdictError{err: err, v: v}
}

func classify(err error) (v Verdict) {
	defer func() {
		if recover() != nil {
			v = Propagate
		}
	}()
	var vd Verdicted
	if errors.As(err, &vd) {
		return vd.CacheVerdict()
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return Fallback
	}
	return Propagate
}

// Policy is the tiers and call limit of an entry.
type Policy struct {
	// Fresh is how long an answer is served without a call: age < Fresh.
	Fresh time.Duration
	// Stale is how long it may still be served when a call fails: age <= Stale.
	Stale time.Duration
	// Timeout limits each call, and the wait of everyone sharing it. Zero means DefaultTimeout.
	Timeout time.Duration
}

// Defaults of the Python proxy.
const (
	DefaultTimeout = 5 * time.Second
	DefaultEntries = 512
	// Forever is a Get deadline that never comes.
	Forever = time.Duration(1<<63 - 1)
)

// Clock injects time. Mono is a monotonic reading used for tiers and deadlines;
// Wall stamps published answers; AfterFunc runs f after d unless stop() wins.
// Empty fields default to the process clocks.
type Clock struct {
	Mono      func() time.Duration
	Wall      func() time.Time
	AfterFunc func(d time.Duration, f func()) (stop func() bool)
}

func (c Clock) withDefaults() Clock {
	if c.Mono == nil {
		start := time.Now()
		c.Mono = func() time.Duration { return time.Since(start) }
	}
	if c.Wall == nil {
		c.Wall = time.Now
	}
	if c.AfterFunc == nil {
		c.AfterFunc = func(d time.Duration, f func()) func() bool { return time.AfterFunc(d, f).Stop }
	}
	return c
}

// Config makes a Cache.
type Config struct {
	// Policy is the default for items that carry none.
	Policy Policy
	// Entries bounds the answers kept; zero means DefaultEntries.
	Entries int
	Clock   Clock
	// OnTimeout is told the key of a wait that ran out of time (Python logs "upstream <key>: timeout").
	// It must not call back into the Cache.
	OnTimeout func(key string)
}

// Loader makes one answer. It must stop when ctx ends: the context is cancelled at the
// flight's deadline, when every caller has gone, and on Close. Its value is shared by
// every caller and must be treated as immutable.
type Loader[V any] func(ctx context.Context) (V, error)

// Item is one key to read.
type Item[V any] struct {
	Key  string
	Load Loader[V]
	// Policy overrides the cache's default for this key.
	Policy *Policy
}

// Entry is one answer: when it was fetched (wall clock), the value and whether it is stale.
type Entry[V any] struct {
	Fetched time.Time
	Value   V
	Stale   bool
}

// Errors of Get.
var (
	ErrClosed   = errors.New("cache: closed")
	ErrNoLoader = errors.New("cache: item without loader")
)

// PanicError is what waiters get when a loader panicked. It says nothing about the panic value.
type PanicError struct{}

func (*PanicError) Error() string { return "cache: loader panicked" }

type entry[V any] struct {
	key  string
	at   time.Duration
	wall time.Time
	val  V
}

type flight[V any] struct {
	key       string
	policy    Policy
	deadline  time.Duration
	ctx       context.Context
	cancel    context.CancelFunc
	done      chan struct{}
	active    int // callers still waiting
	lingering int // callers that left but still expect the call to publish
	finished  bool
	// written before done is closed:
	res Entry[V]
	has bool
	err error
}

// Cache is safe for concurrent use.
type Cache[V any] struct {
	cfg     Config
	clock   Clock
	mu      sync.Mutex
	lru     *list.List // *entry[V], most recently used first
	index   map[string]*list.Element
	flights map[string]*flight[V]
	closed  bool
	wg      sync.WaitGroup
}

// New makes an empty Cache.
func New[V any](cfg Config) *Cache[V] {
	if cfg.Entries <= 0 {
		cfg.Entries = DefaultEntries
	}
	if cfg.Policy.Timeout <= 0 {
		cfg.Policy.Timeout = DefaultTimeout
	}
	return &Cache[V]{cfg: cfg, clock: cfg.Clock.withDefaults(), lru: list.New(),
		index: map[string]*list.Element{}, flights: map[string]*flight[V]{}}
}

func (c *Cache[V]) policyOf(it Item[V]) Policy {
	p := c.cfg.Policy
	if it.Policy != nil {
		p = *it.Policy
		if p.Timeout <= 0 {
			p.Timeout = c.cfg.Policy.Timeout
		}
	}
	return p
}

type launch[V any] struct {
	item Item[V]
	f    *flight[V]
}

type wait[V any] struct {
	key    string
	f      *flight[V]
	policy Policy
}

// Get returns key -> answer for the items; keys with nothing to serve are absent.
// A key with no fresh answer is loaded once however many callers want it; the
// callers wait for that call, at most until the call's own deadline and until
// (a reading of the Mono clock; Forever for none), and then take the stale
// answer if the call failed or ran out of time.
//
// Get fails with the error of a call whose verdict is Propagate or Gone, with
// ctx's error if the caller gave up, and with ErrClosed after Close.
func (c *Cache[V]) Get(ctx context.Context, items []Item[V], until time.Duration) (map[string]Entry[V], error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for _, it := range items {
		if it.Load == nil {
			return nil, ErrNoLoader
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rows := make(map[string]Entry[V], len(items))
	var waiting []wait[V]
	var due []launch[V]

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, ErrClosed
	}
	now := c.clock.Mono()
	for _, it := range items {
		pol := c.policyOf(it)
		if el, ok := c.index[it.Key]; ok {
			e := el.Value.(*entry[V])
			if now-e.at < pol.Fresh {
				c.lru.MoveToFront(el)
				rows[it.Key] = Entry[V]{Fetched: e.wall, Value: e.val}
				continue
			}
		}
		f := c.flights[it.Key]
		// A call that has used up its time is replaced; whatever it returns is ignored.
		if f == nil || now >= f.deadline {
			if f != nil {
				f.cancel()
			}
			f = c.newFlight(it.Key, pol, now)
			c.flights[it.Key] = f
			due = append(due, launch[V]{it, f})
		}
		f.active++
		waiting = append(waiting, wait[V]{it.Key, f, pol})
	}
	for _, l := range due {
		c.wg.Add(1)
		go c.fly(l.item, l.f)
	}
	c.mu.Unlock()

	for i, w := range waiting {
		switch c.await(ctx, w.f, until) {
		case waitDone:
			if w.f.err != nil {
				c.leaveAll(waiting[i+1:], false) // the other calls go on and publish, as in Python
				return nil, w.f.err
			}
			if w.f.has {
				rows[w.key] = w.f.res
			}
		case waitTimedOut:
			c.leave(w.f, false)
			c.told(w.key)
			c.mu.Lock()
			e, ok := c.stale(w.key, w.policy)
			c.mu.Unlock()
			if ok {
				rows[w.key] = e
			}
		case waitCancelled:
			c.leaveAll(waiting[i:], true)
			return nil, ctx.Err()
		}
	}
	return rows, nil
}

type waitState int

const (
	waitDone waitState = iota
	waitTimedOut
	waitCancelled
)

// await waits for f until it is done, the caller's deadline or f's own passes, or ctx ends.
// A finished call always wins over a deadline or cancellation that arrives with it.
func (c *Cache[V]) await(ctx context.Context, f *flight[V], until time.Duration) waitState {
	if isDone(f.done) {
		return waitDone
	}
	limit := f.deadline
	if until < limit {
		limit = until
	}
	remaining := limit - c.clock.Mono()
	if remaining <= 0 {
		return waitTimedOut
	}
	fired := make(chan struct{})
	stop := c.clock.AfterFunc(remaining, func() { close(fired) })
	defer stop()
	// Time may have passed since remaining was computed: a timer set for the old distance would
	// land after the limit and never fire for a clock that does not tick on its own.
	if c.clock.Mono() >= limit {
		if isDone(f.done) {
			return waitDone
		}
		return waitTimedOut
	}
	var state waitState
	select {
	case <-f.done:
		return waitDone
	case <-fired:
		state = waitTimedOut
	case <-ctx.Done():
		state = waitCancelled
	}
	if isDone(f.done) {
		return waitDone
	}
	return state
}

func isDone(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// leave takes one caller off f. A caller that abandons the call (its context ended) cancels it when
// no one else is waiting and no one who left still expects its answer.
func (c *Cache[V]) leave(f *flight[V], abandon bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if f.finished {
		return
	}
	f.active--
	if !abandon {
		f.lingering++
		return
	}
	if f.active <= 0 && f.lingering == 0 {
		if c.flights[f.key] == f {
			delete(c.flights, f.key)
		}
		f.cancel()
	}
}

func (c *Cache[V]) leaveAll(ws []wait[V], abandon bool) {
	for _, w := range ws {
		c.leave(w.f, abandon)
	}
}

func (c *Cache[V]) told(key string) {
	if c.cfg.OnTimeout == nil {
		return
	}
	defer func() { _ = recover() }() // a log hook must not break an answer
	c.cfg.OnTimeout(key)
}

func (c *Cache[V]) newFlight(key string, pol Policy, now time.Duration) *flight[V] {
	ctx, cancel := context.WithCancel(context.Background())
	return &flight[V]{key: key, policy: pol, deadline: now + pol.Timeout, ctx: ctx, cancel: cancel, done: make(chan struct{})}
}

// fly runs one call, keeps its value and answers everyone waiting for it.
func (c *Cache[V]) fly(it Item[V], f *flight[V]) {
	defer c.wg.Done()
	defer f.cancel()
	// The call's context ends at its deadline, so a loader that watches it stops with the flight.
	defer c.clock.AfterFunc(f.policy.Timeout, f.cancel)()
	val, err := safeLoad(it.Load, f.ctx)

	c.mu.Lock()
	var verdict Verdict
	if err != nil {
		verdict = classify(err)
	}
	if err == nil || verdict == Fallback || verdict == Revoke {
		f.res, f.has = c.settle(f, val, err, verdict)
	} else {
		if c.flights[f.key] == f {
			delete(c.flights, f.key)
		}
		if verdict == Gone {
			c.evict(f.key)
		}
		f.err = err
	}
	f.finished = true
	c.mu.Unlock()
	close(f.done)
}

func safeLoad[V any](load Loader[V], ctx context.Context) (val V, err error) {
	defer func() {
		if recover() != nil {
			var zero V
			val, err = zero, &PanicError{}
		}
	}()
	return load(ctx)
}

// settle is the answer to a finished call. The caller holds the lock.
func (c *Cache[V]) settle(f *flight[V], val V, err error, verdict Verdict) (Entry[V], bool) {
	current := c.flights[f.key] == f
	if current {
		delete(c.flights, f.key)
	}
	// A call that was replaced or missed its limit counts as a timeout: what it returns is ignored.
	if !current || c.clock.Mono() > f.deadline {
		return c.stale(f.key, f.policy)
	}
	if err != nil {
		if verdict == Revoke {
			c.evict(f.key)
		}
		return c.stale(f.key, f.policy)
	}
	now := c.clock.Mono()
	wall := c.clock.Wall()
	e := &entry[V]{key: f.key, at: now, wall: wall, val: val}
	if el, ok := c.index[f.key]; ok {
		el.Value = e
		c.lru.MoveToFront(el)
	} else {
		c.index[f.key] = c.lru.PushFront(e)
	}
	for c.lru.Len() > c.cfg.Entries {
		old := c.lru.Back()
		c.lru.Remove(old)
		delete(c.index, old.Value.(*entry[V]).key)
	}
	return Entry[V]{Fetched: wall, Value: val}, true
}

// stale is the last good answer as stale, if young enough. The caller holds the lock.
func (c *Cache[V]) stale(key string, pol Policy) (Entry[V], bool) {
	el, ok := c.index[key]
	if !ok {
		return Entry[V]{}, false
	}
	e := el.Value.(*entry[V])
	if c.clock.Mono()-e.at > pol.Stale {
		return Entry[V]{}, false
	}
	c.lru.MoveToFront(el)
	return Entry[V]{Fetched: e.wall, Value: e.val, Stale: true}, true
}

func (c *Cache[V]) evict(key string) {
	if el, ok := c.index[key]; ok {
		c.lru.Remove(el)
		delete(c.index, key)
	}
}

// Len is the number of answers kept.
func (c *Cache[V]) Len() int { c.mu.Lock(); defer c.mu.Unlock(); return c.lru.Len() }

// Has says whether key has an answer kept, of any age. It does not count as a use.
func (c *Cache[V]) Has(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.index[key]
	return ok
}

// Inflight is how many callers are waiting on key's call, and whether there is one.
func (c *Cache[V]) Inflight(key string) (waiters int, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f, ok := c.flights[key]
	if !ok {
		return 0, false
	}
	return f.active, true
}

// Close cancels every call in flight and refuses new Gets. Use Wait to see the loaders return.
func (c *Cache[V]) Close() {
	c.mu.Lock()
	c.closed = true
	for _, f := range c.flights {
		f.cancel()
	}
	c.mu.Unlock()
}

// Wait blocks until every loader goroutine has returned.
func (c *Cache[V]) Wait() { c.wg.Wait() }
