package cache

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// Port of test_cache.CacheTest.test_fresh_for_120_seconds: fresh while age < 120 s, reloaded at 120.
func TestFreshTierIsStrictlyBelowFresh(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk)
	calls := &cupCalls{}
	first := cupGet(t, c, calls.ok("a", "one"))
	cupWant(t, first, "a", "one", false)
	clk.Advance(119 * time.Second)
	got := cupGet(t, c, calls.bad("a", cupUnavailable))
	cupWant(t, got, "a", "one", false)
	if got["a"].Fetched != first["a"].Fetched || !got["a"].Fetched.Equal(cupEpoch) {
		t.Fatalf("fetched %v / %v", got["a"].Fetched, first["a"].Fetched)
	}
	if calls.count("a") != 1 {
		t.Fatal("fresh hit called the loader")
	}
	clk.Advance(1 * time.Second) // age 120: no longer fresh
	got = cupGet(t, c, calls.ok("a", "two"))
	cupWant(t, got, "a", "two", false)
	if !got["a"].Fetched.Equal(cupEpoch.Add(120 * time.Second)) {
		t.Fatalf("fetched %v", got["a"].Fetched)
	}
	if calls.count("a") != 2 {
		t.Fatal("expected one reload")
	}
}

// Port of test_stale_for_24_hours_then_gone: servable while age <= 24 h (strict >), then absent.
func TestStaleTierBoundaries(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk)
	calls := &cupCalls{}
	cupGet(t, c, calls.ok("a", "old"))
	clk.Advance(120 * time.Second)
	got := cupGet(t, c, calls.bad("a", cupUnavailable))
	cupWant(t, got, "a", "old", true)
	if !got["a"].Fetched.Equal(cupEpoch) {
		t.Fatalf("a stale answer keeps the wall time of the good one: %v", got["a"].Fetched)
	}
	clk.Set(500*time.Second + 24*time.Hour) // exactly 24 h: still servable
	cupWant(t, cupGet(t, c, calls.bad("a", cupUnavailable)), "a", "old", true)
	clk.Advance(time.Nanosecond) // one tick past
	cupAbsent(t, cupGet(t, c, calls.bad("a", cupUnavailable)), "a")
}

// Per-entry policy: each item may carry its own tiers.
func TestPerItemPolicy(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk)
	calls := &cupCalls{}
	short := Policy{Fresh: 5 * time.Second, Stale: 10 * time.Second, Timeout: time.Second}
	live, slow := calls.ok("live", "1"), calls.ok("slow", "1")
	live.Policy = &short
	cupGet(t, c, live, slow)
	clk.Advance(6 * time.Second)
	live.Load, slow.Load = calls.bad("live", cupUnavailable).Load, calls.bad("slow", cupUnavailable).Load
	got := cupGet(t, c, live, slow)
	cupWant(t, got, "live", "1", true) // past its own fresh tier, inside its stale tier
	cupWant(t, got, "slow", "1", false)
	clk.Advance(5 * time.Second) // live is now 11 s old: past its own stale tier
	got = cupGet(t, c, live, slow)
	cupAbsent(t, got, "live")
	cupWant(t, got, "slow", "1", false)
}

// Port of test_partial_when_only_some_calls_work and test_each_row_keeps_its_own_last_good_answer.
func TestFailedKeysAreAbsentAndEachKeepsItsOwnLastGood(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk)
	calls := &cupCalls{}
	got := cupGet(t, c, calls.ok("a", "A"), calls.bad("b", cupUnavailable))
	if cupKeys(got) != "a" {
		t.Fatalf("partial: %s", cupKeys(got))
	}
	got = cupGet(t, c, calls.ok("a", "A2"), calls.ok("b", "B"))
	if cupKeys(got) != "a,b" {
		t.Fatalf("recovered: %s", cupKeys(got))
	}
	clk.Advance(200 * time.Second)
	got = cupGet(t, c, calls.ok("a", "A3"), calls.bad("b", cupUnavailable))
	cupWant(t, got, "a", "A3", false)
	cupWant(t, got, "b", "B", true)
}

