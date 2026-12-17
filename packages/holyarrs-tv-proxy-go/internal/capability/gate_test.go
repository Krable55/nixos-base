package capability

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The Gate is the live, all-or-nothing reading the server consults per request (pairing.v2
// Capability): probes at start, every 10 minutes and after any upstream 401 or 403. It fails
// closed at once on a refusal or any failed round and never retries a round on its own.

func okResult(t *testing.T) Result {
	t.Helper()
	r := evaluate(t, ok200(encode(t, meBody(nil))))
	if !r.Allowed() {
		t.Fatalf("fixture not allowed: %s", r.Reason())
	}
	return r
}

// script is an eval that answers from a queue and can block until released.
type script struct {
	mu      sync.Mutex
	results []Result
	calls   atomic.Int32
	hold    chan struct{} // nil: answer at once
	entered chan struct{} // receives once per call, if non-nil
	ctxs    []context.Context
}

func (s *script) eval(ctx context.Context) Result {
	s.calls.Add(1)
	s.mu.Lock()
	s.ctxs = append(s.ctxs, ctx)
	hold := s.hold
	s.mu.Unlock()
	if s.entered != nil {
		s.entered <- struct{}{}
	}
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return deny(ReasonCanceled)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.results) == 0 {
		return deny(ReasonUpstreamUnavailable)
	}
	r := s.results[0]
	s.results = s.results[1:]
	return r
}

// changes records every reading the Gate reports, in order.
type changes struct {
	mu  sync.Mutex
	got []Result
	ch  chan Result
}

func newChanges() *changes { return &changes{ch: make(chan Result, 64)} }

func (c *changes) note(r Result) {
	c.mu.Lock()
	c.got = append(c.got, r)
	c.mu.Unlock()
	c.ch <- r
}

func (c *changes) next(t *testing.T) Result {
	t.Helper()
	select {
	case r := <-c.ch:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("no reading change")
	}
	return Result{}
}

func (c *changes) none(t *testing.T, d time.Duration) {
	t.Helper()
	select {
	case r := <-c.ch:
		t.Fatalf("unexpected change to %s", r.Reason())
	case <-time.After(d):
	}
}

func allowsAny(g *Gate) bool {
	for _, id := range AllIDs() {
		if g.Allowed(string(id)) {
			return true
		}
	}
	return false
}

func allowsAll(g *Gate) bool {
	for _, id := range AllIDs() {
		if !g.Allowed(string(id)) {
			return false
		}
	}
	return true
}

// runGate starts g.Run on a manual tick channel and stops it at cleanup.
func runGate(t *testing.T, g *Gate) (tick chan time.Time, stop func()) {
	t.Helper()
	tick = make(chan time.Time)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { g.Run(ctx, tick); close(done) }()
	stop = func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("Run did not return after cancel")
		}
	}
	t.Cleanup(stop)
	return tick, stop
}

func TestGateStartsClosed(t *testing.T) {
	g := NewGate((&script{}).eval, nil)
	if allowsAny(g) || g.Current().Allowed() || g.Current().Reason() != ReasonNotProbed {
		t.Fatalf("new gate allows: %s", g.Current().Reason())
	}
	var nilGate *Gate
	if nilGate.Allowed("title.hide") || nilGate.Current().Allowed() {
		t.Fatal("nil gate allows")
	}
}

func TestGateSetIsAllOrNothing(t *testing.T) {
	c := newChanges()
	g := NewGate((&script{}).eval, c.note)
	g.Set(okResult(t))
	if !allowsAll(g) || g.Allowed("downloads.unknown") || g.Allowed("") {
		t.Fatal("ok reading does not allow exactly the rollout")
	}
	if r := c.next(t); !r.Allowed() {
		t.Fatal("change not reported")
	}
	g.Set(deny(ReasonProbeDenied))
	if allowsAny(g) {
		t.Fatal("denied reading allows")
	}
	if r := c.next(t); r.Reason() != ReasonProbeDenied {
		t.Fatalf("change %s", r.Reason())
	}
	g.Set(deny(ReasonProbeDenied)) // same reading: no new report
	c.none(t, 50*time.Millisecond)
}

