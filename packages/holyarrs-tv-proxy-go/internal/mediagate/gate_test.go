package mediagate

import (
	"context"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/upstream"
)

func TestGateStartsClosedAndMakesNoCall(t *testing.T) {
	f := newServer(t)
	g, _ := newGate(t, f)
	if r := g.Current(); r != (Reading{State: Down, Reason: ReasonNotProbed}) {
		t.Fatalf("new gate reads %v", r)
	}
	if got := f.requests(); len(got) != 0 {
		t.Fatalf("New sent %q", got)
	}
	var none *Gate
	none.Refused()
	none.Run(context.Background(), nil)
	for _, r := range []Reading{none.Current(), New(nil, nil, nil).Current()} {
		if r != (Reading{State: Off, Reason: ReasonNotConfigured}) {
			t.Errorf("no media server reads %v", r)
		}
	}
}

// A media server that does not answer holds up neither New nor Current.
func TestHungServerBlocksNoReader(t *testing.T) {
	f := newServer(t)
	arrived, release := make(chan struct{}), make(chan struct{})
	f.before = func(string) { arrived <- struct{}{}; <-release }
	defer close(release)
	g, _ := newGate(t, f)
	stop := run(t, g, newClock())
	<-arrived // a round is in flight and stays there
	got := make(chan Reading, 1)
	go func() { got <- g.Current() }()
	select {
	case r := <-got:
		if r.State != Down || r.Reason != ReasonNotProbed {
			t.Fatalf("reading %v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Current waited for the round")
	}
	stop()
}

// scripted is a Gate whose rounds give these reasons in turn, then the last one again.
func scripted(reasons ...Reason) (*Gate, *atomic.Int32) {
	g, calls := New(nil, nil, nil), &atomic.Int32{}
	g.eval = func(context.Context) Reading {
		n := int(calls.Add(1))
		return closed(reasons[min(n, len(reasons))-1])
	}
	return g, calls
}

// Down is tried again after 15 s, doubling to 10 min; Open and Off after 10 min; and either of them
// starts the doubling over.
func TestWaits(t *testing.T) {
	const s = time.Second
	down := ReasonTimeout
	for name, c := range map[string]struct {
		rounds []Reason
		waits  []time.Duration
	}{
		"down":  {[]Reason{down}, []time.Duration{15 * s, 30 * s, 60 * s, 120 * s, 240 * s, 480 * s, 600 * s, 600 * s}},
		"off":   {[]Reason{ReasonNoKey}, []time.Duration{600 * s, 600 * s}},
		"open":  {[]Reason{ReasonOK}, []time.Duration{600 * s, 600 * s}},
		"reset": {[]Reason{down, down, ReasonOK, down, ReasonNoKey, down}, []time.Duration{15 * s, 30 * s, 600 * s, 15 * s, 600 * s, 15 * s}},
	} {
		t.Run(name, func(t *testing.T) {
			g, calls := scripted(c.rounds...)
			clk := newClock()
			run(t, g, clk)
			var got []time.Duration
			for range c.waits {
				got = append(got, clk.wait(t))
				if int(calls.Load()) != len(got) {
					t.Fatalf("%d rounds before wait %d", calls.Load(), len(got))
				}
				if len(got) < len(c.waits) {
					clk.fire <- time.Time{}
				}
			}
			if !slices.Equal(got, c.waits) {
				t.Fatalf("waits %v, want %v", got, c.waits)
			}
		})
	}
}

// The boot case: the server comes up during the first short wait, and the Library with it.
func TestServerStartingLateOpens(t *testing.T) {
	f := newServer(t)
	f.set(infoPath, reply{status: 503})
	g, c := newGate(t, f)
	clk := newClock()
	run(t, g, clk)
	c.next(t, ReasonStatus)
	if d := clk.wait(t); d != 15*time.Second {
		t.Fatalf("first wait %v", d)
	}
	f.set(infoPath, reply{status: 200, body: `{}`})
	clk.fire <- time.Time{}
	if r := c.next(t, ReasonOK); r.UserID != testUser {
		t.Fatalf("user %q", r.UserID)
	}
}

// Refused closes the gate before it returns, and one round is made without waiting.
func TestRefusedClosesAtOnceAndProbesAgain(t *testing.T) {
	f := newServer(t)
	g, c := newGate(t, f)
	once(g)
	c.next(t, ReasonOK)
	g.Refused() // Run has not started, so nothing can have reopened it
	if r := g.Current(); r != (Reading{State: Off, Reason: ReasonRefused}) {
		t.Fatalf("after a refusal: %v", r)
	}
	c.next(t, ReasonRefused)
	clk := newClock()
	run(t, g, clk)
	c.next(t, ReasonOK)
	clk.wait(t)
	f.set(infoPath, reply{status: 401})
	g.Refused()
	c.next(t, ReasonRefused)
	c.next(t, ReasonKeyRefused) // clk never fired
}

// A round that began before a Refused cannot reopen the gate, whichever of its calls the refusal
// lands on, though every answer it gets is healthy. Only the round queued after it can.
func TestRefusalDuringRoundDiscardsItsAnswer(t *testing.T) {
	for _, at := range []string{infoPath, mePath, usersPath, "/Items"} {
		t.Run(at, func(t *testing.T) {
			f := newServer(t)
			arrived, release := make(chan struct{}), make(chan struct{})
			f.before = func(path string) {
				if path == at {
					arrived <- struct{}{}
					<-release
				}
			}
			g, c := newGate(t, f)
			clk := newClock()
			run(t, g, clk)
			<-arrived // the first round is inside this call
			g.Refused()
			c.next(t, ReasonRefused)
			release <- struct{}{}
			<-arrived // the queued round is inside the same call: the first is over
			if n := len(f.requests()); n <= 4 {
				t.Fatalf("the first round made %d calls: it was not a full healthy round", n)
			}
			if r := g.Current(); r != closed(ReasonRefused) {
				t.Fatalf("the stale round left %v", r)
			}
			if n := len(c.ch); n != 0 {
				t.Fatalf("the stale round reported %d changes", n)
			}
			release <- struct{}{}
			c.next(t, ReasonOK)
		})
	}
}

// A burst of refusals during a round queues one more, not one each.
func TestRefusalsCoalesce(t *testing.T) {
	g, calls := scripted(ReasonOK)
	inner := g.eval
	entered, release := make(chan struct{}), make(chan struct{})
	g.eval = func(ctx context.Context) Reading {
		entered <- struct{}{}
		<-release
		return inner(ctx)
	}
	clk := newClock()
	run(t, g, clk)
	<-entered
	for range 20 {
		g.Refused()
	}
	release <- struct{}{}
	clk.wait(t)
	<-entered
	release <- struct{}{}
	clk.wait(t) // idle again: a third round would have to enter before another wait
	select {
	case <-entered:
		t.Fatal("a third round started")
	case <-time.After(100 * time.Millisecond):
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("%d rounds", n)
	}
}

// An open gate is good for the key its round checked and no other. With another key in the file every
// way to ask reads closed and gives no key, a client on Gate.Key sends nothing, and a round is made at
// once: here it finds a user's token.
func TestOpenGateIsTiedToItsKey(t *testing.T) {
	for name, ask := range map[string]func(*testing.T, *Gate, *upstream.Client){
		"Current": func(t *testing.T, g *Gate, _ *upstream.Client) {
			if r := g.Current(); r != closed(ReasonKeyChanged) || r.State != Down {
				t.Errorf("reading %v", r)
			}
		},
		"Key": func(t *testing.T, g *Gate, _ *upstream.Client) {
			if g.Key() != "" {
				t.Error("Key gave a key no round checked")
			}
		},
		"client": func(t *testing.T, _ *Gate, c *upstream.Client) {
			if _, err := c.JSON(context.Background(), "/Items"); err == nil {
				t.Error("the read was answered")
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, file, c := newServer(t), newKeyFile(testKey), &changes{ch: make(chan Reading, 64)}
			raw := newClient(t, f, file.read, 5*time.Second)
			g := New(raw, file.read, c.note)
			tv := raw.WithKey(g.Key)
			if _, err := tv.JSON(context.Background(), "/Items"); err == nil || len(f.requests()) != 0 {
				t.Fatal("a read went out before the first round")
			}
			once(g)
			c.next(t, ReasonOK)
			if r := g.Current(); r != opened(testKey) || g.Key() != testKey {
				t.Fatalf("with its own key: %v", r)
			}
			if _, err := tv.JSON(context.Background(), "/Items"); err != nil {
				t.Fatal(err)
			}
			sent := len(f.requests())

			file.Store(otherKey)
			ask(t, g, tv)
			if n := len(f.requests()); n != sent {
				t.Fatalf("%d requests went out with the new key", n-sent)
			}
			c.next(t, ReasonKeyChanged)
			file.Store(testKey) // back again: closed all the same until a round says otherwise
			if r := g.Current(); r != closed(ReasonKeyChanged) || g.Key() != "" {
				t.Fatalf("swapped back: %v", r)
			}

			file.Store(otherKey)
			f.set(mePath, reply{status: 200, body: user(testUser, false)})
			g.Current()
			if n := len(g.kick); n != 1 {
				t.Fatalf("%d rounds queued", n)
			}
			run(t, g, newClock())
			c.next(t, ReasonUserToken)
		})
	}
}

// No file, or a reader that panics, is a different key too; and a nil gate has none.
func TestUnreadableKeyClosesAnOpenGate(t *testing.T) {
	for name, after := range map[string]func() string{
		"gone":  func() string { return "" },
		"panic": func() string { panic(testKey) },
	} {
		g, _ := newGate(t, newServer(t))
		if once(g).State != Open {
			t.Fatal("not open")
		}
		g.key = after
		if g.Key() != "" || g.Current() != closed(ReasonKeyChanged) {
			t.Errorf("%s: %v", name, g.Current())
		}
	}
	if (*Gate)(nil).Key() != "" {
		t.Error("a nil gate has a key")
	}
}

// A key read that began before a refusal cannot replace the refusal's reading.
func TestLateKeyReadLeavesTheRefusal(t *testing.T) {
	g, _ := newGate(t, newServer(t))
	once(g)
	g.key = func() string { g.Refused(); return otherKey }
	if r := g.Current(); r != closed(ReasonKeyChanged) {
		t.Errorf("the asker got %v", r)
	}
	if r := g.Current(); r != closed(ReasonRefused) {
		t.Errorf("the gate reads %v", r)
	}
}

// For the race detector, and the same property under load: whenever the gate opens, no refusal has
// come in since the round that opened it asked its first question.
func TestRefusedRace(t *testing.T) {
	g := New(nil, fixedKey, nil)
	var began uint64 // written by a round and read when it is stored, both on Run's goroutine
	g.eval = func(context.Context) Reading {
		g.mu.Lock()
		began = g.gen
		g.mu.Unlock()
		runtime.Gosched() // let refusals in
		return opened(testKey)
	}
	g.onChange = func(r Reading) { // under g.mu
		if r.State == Open && began != g.gen {
			t.Errorf("opened by a round that began %d refusals ago", g.gen-began)
		}
	}
	tick := make(chan time.Time)
	close(tick) // every wait ends at once
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); g.Run(ctx, func(time.Duration) <-chan time.Time { return tick }) }()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 500 {
				g.Refused()
				if r := g.Current(); (r.State == Open) != (r.UserID != "") {
					t.Errorf("torn reading %v", r)
				}
			}
		})
	}
	wg.Wait()
	// The last refusal is in; the round after it opens the gate.
	for end := time.Now().Add(10 * time.Second); g.Current().State != Open; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the gate never opened again")
		}
	}
	cancel()
	<-done
}

// Stopping ends the round in flight, leaves the gate closed and starts no other round.
func TestRunStops(t *testing.T) {
	f := newServer(t)
	f.set(usersPath, reply{hang: true})
	arrived := make(chan string, 8)
	f.before = func(path string) { arrived <- path }
	g, _ := newGate(t, f)
	stop := run(t, g, newClock())
	for range 3 {
		select {
		case <-arrived:
		case <-time.After(10 * time.Second):
			t.Fatal("the round never reached /Users")
		}
	}
	stop()
	if r := g.Current(); r != (Reading{State: Down, Reason: ReasonCanceled}) {
		t.Fatalf("stopped gate reads %v", r)
	}
	g.Refused()
	if n := len(f.requests()); n != 3 {
		t.Fatalf("%d calls", n)
	}
}
