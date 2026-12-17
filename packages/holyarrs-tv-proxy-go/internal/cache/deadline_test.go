package cache

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// cupHung is a loader that ignores its context, like a lookup no socket timeout bounds,
// and answers only when released.
type cupHung struct {
	calls   *cupCalls
	release chan struct{}
	started chan struct{}
	ended   atomic.Int32
	once    sync.Once
	val     string
	err     error
}

// newCupHung registers its own release, so a failed test never strands the loader.
func newCupHung(t testing.TB, calls *cupCalls, val string, err error) *cupHung {
	h := &cupHung{calls: calls, release: make(chan struct{}), started: make(chan struct{}, 8), val: val, err: err}
	t.Cleanup(h.free)
	return h
}

func (h *cupHung) free() { h.once.Do(func() { close(h.release) }) }

func (h *cupHung) item(key string) Item[string] {
	return Item[string]{Key: key, Load: func(context.Context) (string, error) {
		h.calls.add(key)
		h.started <- struct{}{}
		<-h.release
		h.ended.Add(1)
		return h.val, h.err
	}}
}

func cupShort(t time.Duration) func(*Config) {
	return func(c *Config) { c.Policy.Timeout = t }
}

// Port of test_a_hung_call_times_out_serves_stale_and_is_replaced.
func TestHungCallTimesOutServesStaleAndIsReplaced(t *testing.T) {
	clk := newCupClock()
	var told []string
	c := cupNew(t, clk, cupShort(200*time.Millisecond), func(cfg *Config) { cfg.OnTimeout = func(k string) { told = append(told, k) } })
	calls := &cupCalls{}
	cupGet(t, c, calls.ok("a", "old"))
	clk.Advance(200 * time.Second)
	hung := newCupHung(t, calls, "late", nil)
	a := cupGo(c, context.Background(), Forever, hung.item("a"))
	<-hung.started
	cupEventually(t, "wait timer", func() bool { return clk.Pending() >= 1 })
	if a.finished() {
		t.Fatal("returned before the deadline")
	}
	clk.Advance(200 * time.Millisecond)
	a.wait(t)
	cupWant(t, a.got, "a", "old", true)
	if len(told) != 1 || told[0] != "a" {
		t.Fatalf("OnTimeout: %v", told)
	}
	// The expired call is replaced by the next caller.
	cupWant(t, cupGet(t, c, calls.ok("a", "new")), "a", "new", false)
	// The old call finally answers: ignored, the newer answer stays.
	hung.free()
	cupEventually(t, "old loader gone", func() bool { n, _ := cupCacheGoroutines(); return n == 0 })
	got := cupGet(t, c, calls.bad("a", cupUnavailable))
	cupWant(t, got, "a", "new", false)
	if calls.count("a") != 3 {
		t.Fatalf("calls %v", calls.list())
	}
}

// The replaced flight's end must not remove the newer flight from the table (identity guard).
func TestOldFlightFinishingDoesNotRemoveTheNewFlight(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk, cupShort(time.Second))
	calls := &cupCalls{}
	oldCall := newCupHung(t, calls, "late", nil)
	a := cupGo(c, context.Background(), Forever, oldCall.item("a"))
	<-oldCall.started
	cupEventually(t, "timer", func() bool { return clk.Pending() >= 1 })
	clk.Advance(time.Second)
	a.wait(t)
	newCall := newCupHung(t, calls, "fresh", nil)
	b := cupGo(c, context.Background(), Forever, newCall.item("a"))
	<-newCall.started
	cupEventually(t, "b joined", func() bool { n, ok := c.Inflight("a"); return ok && n == 1 })
	oldCall.free() // the old call finishes while the new one is in flight
	cupEventually(t, "old loader returned", func() bool { return oldCall.ended.Load() == 1 })
	for i := 0; i < 50; i++ {
		time.Sleep(time.Millisecond)
		if n, ok := c.Inflight("a"); !ok || n != 1 {
			t.Fatalf("the new flight vanished: %d %v", n, ok)
		}
	}
	var extra atomic.Int32
	joined := cupGo(c, context.Background(), Forever, Item[string]{Key: "a", Load: func(context.Context) (string, error) { extra.Add(1); return "x", nil }})
	cupEventually(t, "joined", func() bool { n, _ := c.Inflight("a"); return n == 2 })
	newCall.free()
	b.wait(t)
	joined.wait(t)
	if extra.Load() != 0 {
		t.Fatal("a third call started although one was in flight")
	}
	cupWant(t, b.got, "a", "fresh", false)
	cupWant(t, joined.got, "a", "fresh", false)
}