// Every 10 minutes (a tick) the key is probed again and the reading replaced without restart.
func TestGateTickReprobes(t *testing.T) {
	s := &script{results: []Result{deny(ReasonProbeDenied), okResult(t)}}
	c := newChanges()
	g := NewGate(s.eval, c.note)
	g.Set(okResult(t))
	c.next(t)
	tick, _ := runGate(t, g)

	tick <- time.Time{}
	if r := c.next(t); r.Reason() != ReasonProbeDenied || allowsAny(g) {
		t.Fatalf("after a downgrade: %s", r.Reason())
	}
	tick <- time.Time{}
	if r := c.next(t); !r.Allowed() || !allowsAll(g) {
		t.Fatalf("after recovery: %s", r.Reason())
	}
	if n := s.calls.Load(); n != 2 {
		t.Fatalf("%d rounds for 2 ticks", n)
	}
}

// A refusal closes the gate before Refused returns, then one round decides again.
func TestGateRefusedClosesAtOnceAndReprobes(t *testing.T) {
	s := &script{results: []Result{okResult(t)}}
	c := newChanges()
	g := NewGate(s.eval, c.note)
	g.Set(okResult(t))
	c.next(t)
	runGate(t, g)

	g.Refused()
	if allowsAny(g) || g.Current().Reason() != ReasonUpstreamRefused {
		t.Fatalf("still open after a refusal: %s", g.Current().Reason())
	}
	if r := c.next(t); r.Reason() != ReasonUpstreamRefused {
		t.Fatalf("first change %s", r.Reason())
	}
	if r := c.next(t); !r.Allowed() {
		t.Fatalf("re-probe gave %s", r.Reason())
	}
	if n := s.calls.Load(); n != 1 {
		t.Fatalf("%d rounds after one refusal", n)
	}
}

// A round that started before a refusal cannot reopen the gate: its answer predates it.
func TestGateRefusalDuringRoundDiscardsItsAnswer(t *testing.T) {
	hold := make(chan struct{})
	s := &script{results: []Result{okResult(t), deny(ReasonProbeDenied)}, hold: hold, entered: make(chan struct{}, 4)}
	c := newChanges()
	g := NewGate(s.eval, c.note)
	tick, _ := runGate(t, g)

	tick <- time.Time{}
	<-s.entered
	g.Refused()
	hold <- struct{}{} // the stale round answers ok
	if r := c.next(t); r.Reason() != ReasonUpstreamRefused {
		t.Fatalf("first change %s", r.Reason())
	}
	<-s.entered // the queued round after the refusal
	if allowsAny(g) {
		t.Fatal("a round begun before the refusal reopened the gate")
	}
	hold <- struct{}{}
	if r := c.next(t); r.Reason() != ReasonProbeDenied {
		t.Fatalf("queued round gave %s", r.Reason())
	}
	if n := s.calls.Load(); n != 2 {
		t.Fatalf("%d rounds", n)
	}
}

