package ratelimit

import (
	"fmt"
	"sync"
	"testing"
)

func TestSlotsNeverExceedTheLimitAndNeverBlock(t *testing.T) {
	s := NewSlots(4)
	for i := 0; i < 4; i++ {
		if !s.TryAcquire() {
			t.Fatalf("slot %d refused", i)
		}
	}
	if s.TryAcquire() {
		t.Fatal("fifth slot granted")
	}
	s.Release()
	if !s.TryAcquire() || s.TryAcquire() {
		t.Fatal("a released slot is reusable exactly once")
	}
}

// Python's BoundedSemaphore raises on over-release; here it must be ignored,
// never panic, and never mint capacity.
func TestSlotsOverReleaseIsIgnored(t *testing.T) {
	s := NewSlots(2)
	for i := 0; i < 10; i++ {
		s.Release()
	}
	if !s.TryAcquire() || !s.TryAcquire() || s.TryAcquire() {
		t.Fatal("over-release minted capacity")
	}
}

func TestSlotsZeroOrNegativeGrantNothing(t *testing.T) {
	for _, n := range []int{0, -3} {
		s := NewSlots(n)
		if s.TryAcquire() {
			t.Fatalf("NewSlots(%d) granted", n)
		}
		s.Release()
	}
}

func TestSlotsRace(t *testing.T) {
	s := NewSlots(4)
	var wg sync.WaitGroup
	var mu sync.Mutex
	held, peak := 0, 0
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !s.TryAcquire() {
				return
			}
			mu.Lock()
			held++
			if held > peak {
				peak = held
			}
			mu.Unlock()
			mu.Lock()
			held--
			mu.Unlock()
			s.Release()
		}()
	}
	wg.Wait()
	if peak > 4 {
		t.Fatalf("peak %d", peak)
	}
}

func TestRefusalsCountPerNameAndClearAtTheBound(t *testing.T) {
	r := NewRefusals(3)
	r.Add("a")
	r.Add("a")
	r.Add("b")
	if r.Count("a") != 2 || r.Count("b") != 1 || r.Count("zzz") != 0 {
		t.Fatal("counts")
	}
	// Python: clear when len >= kept *before* counting the new name.
	r.Add("c") // len 2 -> 3 entries
	r.Add("d") // len 3 >= 3: cleared, then d=1
	if r.Count("a") != 0 || r.Count("d") != 1 {
		t.Fatalf("not cleared at the bound: a=%d d=%d", r.Count("a"), r.Count("d"))
	}
	// Existing names at the bound are cleared too (Python does not special-case them).
	r.Add("e")
	r.Add("f")
	r.Add("d")
	if r.Count("d") != 1 || r.Count("e") != 0 {
		t.Fatalf("d=%d e=%d", r.Count("d"), r.Count("e"))
	}
}

func TestRefusalsStayBoundedUnderManyNames(t *testing.T) {
	r := NewRefusals(1024)
	for i := 0; i < 10000; i++ {
		r.Add(fmt.Sprint("name", i))
		if r.Len() > 1024 {
			t.Fatalf("len %d", r.Len())
		}
	}
}

func TestRefusalsRace(t *testing.T) {
	r := NewRefusals(8)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				r.Add(fmt.Sprint(i % 13))
				_ = r.Count("1")
			}
		}(i)
	}
	wg.Wait()
	if r.Len() > 8 {
		t.Fatal("unbounded")
	}
}