// Port of test_refused_key_drops_cached_rows: an auth failure evicts, so nothing it once read comes back.
func TestRevokeEvictsTheKeyAndServesNothing(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk)
	calls := &cupCalls{}
	cupGet(t, c, calls.ok("a", "A"), calls.ok("b", "B"))
	clk.Advance(200 * time.Second)
	got := cupGet(t, c, calls.bad("a", cupAuth), calls.ok("b", "B2"))
	cupAbsent(t, got, "a")
	if c.Has("a") {
		t.Fatal("a refused key must evict the entry, not just skip it")
	}
	clk.Advance(1 * time.Second)
	got = cupGet(t, c, calls.bad("a", cupUnavailable))
	cupAbsent(t, got, "a") // even an ordinary failure afterwards has nothing to serve
	// Rotation: the next good answer repopulates.
	cupWant(t, cupGet(t, c, calls.ok("a", "A2")), "a", "A2", false)
}

// An auth failure of one key does not touch other keys.
func TestRevokeIsPerKey(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk)
	calls := &cupCalls{}
	cupGet(t, c, calls.ok("a", "A"), calls.ok("b", "B"))
	clk.Advance(200 * time.Second)
	got := cupGet(t, c, calls.bad("a", cupAuth), calls.bad("b", cupUnavailable))
	cupAbsent(t, got, "a")
	cupWant(t, got, "b", "B", true)
}

// Gone (explore.Missing): the error reaches the caller and an older copy never returns as stale.
func TestGoneEvictsAndPropagates(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk)
	calls := &cupCalls{}
	cupGet(t, c, calls.ok("a", "A"))
	clk.Advance(200 * time.Second)
	_, err := c.Get(context.Background(), []Item[string]{calls.bad("a", cupMissing)}, Forever)
	if !errors.Is(err, cupMissing) {
		t.Fatalf("err = %v", err)
	}
	if c.Has("a") {
		t.Fatal("a copy of something gone upstream must not stay")
	}
	if _, ok := c.Inflight("a"); ok {
		t.Fatal("flight left behind")
	}
}

// Port of test_an_unexpected_error_reaches_every_waiter_and_is_not_remembered.
func TestUnclassifiedErrorReachesEveryWaiterAndIsNotRemembered(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk)
	calls := &cupCalls{}
	gate := make(chan struct{})
	boom := errors.New("boom")
	var all []*cupAsync
	for i := 0; i < 3; i++ {
		all = append(all, cupGo(c, context.Background(), Forever, calls.item("a", "", gate, boom)))
	}
	cupEventually(t, "three waiters", func() bool { n, _ := c.Inflight("a"); return n == 3 })
	close(gate)
	for _, a := range all {
		a.wait(t)
		if !errors.Is(a.err, boom) || a.got != nil {
			t.Fatalf("waiter: %v %v", a.got, a.err)
		}
	}
	cupWant(t, cupGet(t, c, calls.ok("a", "ok")), "a", "ok", false)
	if calls.count("a") != 2 {
		t.Fatalf("calls %v", calls.list())
	}
}

// An unclassified error leaves an older good entry in place (Python only pops it for Missing).
func TestUnclassifiedErrorKeepsAnOlderEntry(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk)
	calls := &cupCalls{}
	cupGet(t, c, calls.ok("a", "A"))
	clk.Advance(200 * time.Second)
	if _, err := c.Get(context.Background(), []Item[string]{calls.bad("a", errors.New("bug"))}, Forever); err == nil {
		t.Fatal("want error")
	}
	cupWant(t, cupGet(t, c, calls.bad("a", cupUnavailable)), "a", "A", true)
}

// Context errors from a loader (its own timeout or cancellation) are outages, not bugs.
func TestContextErrorsAreFallbacks(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk)
	calls := &cupCalls{}
	cupGet(t, c, calls.ok("a", "A"))
	clk.Advance(200 * time.Second)
	for _, e := range []error{context.DeadlineExceeded, context.Canceled, fmt.Errorf("wrapped: %w", context.DeadlineExceeded)} {
		cupWant(t, cupGet(t, c, calls.bad("a", e)), "a", "A", true)
	}
}

