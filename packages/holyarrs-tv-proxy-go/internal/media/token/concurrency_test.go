package token

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// settle waits for goroutines started by a test to exit and fails if more remain than before.
func settle(t *testing.T, before int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > before {
		if time.Now().After(deadline) {
			buf := make([]byte, 1<<16)
			t.Fatalf("goroutine leak: %d before, %d after\n%s", before, runtime.NumGoroutine(), buf[:runtime.Stack(buf, true)])
		}
		runtime.Gosched()
		time.Sleep(time.Millisecond)
	}
}

func TestLifecycleUnderContentionKeepsEveryInvariant(t *testing.T) {
	before := runtime.NumGoroutine()
	c := newClock()
	tb := newTable(t, c)
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		issued  = map[string]bool{}
		granted atomic.Int64
	)
	titles := []string{movie, show, "movie:1"}
	for g := 0; g < 24; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			var mine []Entry
			for i := 0; i < 400; i++ {
				switch (g + i) % 9 {
				case 0, 1, 2:
					e, left, err := tb.Hold(tb.Ticket(), titles[(g+i)%3], Source{URL: mp4, Audio: true, Expires: far(c), HLS: "h"})
					if err != nil {
						var pe *Error
						if !errors.As(err, &pe) || (pe.Status != 404 && pe.Status != 503) {
							t.Errorf("unexpected hold error %v", err)
						}
						continue
					}
					if left < 0 || left > 1200 {
						t.Errorf("left = %d", left)
					}
					mu.Lock()
					issued[e.Token()] = true
					mu.Unlock()
					mine = append(mine, e)
				case 3, 4:
					if len(mine) > 0 {
						e := mine[i%len(mine)]
						if got, ok := tb.Get(e.Token()); ok && (got.Token() != e.Token() || got.Title() != e.Title()) {
							t.Errorf("Get returned a different record")
						}
						if closedCh(e.Revoked()) && tb.Live(e) {
							t.Errorf("a token whose Revoked channel fired is still live")
						}
					}
				case 5:
					if len(mine) > 0 {
						tb.Revoke(mine[i%len(mine)].Token())
					}
				case 6:
					if i%97 == 0 {
						tb.RevokeAll()
					}
				case 7:
					if len(mine) > 0 {
						a := mine[i%len(mine)].Allowance()
						n := a.Take(4096)
						granted.Add(n)
						a.Refund(n / 2)
						granted.Add(-n / 2)
						if l := a.Left(); l < 0 || l > AllowanceCap {
							t.Errorf("allowance %d out of range", l)
						}
					}
				case 8:
					tb.Reusable(titles[i%3])
					c.Advance(time.Duration(i%7) * time.Second)
				}
			}
		}(g)
	}
	wg.Wait()
	for tok := range issued {
		if len(tok) != 32 {
			t.Fatalf("token %q", tok)
		}
	}
	if len(issued) < 10 {
		t.Fatalf("only %d tokens issued; the workload did nothing", len(issued))
	}
	tb.Close()
	for tok := range issued {
		if _, ok := tb.Get(tok); ok {
			t.Fatal("a token survived Close")
		}
	}
	settle(t, before)
}

func closedCh(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func TestNoHoldSucceedsAfterCloseReturns(t *testing.T) {
	for round := 0; round < 50; round++ {
		c := newClock()
		tb := newTable(t, c)
		var closedDone atomic.Bool
		var wg sync.WaitGroup
		start := make(chan struct{})
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				for i := 0; i < 200; i++ {
					wasClosed := closedDone.Load()
					_, _, err := tb.Hold(tb.Ticket(), show, Source{URL: mp4, Expires: far(c)})
					if wasClosed && !errors.Is(err, ErrClosed) {
						t.Errorf("Hold succeeded after Close returned: %v", err)
						return
					}
				}
			}()
		}
		close(start)
		runtime.Gosched()
		tb.Close()
		closedDone.Store(true)
		wg.Wait()
	}
}

func TestEveryWaiterIsReleasedWhenTheTokenIsReplaced(t *testing.T) {
	before := runtime.NumGoroutine()
	c := newClock()
	tb := newTable(t, c)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		e := hold(t, tb, c, fmt.Sprintf("title:%d", i), mp4)
		for w := 0; w < 5; w++ {
			wg.Add(1)
			go func() { defer wg.Done(); <-e.Revoked() }()
		}
	}
	hold(t, tb, c, "last", mp4)
	tb.Close()
	wg.Wait()
	settle(t, before)
}

func TestARevokeRaceWithReuseNeverResurrects(t *testing.T) {
	for round := 0; round < 200; round++ {
		c := newClock()
		tb := newTable(t, c)
		e := hold(t, tb, c, movie, mp4)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); tb.Revoke(e.Token()) }()
		var again Entry
		go func() {
			defer wg.Done()
			again, _, _ = tb.Hold(tb.Ticket(), movie, Source{URL: mp4, Expires: far(c)})
		}()
		wg.Wait()
		if again.Token() == e.Token() {
			// Reuse won the race, so the revoke followed it: the token must now be dead.
			if _, ok := tb.Get(e.Token()); ok {
				t.Fatal("token live after a revoke that completed")
			}
		} else if _, ok := tb.Get(e.Token()); ok {
			t.Fatal("old token live after replacement")
		}
	}
}
