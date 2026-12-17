package cache

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestStressRaceHeavy hammers one cache with concurrent readers whose loaders succeed, fail,
// panic, hang or watch their context, while callers cancel and the clock jumps. It checks
// what must hold whatever the interleaving: no panic or deadlock, the bound, only values some
// loader produced for that very key, and no goroutine left once the cache is closed.
func TestStressRaceHeavy(t *testing.T) {
	const keys, workers, rounds, capacity = 12, 24, 120, 6
	clk := newCupClock()
	c := New[string](Config{Policy: Policy{Fresh: 10 * time.Second, Stale: 60 * time.Second, Timeout: 3 * time.Second},
		Entries: capacity, Clock: clk.clock(), OnTimeout: func(string) {}})
	var produced sync.Map // key -> set of values loaders returned
	var serial atomic.Int64
	loader := func(rng *rand.Rand, key string) Loader[string] {
		mode, delay := rng.Intn(8), time.Duration(rng.Intn(3))*time.Millisecond // drawn here: loaders run on other goroutines
		return func(ctx context.Context) (string, error) {
			switch mode {
			case 0:
				panic("stress panic")
			case 1:
				return "", cupUnavailable
			case 2:
				return "", cupAuth
			case 3:
				return "", cupMissing
			case 4:
				select { // watches its context
				case <-ctx.Done():
					return "", ctx.Err()
				case <-time.After(delay):
				}
			case 5:
				time.Sleep(delay / 2) // ignores its context, briefly
			}
			v := fmt.Sprintf("%s#%d", key, serial.Add(1))
			set, _ := produced.LoadOrStore(key, &sync.Map{})
			set.(*sync.Map).Store(v, true)
			return v, nil
		}
	}
	stop := make(chan struct{})
	var drivers sync.WaitGroup
	drivers.Add(2)
	go func() { // the clock jumps, forward mostly and sometimes back
		defer drivers.Done()
		rng := rand.New(rand.NewSource(7))
		for {
			select {
			case <-stop:
				return
			default:
			}
			switch rng.Intn(4) {
			case 0:
				clk.Advance(time.Duration(rng.Intn(15)) * time.Second)
			case 1:
				clk.Advance(time.Duration(rng.Intn(4000)) * time.Millisecond)
			case 2:
				clk.Set(clk.Mono() - time.Duration(rng.Intn(5))*time.Second)
			default:
				clk.Advance(time.Millisecond)
			}
			time.Sleep(50 * time.Microsecond)
		}
	}()
	go func() { // the bound is checked all the time, not just at the end
		defer drivers.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if n := c.Len(); n > capacity {
				t.Errorf("len %d over bound %d", n, capacity)
				return
			}
			time.Sleep(20 * time.Microsecond)
		}
	}()
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(w) + 1))
			for r := 0; r < rounds; r++ {
				ctx := context.Background()
				var cancel context.CancelFunc = func() {}
				if rng.Intn(4) == 0 {
					ctx, cancel = context.WithCancel(ctx)
					time.AfterFunc(time.Duration(rng.Intn(500))*time.Microsecond, cancel)
				}
				var items []Item[string]
				for n := 1 + rng.Intn(3); n > 0; n-- {
					k := fmt.Sprintf("k%d", rng.Intn(keys))
					items = append(items, Item[string]{Key: k, Load: loader(rng, k)})
				}
				until := Forever
				if rng.Intn(3) == 0 {
					until = clk.Mono() + time.Duration(rng.Intn(2000))*time.Millisecond
				}
				got, err := c.Get(ctx, items, until)
				cancel()
				if err != nil {
					var pe *PanicError
					if !errors.Is(err, context.Canceled) && !errors.As(err, &pe) && !errors.Is(err, cupMissing) {
						t.Errorf("unexpected error: %v", err)
						return
					}
					continue
				}
				for k, e := range got {
					set, ok := produced.Load(k)
					if !ok {
						t.Errorf("%s: value %q with no producer", k, e.Value)
						return
					}
					if _, ok := set.(*sync.Map).Load(e.Value); !ok || !strings.HasPrefix(e.Value, k+"#") {
						t.Errorf("%s: value %q was never produced for this key", k, e.Value)
						return
					}
				}
			}
		}(w)
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("stress run deadlocked")
	}
	close(stop)
	drivers.Wait()
	c.Close()
	c.Wait()
	cupNoLeak(t)
	if c.Len() > capacity {
		t.Fatalf("len %d", c.Len())
	}
}

// Closing while callers are mid-wait never strands one.
func TestCloseWhileManyAreWaiting(t *testing.T) {
	clk := newCupClock()
	c := New[string](Config{Policy: cupHome, Clock: clk.clock()})
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			k := fmt.Sprint("k", i%5)
			_, _ = c.Get(context.Background(), []Item[string]{{Key: k, Load: func(ctx context.Context) (string, error) {
				<-ctx.Done()
				return "", ctx.Err()
			}}}, Forever)
		}(i)
	}
	cupEventually(t, "waiters", func() bool {
		n := 0
		for i := 0; i < 5; i++ {
			w, _ := c.Inflight(fmt.Sprint("k", i))
			n += w
		}
		return n >= 1
	})
	c.Close()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a caller was stranded by Close")
	}
	c.Wait()
	cupNoLeak(t)
}