// A call that answers after its deadline is ignored, even if nobody replaced it;
// exactly at the deadline it still counts (Python: time.monotonic() > deadline).
func TestLateResultBoundary(t *testing.T) {
	for _, tc := range []struct {
		name      string
		late      time.Duration
		published bool
	}{{"at the deadline", 0, true}, {"one tick past", time.Nanosecond, false}} {
		t.Run(tc.name, func(t *testing.T) {
			clk := newCupClock()
			c := cupNew(t, clk, cupShort(time.Second))
			calls := &cupCalls{}
			hung := newCupHung(t, calls, "v", nil)
			a := cupGo(c, context.Background(), Forever, hung.item("a"))
			<-hung.started
			cupEventually(t, "timer", func() bool { return clk.Pending() >= 1 })
			clk.Advance(time.Second + tc.late)
			a.wait(t)
			cupAbsent(t, a.got, "a")
			hung.free()
			cupEventually(t, "settled", func() bool { n, _ := cupCacheGoroutines(); return n == 0 })
			if c.Has("a") != tc.published {
				t.Fatalf("published = %v, want %v", c.Has("a"), tc.published)
			}
			if _, ok := c.Inflight("a"); ok {
				t.Fatal("flight left behind")
			}
		})
	}
}

// A caller's own deadline ends only its wait; the call goes on and publishes if it makes its own deadline.
func TestCallerDeadlineEndsTheWaitNotTheCall(t *testing.T) {
	clk := newCupClock()
	var told atomic.Int32
	c := cupNew(t, clk, func(cfg *Config) { cfg.OnTimeout = func(string) { told.Add(1) } })
	calls := &cupCalls{}
	hung := newCupHung(t, calls, "v", nil)
	until := clk.Mono() + time.Second
	a := cupGo(c, context.Background(), until, hung.item("a"))
	<-hung.started
	cupEventually(t, "timer", func() bool { return clk.Pending() >= 1 })
	clk.Advance(time.Second)
	a.wait(t)
	cupAbsent(t, a.got, "a")
	if told.Load() != 1 {
		t.Fatalf("OnTimeout %d", told.Load())
	}
	clk.Advance(time.Second) // still inside the call's 5 s
	hung.free()
	cupEventually(t, "published", func() bool { return c.Has("a") })
	cupWant(t, cupGet(t, c, calls.bad("a", cupUnavailable)), "a", "v", false)
}

func TestDeadlineAlreadyPassedStillStartsTheCallAndReturnsStale(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk)
	calls := &cupCalls{}
	cupGet(t, c, calls.ok("a", "old"))
	clk.Advance(200 * time.Second)
	hung := newCupHung(t, calls, "v", nil)
	got, err := c.Get(context.Background(), []Item[string]{hung.item("a")}, clk.Mono()-time.Second)
	if err != nil {
		t.Fatal(err)
	}
	cupWant(t, got, "a", "old", true)
	<-hung.started
	hung.free()
	cupEventually(t, "published", func() bool {
		cupGet(t, c, calls.bad("a", cupUnavailable))
		e, _ := c.Inflight("a")
		_ = e
		_, ok := c.Inflight("a")
		return !ok
	})
}

// A loader that does watch its context sees it cancelled at the flight's deadline.
func TestFlightContextIsCancelledAtTheDeadline(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk, cupShort(time.Second))
	calls := &cupCalls{}
	cupGet(t, c, calls.ok("a", "old"))
	clk.Advance(200 * time.Second)
	started := make(chan struct{})
	seen := make(chan struct{})
	a := cupGo(c, context.Background(), Forever, Item[string]{Key: "a", Load: func(ctx context.Context) (string, error) {
		close(started)
		<-ctx.Done()
		close(seen)
		return "", ctx.Err()
	}})
	<-started // the call's own timer is registered before its loader runs
	cupEventually(t, "waiter joined", func() bool { n, _ := c.Inflight("a"); return n == 1 })
	clk.Advance(time.Second)
	a.wait(t)
	cupWant(t, a.got, "a", "old", true)
	select {
	case <-seen:
	case <-time.After(3 * time.Second):
		t.Fatal("the loader's context was not cancelled at the deadline")
	}
}