// Refusals while a round runs queue one more round, not one each.
func TestGateCoalescesRefusals(t *testing.T) {
	hold := make(chan struct{})
	s := &script{hold: hold, entered: make(chan struct{}, 8)}
	for i := 0; i < 4; i++ {
		s.results = append(s.results, okResult(t))
	}
	g := NewGate(s.eval, nil)
	runGate(t, g)
	g.Refused()
	<-s.entered
	for i := 0; i < 20; i++ {
		g.Refused()
	}
	close(hold)
	deadline := time.Now().Add(5 * time.Second)
	for !g.Current().Allowed() {
		if time.Now().After(deadline) {
			t.Fatalf("never reopened: %s", g.Current().Reason())
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if n := s.calls.Load(); n != 2 {
		t.Fatalf("%d rounds for a burst of refusals, want 2", n)
	}
}

// A failed round fails closed and is not retried: the next round waits for a tick or refusal.
func TestGateFailedRoundNotRetried(t *testing.T) {
	s := &script{results: []Result{deny(ReasonUpstreamTimeout)}}
	c := newChanges()
	g := NewGate(s.eval, c.note)
	g.Set(okResult(t))
	c.next(t)
	tick, _ := runGate(t, g)
	tick <- time.Time{}
	if r := c.next(t); r.Reason() != ReasonUpstreamTimeout || allowsAny(g) {
		t.Fatalf("failed round left %s", r.Reason())
	}
	time.Sleep(150 * time.Millisecond)
	if n := s.calls.Load(); n != 1 {
		t.Fatalf("%d rounds: a failure was retried", n)
	}
}

func TestGatePanicFailsClosed(t *testing.T) {
	c := newChanges()
	g := NewGate(func(context.Context) Result { panic("role owner " + testKey) }, c.note)
	g.Set(okResult(t))
	c.next(t)
	tick, _ := runGate(t, g)
	tick <- time.Time{}
	if r := c.next(t); r.Allowed() || r.Reason() != ReasonUpstreamUnavailable {
		t.Fatalf("panic left %s", r.Reason())
	}
	tick <- time.Time{} // Run survived the panic
	c.none(t, 50*time.Millisecond)
}

// Cancel ends Run and the round in flight; no round starts after it.
func TestGateRunStopsOnCancel(t *testing.T) {
	s := &script{hold: make(chan struct{}), entered: make(chan struct{}, 2)}
	g := NewGate(s.eval, nil)
	tick, stop := runGate(t, g)
	go func() { tick <- time.Time{} }()
	<-s.entered
	stop()
	s.mu.Lock()
	ctx := s.ctxs[0]
	s.mu.Unlock()
	if ctx.Err() == nil {
		t.Fatal("round context not canceled")
	}
	g.Refused()
	time.Sleep(50 * time.Millisecond)
	if n := s.calls.Load(); n != 1 {
		t.Fatalf("%d rounds after stop", n)
	}
	if allowsAny(g) {
		t.Fatal("stopped gate allows")
	}
}

func TestGateConcurrentReads(t *testing.T) {
	g := NewGate((&script{}).eval, nil)
	ok := okResult(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				g.Allowed("title.hide")
				_ = g.Current()
			}
		}()
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if (i+j)%2 == 0 {
					g.Set(ok)
				} else {
					g.Refused()
				}
			}
		}(i)
	}
	wg.Wait()
}

// Every upstream call of an evaluation round carries the probe mark, so the 401 and 403 the
// probes themselves draw are not mistaken for a refusal of TV traffic.
func TestEvaluateMarksProbeCalls(t *testing.T) {
	var mu sync.Mutex
	var marks []bool
	rt := &markRT{inner: &fakeRT{next: routed(ok200(encode(t, meBody(nil))), func(string) reply { return reply{status: 403} })},
		seen: func(req *http.Request) {
			mu.Lock()
			marks = append(marks, IsProbe(req.Context()))
			mu.Unlock()
		}}
	if r := newEval(t, rt, time.Second).Evaluate(context.Background()); r.Reason() != ReasonProbeDenied {
		t.Fatalf("reason %s", r.Reason())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(marks) != 2 {
		t.Fatalf("%d calls, want /auth/me and one probe", len(marks))
	}
	for i, m := range marks {
		if !m {
			t.Fatalf("call %d not marked as a probe", i)
		}
	}
	if IsProbe(context.Background()) || IsProbe(nil) { //nolint:staticcheck // nil is part of the contract
		t.Fatal("an unmarked context reads as a probe")
	}
}

type markRT struct {
	inner http.RoundTripper
	seen  func(*http.Request)
}

func (m *markRT) RoundTrip(req *http.Request) (*http.Response, error) {
	m.seen(req)
	return m.inner.RoundTrip(req)
}

// Denied builds a closed reading with a fixed reason; it can never allow anything.
func TestDeniedNeverAllows(t *testing.T) {
	for _, r := range append(AllReasons(), "", "anything") {
		d := Denied(r)
		if d.Allowed() || d.Reason() != r || d.IDs() != nil || d.Has("title.hide") {
			t.Fatalf("Denied(%q) allows or changes its reason", r)
		}
	}
}