func TestWrappedVerdictIsFound(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk)
	calls := &cupCalls{}
	cupGet(t, c, calls.ok("a", "A"))
	clk.Advance(200 * time.Second)
	cupAbsent(t, cupGet(t, c, calls.bad("a", fmt.Errorf("while loading: %w", cupAuth))), "a")
	got := WithVerdict(errors.New("plain"), Fallback)
	cupGet(t, c, calls.ok("b", "B"))
	clk.Advance(200 * time.Second)
	cupWant(t, cupGet(t, c, calls.bad("b", got)), "b", "B", true)
	if !errors.Is(got, got) || got.Error() != "plain" {
		t.Fatal("WithVerdict must keep the error text and identity")
	}
}

// Port of CapTest: never more than the cap, least recently used leaves first, a hit refreshes.
func TestEntriesAreBoundedAndLeastRecentlyUsedLeavesFirst(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk)
	calls := &cupCalls{}
	cupGet(t, c, calls.ok("kept", "kept"))
	for n := 0; n < 600; n++ {
		cupGet(t, c, calls.ok(fmt.Sprintf("k%d", n), "v"))
		if c.Len() > 512 {
			t.Fatalf("len %d", c.Len())
		}
		if n%100 == 0 {
			cupGet(t, c, calls.ok("kept", "kept"))
		}
	}
	if c.Len() != 512 || !c.Has("kept") || c.Has("k0") {
		t.Fatalf("len %d kept=%v k0=%v", c.Len(), c.Has("kept"), c.Has("k0"))
	}
	if _, ok := c.Inflight("kept"); ok {
		t.Fatal("flight left")
	}
	clk.Advance(200 * time.Second)
	cupWant(t, cupGet(t, c, calls.bad("kept", cupUnavailable)), "kept", "kept", true)
}

func TestTheCapHoldsWithManyKeysAtOnce(t *testing.T) {
	c := cupNew(t, newCupClock())
	calls := &cupCalls{}
	var items []Item[string]
	for n := 0; n < 700; n++ {
		items = append(items, calls.ok(fmt.Sprintf("k%d", n), "v"))
	}
	cupGet(t, c, items...)
	if c.Len() != 512 {
		t.Fatalf("len %d", c.Len())
	}
}

// A stale serve is also a use: it refreshes the entry's place in the LRU.
func TestStaleServeRefreshesLRU(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk, func(cfg *Config) { cfg.Entries = 2 })
	calls := &cupCalls{}
	cupGet(t, c, calls.ok("a", "A"))
	cupGet(t, c, calls.ok("b", "B"))
	clk.Advance(200 * time.Second)
	cupWant(t, cupGet(t, c, calls.bad("a", cupUnavailable)), "a", "A", true) // a is now newest
	cupGet(t, c, calls.ok("c", "C"))                                         // evicts b
	if !c.Has("a") || c.Has("b") || !c.Has("c") {
		t.Fatalf("a=%v b=%v c=%v", c.Has("a"), c.Has("b"), c.Has("c"))
	}
}

func TestCapOfOneAndDefaults(t *testing.T) {
	c := cupNew(t, newCupClock(), func(cfg *Config) { cfg.Entries = 1 })
	calls := &cupCalls{}
	cupGet(t, c, calls.ok("a", "A"))
	cupGet(t, c, calls.ok("b", "B"))
	if c.Len() != 1 || c.Has("a") || !c.Has("b") {
		t.Fatal("cap 1")
	}
	d := New[string](Config{Policy: Policy{Fresh: time.Second}, Clock: newCupClock().clock()})
	defer d.Close()
	for n := 0; n < 600; n++ {
		if _, err := d.Get(context.Background(), []Item[string]{calls.ok(fmt.Sprint(n), "v")}, Forever); err != nil {
			t.Fatal(err)
		}
	}
	if d.Len() != 512 {
		t.Fatalf("default entries: %d", d.Len())
	}
}