// The deadline of the replaced call is the deadline of the call, not of the cache.
func TestPerItemTimeout(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk)
	calls := &cupCalls{}
	long := Policy{Fresh: time.Minute, Stale: time.Hour, Timeout: 60 * time.Second}
	hung := newCupHung(t, calls, "v", nil)
	it := hung.item("shelf")
	it.Policy = &long
	a := cupGo(c, context.Background(), Forever, it)
	<-hung.started
	cupEventually(t, "timer", func() bool { return clk.Pending() >= 1 })
	clk.Advance(30 * time.Second) // past the default 5 s, inside this item's 60 s
	if a.finished() {
		t.Fatal("per-item timeout ignored")
	}
	hung.free()
	a.wait(t)
	cupWant(t, a.got, "shelf", "v", false)
}

// Python pops the entry for Missing even when the call had been replaced.
func TestGoneFromAReplacedFlightStillEvicts(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk, cupShort(time.Second))
	calls := &cupCalls{}
	cupGet(t, c, calls.ok("a", "A"))
	clk.Advance(200 * time.Second)
	hung := newCupHung(t, calls, "", cupMissing)
	a := cupGo(c, context.Background(), Forever, hung.item("a"))
	<-hung.started
	cupEventually(t, "timer", func() bool { return clk.Pending() >= 1 })
	clk.Advance(time.Second)
	a.wait(t)
	cupWant(t, a.got, "a", "A", true)
	cupGet(t, c, calls.ok("b", "B")) // unrelated traffic
	hung.free()
	cupEventually(t, "the old call to settle", func() bool { n, _ := cupCacheGoroutines(); return n == 0 })
	if c.Has("a") {
		t.Fatal("a Gone answer from a replaced call did not evict the older copy")
	}
}

// An auth failure that arrives late must not evict (the call counted as a timeout).
func TestLateAuthFailureDoesNotEvict(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk, cupShort(time.Second))
	calls := &cupCalls{}
	cupGet(t, c, calls.ok("a", "A"))
	clk.Advance(200 * time.Second)
	hung := newCupHung(t, calls, "", cupAuth)
	a := cupGo(c, context.Background(), Forever, hung.item("a"))
	<-hung.started
	cupEventually(t, "timer", func() bool { return clk.Pending() >= 1 })
	clk.Advance(2 * time.Second)
	a.wait(t)
	hung.free()
	cupEventually(t, "settled", func() bool { n, _ := cupCacheGoroutines(); return n == 0 })
	if !c.Has("a") {
		t.Fatal("a late auth failure evicted the entry")
	}
}

// ---- cancellation ----

func TestSoleWaiterCancelsTheCall(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk)
	calls := &cupCalls{}
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	started := make(chan struct{})
	a := cupGo(c, ctx, Forever, Item[string]{Key: "a", Load: func(lc context.Context) (string, error) {
		calls.add("a")
		close(started)
		<-lc.Done()
		ended <- lc.Err()
		return "", lc.Err()
	}})
	<-started
	cupEventually(t, "waiting", func() bool { n, _ := c.Inflight("a"); return n == 1 })
	cancel()
	a.wait(t)
	if !errors.Is(a.err, context.Canceled) {
		t.Fatalf("err %v", a.err)
	}
	select {
	case err := <-ended:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("loader context: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the loader's context was not cancelled when its only caller left")
	}
	cupEventually(t, "flight removed", func() bool { _, ok := c.Inflight("a"); return !ok })
	if c.Has("a") {
		t.Fatal("an abandoned call published")
	}
	cupWant(t, cupGet(t, c, calls.ok("a", "again")), "a", "again", false)
}

func TestOneCancelledWaiterLeavesTheCallToTheOthers(t *testing.T) {
	c := cupNew(t, newCupClock())
	calls := &cupCalls{}
	gate := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	quitter := cupGo(c, ctx, Forever, calls.item("a", "v", gate, nil))
	stayer := cupGo(c, context.Background(), Forever, calls.item("a", "v", gate, nil))
	cupEventually(t, "two waiters", func() bool { n, _ := c.Inflight("a"); return n == 2 })
	cancel()
	quitter.wait(t)
	if !errors.Is(quitter.err, context.Canceled) {
		t.Fatalf("%v", quitter.err)
	}
	cupEventually(t, "one waiter left", func() bool { n, _ := c.Inflight("a"); return n == 1 })
	close(gate)
	stayer.wait(t)
	cupWant(t, stayer.got, "a", "v", false)
	if calls.count("a") != 1 {
		t.Fatal("extra call")
	}
}

// A waiter that timed out still expects the call to publish: another waiter's cancellation must not kill it.
func TestTimedOutWaiterKeepsTheCallAlive(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk)
	calls := &cupCalls{}
	gate := make(chan struct{})
	until := clk.Mono() + time.Second
	timed := cupGo(c, context.Background(), until, calls.item("a", "v", gate, nil))
	ctx, cancel := context.WithCancel(context.Background())
	quitter := cupGo(c, ctx, Forever, calls.item("a", "v", gate, nil))
	cupEventually(t, "two waiters and timers", func() bool {
		n, _ := c.Inflight("a")
		return n == 2 && clk.Pending() >= 3
	})
	clk.Advance(time.Second)
	timed.wait(t)
	cancel()
	quitter.wait(t)
	cupEventually(t, "no active waiters", func() bool { n, _ := c.Inflight("a"); return n == 0 })
	close(gate)
	cupEventually(t, "the call to settle", func() bool { n, _ := cupCacheGoroutines(); return n == 0 })
	if !c.Has("a") {
		t.Fatal("the call was cancelled although a waiter that timed out still expected it to publish")
	}
}

func TestCancelledMultiKeyWaitReleasesEveryFlight(t *testing.T) {
	c := cupNew(t, newCupClock())
	calls := &cupCalls{}
	never := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	a := cupGo(c, ctx, Forever, calls.item("a", "", never, nil), calls.item("b", "", never, nil), calls.item("c", "", never, nil))
	cupEventually(t, "three flights", func() bool {
		_, x := c.Inflight("a")
		_, y := c.Inflight("b")
		_, z := c.Inflight("c")
		return x && y && z
	})
	cancel()
	a.wait(t)
	if !errors.Is(a.err, context.Canceled) {
		t.Fatalf("%v", a.err)
	}
	for _, k := range []string{"a", "b", "c"} {
		k := k
		cupEventually(t, "flight "+k+" removed", func() bool { _, ok := c.Inflight(k); return !ok })
	}
}

// Python raises at the first failing key and leaves the other calls to finish and publish.
func TestAnErrorReturnsEarlyButOtherCallsStillPublish(t *testing.T) {
	c := cupNew(t, newCupClock())
	calls := &cupCalls{}
	gate := make(chan struct{})
	boom := errors.New("boom")
	a := cupGo(c, context.Background(), Forever, calls.bad("a", boom), calls.item("b", "B", gate, nil))
	a.wait(t)
	if !errors.Is(a.err, boom) {
		t.Fatalf("%v", a.err)
	}
	close(gate)
	cupEventually(t, "the other call to settle", func() bool { n, _ := cupCacheGoroutines(); return n == 0 })
	if !c.Has("b") {
		t.Fatal("an early error return abandoned the other call instead of letting it publish")
	}
}

func TestCloseCancelsCallsAndRefusesNewGets(t *testing.T) {
	c := cupNew(t, newCupClock())
	calls := &cupCalls{}
	started := make(chan struct{})
	a := cupGo(c, context.Background(), Forever, Item[string]{Key: "a", Load: func(ctx context.Context) (string, error) {
		calls.add("a")
		close(started)
		<-ctx.Done()
		return "", ctx.Err()
	}})
	<-started
	c.Close()
	c.Close() // idempotent
	a.wait(t)
	if a.err != nil || len(a.got) != 0 {
		t.Fatalf("closed waiter: %v %v", a.got, a.err)
	}
	c.Wait()
	if _, err := c.Get(context.Background(), []Item[string]{calls.ok("b", "B")}, Forever); !errors.Is(err, ErrClosed) {
		t.Fatalf("%v", err)
	}
	if calls.count("b") != 0 {
		t.Fatal("a closed cache started a call")
	}
}