func TestBadInputsAreRefusedWithoutSideEffects(t *testing.T) {
	c := cupNew(t, newCupClock())
	if got, err := c.Get(context.Background(), nil, Forever); err != nil || len(got) != 0 {
		t.Fatalf("empty: %v %v", got, err)
	}
	calls := &cupCalls{}
	_, err := c.Get(context.Background(), []Item[string]{calls.ok("a", "A"), {Key: "b"}}, Forever)
	if !errors.Is(err, ErrNoLoader) || calls.count("a") != 0 {
		t.Fatalf("nil loader: %v calls %v", err, calls.list())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = c.Get(ctx, []Item[string]{calls.ok("a", "A")}, Forever)
	if !errors.Is(err, context.Canceled) || calls.count("a") != 0 {
		t.Fatalf("cancelled: %v", err)
	}
	if got, err := c.Get(nil, []Item[string]{calls.ok("z", "Z")}, Forever); err != nil || got["z"].Value != "Z" { //nolint:staticcheck
		t.Fatalf("nil ctx: %v %v", got, err)
	}
}

// Port of SingleFlightTest.test_overlapping_sets_share_each_key.
func TestOverlappingSetsShareEachKey(t *testing.T) {
	c := cupNew(t, newCupClock())
	calls := &cupCalls{}
	gate := make(chan struct{})
	a, b, k := calls.item("a", "a", gate, nil), calls.item("b", "b", gate, nil), calls.item("c", "c", gate, nil)
	sets := [][]Item[string]{{a, b}, {b, k}, {a}, {k, a}}
	var all []*cupAsync
	for _, s := range sets {
		all = append(all, cupGo(c, context.Background(), Forever, s...))
	}
	cupEventually(t, "all callers waiting", func() bool {
		na, _ := c.Inflight("a")
		nb, _ := c.Inflight("b")
		nc, _ := c.Inflight("c")
		return na == 3 && nb == 2 && nc == 2
	})
	close(gate)
	want := []string{"a,b", "b,c", "a", "a,c"}
	for i, x := range all {
		x.wait(t)
		if x.err != nil || cupKeys(x.got) != want[i] {
			t.Fatalf("caller %d: %s %v", i, cupKeys(x.got), x.err)
		}
	}
	if fmt.Sprint(calls.sorted()) != "[a b c]" {
		t.Fatalf("calls %v", calls.sorted())
	}
}

// Port of test_a_shared_failure_serves_every_waiter_the_stale_value.
func TestSharedFailureServesEveryWaiterTheStaleValue(t *testing.T) {
	clk := newCupClock()
	c := cupNew(t, clk)
	calls := &cupCalls{}
	cupGet(t, c, calls.ok("a", "old"))
	clk.Advance(200 * time.Second)
	gate := make(chan struct{})
	var all []*cupAsync
	for i := 0; i < 4; i++ {
		all = append(all, cupGo(c, context.Background(), Forever, calls.item("a", "", gate, cupUnavailable)))
	}
	cupEventually(t, "waiters", func() bool { n, _ := c.Inflight("a"); return n == 4 })
	close(gate)
	for _, x := range all {
		x.wait(t)
		cupWant(t, x.got, "a", "old", true)
	}
	if calls.count("a") != 2 {
		t.Fatalf("calls %v", calls.list())
	}
}

func TestDuplicateKeysInOneCallShareOneFlight(t *testing.T) {
	c := cupNew(t, newCupClock())
	calls := &cupCalls{}
	got := cupGet(t, c, calls.ok("a", "1"), calls.ok("a", "2"))
	if calls.count("a") != 1 || len(got) != 1 {
		t.Fatalf("calls %v got %v", calls.list(), got)
	}
}

func TestConcurrentGetsOfOneKeyLoadOnce(t *testing.T) {
	c := cupNew(t, newCupClock())
	calls := &cupCalls{}
	gate := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := c.Get(context.Background(), []Item[string]{calls.item("a", "v", gate, nil)}, Forever)
			if err != nil || got["a"].Value != "v" {
				t.Errorf("%v %v", got, err)
			}
		}()
	}
	cupEventually(t, "32 waiters", func() bool { n, _ := c.Inflight("a"); return n == 32 })
	close(gate)
	wg.Wait()
	if calls.count("a") != 1 {
		t.Fatalf("loaded %d times", calls.count("a"))
	}
}