func TestWaitBlocksForALoaderThatIgnoresItsContext(t *testing.T) {
	c := New[string](Config{Policy: cupHome})
	calls := &cupCalls{}
	hung := newCupHung(t, calls, "v", nil)
	a := cupGo(c, context.Background(), Forever, hung.item("a"))
	<-hung.started
	c.Close()
	waited := make(chan struct{})
	go func() { c.Wait(); close(waited) }()
	select {
	case <-waited:
		t.Fatal("Wait returned while a loader was still running")
	case <-time.After(30 * time.Millisecond):
	}
	hung.free()
	select {
	case <-waited:
	case <-time.After(3 * time.Second):
		t.Fatal("Wait did not return")
	}
	a.wait(t)
}

// ---- panic containment ----

func TestLoaderPanicIsContainedAndNeverRemembered(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk)
	calls := &cupCalls{}
	cupGet(t, c, calls.ok("a", "A"))
	clk.Advance(200 * time.Second)
	gate := make(chan struct{})
	boom := func() Item[string] {
		return Item[string]{Key: "a", Load: func(context.Context) (string, error) {
			<-gate
			panic("SENTINEL secret " + "hak_x")
		}}
	}
	var all []*cupAsync
	for i := 0; i < 3; i++ {
		all = append(all, cupGo(c, context.Background(), Forever, boom()))
	}
	cupEventually(t, "waiters", func() bool { n, _ := c.Inflight("a"); return n == 3 })
	close(gate)
	for _, x := range all {
		x.wait(t)
		var pe *PanicError
		if !errors.As(x.err, &pe) || x.got != nil {
			t.Fatalf("%v %v", x.got, x.err)
		}
		if got := x.err.Error(); got != "cache: loader panicked" {
			t.Fatalf("panic text %q", got)
		}
	}
	if _, ok := c.Inflight("a"); ok {
		t.Fatal("flight left behind")
	}
	cupWant(t, cupGet(t, c, calls.bad("a", cupUnavailable)), "a", "A", true) // the older answer survived
}

type cupPanickyVerdict struct{}

func (cupPanickyVerdict) Error() string         { return "x" }
func (cupPanickyVerdict) CacheVerdict() Verdict { panic("verdict") }

func TestPanickingVerdictIsContained(t *testing.T) {
	c := cupNew(t, newCupClock())
	calls := &cupCalls{}
	_, err := c.Get(context.Background(), []Item[string]{calls.bad("a", cupPanickyVerdict{})}, Forever)
	if err == nil {
		t.Fatal("want the error")
	}
	if _, ok := c.Inflight("a"); ok {
		t.Fatal("flight left")
	}
}

func TestPanickingTimeoutHookIsContained(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk, func(cfg *Config) { cfg.OnTimeout = func(string) { panic("hook") } })
	calls := &cupCalls{}
	hung := newCupHung(t, calls, "v", nil)
	a := cupGo(c, context.Background(), clk.Mono()+time.Second, hung.item("a"))
	<-hung.started
	cupEventually(t, "timer", func() bool { return clk.Pending() >= 1 })
	clk.Advance(time.Second)
	a.wait(t)
	if a.err != nil {
		t.Fatalf("%v", a.err)
	}
	hung.free()
}

// ---- publication order: when any waiter returns, the value is already in the cache ----

func TestWaitersNeverReturnBeforeTheValueIsPublished(t *testing.T) {
	for i := 0; i < 300; i++ {
		c := New[string](Config{Policy: cupHome})
		calls := &cupCalls{}
		gate := make(chan struct{})
		const n = 8
		bad := make(chan string, n)
		done := make(chan struct{})
		for j := 0; j < n; j++ {
			go func() {
				defer func() { done <- struct{}{} }()
				got, err := c.Get(context.Background(), []Item[string]{calls.item("a", "v", gate, nil)}, Forever)
				if err != nil || got["a"].Value != "v" {
					bad <- "wrong answer"
					return
				}
				// Whoever has the answer can read it from the cache without a call.
				after, err := c.Get(context.Background(), []Item[string]{calls.bad("a", errors.New("must not load"))}, Forever)
				if err != nil || after["a"].Value != "v" || after["a"].Stale {
					bad <- "answer returned before it was published"
				}
			}()
		}
		close(gate)
		for j := 0; j < n; j++ {
			<-done
		}
		close(bad)
		for m := range bad {
			t.Fatalf("iteration %d: %s", i, m)
		}
		c.Close()
		c.Wait()
	}
}

// The identity guard also covers the error path: an old call that fails with an unclassified
// error must not delete the newer call from the table.
func TestOldFlightFailingDoesNotRemoveTheNewFlight(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk, cupShort(time.Second))
	calls := &cupCalls{}
	oldCall := newCupHung(t, calls, "", errors.New("bug"))
	a := cupGo(c, context.Background(), Forever, oldCall.item("a"))
	<-oldCall.started
	cupEventually(t, "timer", func() bool { return clk.Pending() >= 1 })
	clk.Advance(time.Second)
	a.wait(t)
	newCall := newCupHung(t, calls, "fresh", nil)
	b := cupGo(c, context.Background(), Forever, newCall.item("a"))
	<-newCall.started
	cupEventually(t, "b joined", func() bool { n, ok := c.Inflight("a"); return ok && n == 1 })
	oldCall.free()
	cupEventually(t, "old loader returned", func() bool { return oldCall.ended.Load() == 1 })
	for i := 0; i < 50; i++ {
		time.Sleep(time.Millisecond)
		if n, ok := c.Inflight("a"); !ok || n != 1 {
			t.Fatalf("the new flight vanished: %d %v", n, ok)
		}
	}
	newCall.free()
	b.wait(t)
	cupWant(t, b.got, "a", "fresh", false)
}

// At exactly the deadline a call is replaced (Python: now >= deadline), and the replaced call
// is ignored even though its answer is not later than the deadline (monotonic() > deadline is false).
func TestReplacementAtTheExactDeadlineAndTheReplacedCallIsIgnored(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk, cupShort(time.Second))
	calls := &cupCalls{}
	oldCall := newCupHung(t, calls, "OLD", nil)
	a := cupGo(c, context.Background(), Forever, oldCall.item("a"))
	<-oldCall.started
	cupEventually(t, "timer", func() bool { return clk.Pending() >= 1 })
	clk.Advance(time.Second) // exactly the deadline
	a.wait(t)
	newCall := newCupHung(t, calls, "NEW", nil)
	b := cupGo(c, context.Background(), Forever, newCall.item("a"))
	select { // a second call must start: the expired one is replaced, not joined
	case <-newCall.started:
	case <-time.After(2 * time.Second):
		t.Fatal("the expired call was joined instead of replaced")
	}
	if calls.count("a") != 2 {
		t.Fatalf("calls %v", calls.list())
	}
	oldCall.free() // answers at the same instant: later than nobody, but replaced
	cupEventually(t, "old loader returned", func() bool { return oldCall.ended.Load() == 1 })
	time.Sleep(20 * time.Millisecond)
	if c.Has("a") {
		t.Fatal("the replaced call published")
	}
	newCall.free()
	b.wait(t)
	cupWant(t, b.got, "a", "NEW", false)
}

// A loader that watches its context must really see it cancelled at the flight's deadline,
// not only when the cache is closed.
func TestLoaderSeesCancellationAtTheDeadline(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk, cupShort(time.Second))
	seen := make(chan struct{})
	started := make(chan struct{})
	stay := make(chan struct{})
	t.Cleanup(func() { close(stay) })
	a := cupGo(c, context.Background(), Forever, Item[string]{Key: "a", Load: func(ctx context.Context) (string, error) {
		close(started)
		<-ctx.Done()
		close(seen)
		<-stay // keep running: only the cancellation is under test
		return "", nil
	}})
	<-started
	cupEventually(t, "waiter joined", func() bool { n, _ := c.Inflight("a"); return n == 1 })
	clk.Advance(time.Second)
	a.wait(t)
	select {
	case <-seen:
	case <-time.After(3 * time.Second):
		t.Fatal("the loader's context was not cancelled at the deadline")
	}
	c.Close()
}

// cupGatedClock holds the caller that registers a wait timer of exactly one second between
// registering it and selecting on it, so a test can have the timer fired and the call finished
// before that caller looks.
type cupGatedClock struct {
	*cupClock
	registered chan struct{}
	hold       chan struct{}
}

func (g *cupGatedClock) AfterFunc(d time.Duration, f func()) func() bool {
	stop := g.cupClock.AfterFunc(d, f)
	if d == time.Second {
		close(g.registered)
		<-g.hold
	}
	return stop
}

// When a call finishes at the very moment a waiter's deadline fires, the answer wins: the waiter
// must not report a timeout for a value that is already published.
func TestAFinishedCallWinsOverASimultaneousDeadline(t *testing.T) {
	for i := 0; i < 40; i++ {
		clk := newCupClock()
		g := &cupGatedClock{cupClock: clk, registered: make(chan struct{}), hold: make(chan struct{})}
		c := New[string](Config{Policy: cupHome, Clock: Clock{Mono: clk.Mono, Wall: clk.Wall, AfterFunc: g.AfterFunc}})
		calls := &cupCalls{}
		gate := make(chan struct{})
		timed := cupGo(c, context.Background(), clk.Mono()+time.Second, calls.item("a", "v", gate, nil))
		<-g.registered // parked after registering its one-second timer
		other := cupGo(c, context.Background(), Forever, calls.item("a", "v", gate, nil))
		cupEventually(t, "second waiter", func() bool { n, _ := c.Inflight("a"); return n == 2 })
		clk.Advance(time.Second) // the parked waiter's timer fires
		close(gate)              // and the call finishes
		other.wait(t)            // returning means the flight is done and published
		close(g.hold)
		timed.wait(t)
		if timed.err != nil || timed.got["a"].Value != "v" || timed.got["a"].Stale {
			t.Fatalf("iteration %d: %+v %v", i, timed.got, timed.err)
		}
		c.Close()
		c.Wait()
	}
}

// cupAdvancingClock moves time forward once, inside the gap between a waiter reading the clock
// and registering its one-second timer: the timer then lands at the new now and would never fire.
type cupAdvancingClock struct {
	*cupClock
	once sync.Once
}

func (a *cupAdvancingClock) AfterFunc(d time.Duration, f func()) func() bool {
	if d == time.Second {
		a.once.Do(func() { a.cupClock.Advance(time.Second) })
	}
	return a.cupClock.AfterFunc(d, f)
}

// Time that passes between a waiter computing how long to wait and its timer being registered
// must not strand it: its limit has passed, so it times out at once.
func TestWaiterIsNotStrandedByTimePassingBeforeItsTimerIsRegistered(t *testing.T) {
	clk := newCupClock()
	adv := &cupAdvancingClock{cupClock: clk}
	var told atomic.Int32
	c := New[string](Config{Policy: cupHome, Clock: Clock{Mono: clk.Mono, Wall: clk.Wall, AfterFunc: adv.AfterFunc},
		OnTimeout: func(string) { told.Add(1) }})
	t.Cleanup(func() { c.Close(); c.Wait() })
	calls := &cupCalls{}
	hung := newCupHung(t, calls, "v", nil)
	a := cupGo(c, context.Background(), clk.Mono()+time.Second, hung.item("a"))
	<-hung.started
	select {
	case <-a.done:
	case <-time.After(3 * time.Second):
		t.Fatal("waiter stranded: its timer was registered after its limit had already passed")
	}
	if a.err != nil || told.Load() != 1 {
		t.Fatalf("err %v, OnTimeout %d", a.err, told.Load())
	}
}

// When the caller's own context ends at the very moment the call finishes, the answer wins too:
// the caller has it, so cancellation must not discard it.
func TestAFinishedCallWinsOverASimultaneousCancellation(t *testing.T) {
	for i := 0; i < 40; i++ {
		clk := newCupClock()
		g := &cupGatedClock{cupClock: clk, registered: make(chan struct{}), hold: make(chan struct{})}
		c := New[string](Config{Policy: cupHome, Clock: Clock{Mono: clk.Mono, Wall: clk.Wall, AfterFunc: g.AfterFunc}})
		calls := &cupCalls{}
		gate := make(chan struct{})
		ctx, cancel := context.WithCancel(context.Background())
		parked := cupGo(c, ctx, clk.Mono()+time.Second, calls.item("a", "v", gate, nil))
		<-g.registered // parked after registering its timer, before it selects
		other := cupGo(c, context.Background(), Forever, calls.item("a", "v", gate, nil))
		cupEventually(t, "second waiter", func() bool { n, _ := c.Inflight("a"); return n == 2 })
		cancel()      // the parked caller's context ends
		close(gate)   // and the call finishes
		other.wait(t) // returning means the flight is done and published
		close(g.hold)
		parked.wait(t)
		if parked.err != nil || parked.got["a"].Value != "v" {
			t.Fatalf("iteration %d: %+v %v", i, parked.got, parked.err)
		}
		c.Close()
		c.Wait()
	}
}
