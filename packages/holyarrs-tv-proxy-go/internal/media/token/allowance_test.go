package token

import (
	"sync"
	"testing"
)

func TestAllowanceStartsAt256MiB(t *testing.T) {
	if got := NewAllowance().Left(); got != 256<<20 {
		t.Fatalf("Left = %d, want %d", got, 256<<20)
	}
}

func TestAllowanceTakeGrantsAtMostWhatIsLeft(t *testing.T) {
	a := NewAllowance()
	if got := a.Take(100); got != 100 {
		t.Fatalf("Take(100) = %d", got)
	}
	if got := a.Take(256 << 20); got != 256<<20-100 {
		t.Fatalf("Take(rest+) = %d", got)
	}
	if a.Left() != 0 {
		t.Fatalf("Left = %d, want 0", a.Left())
	}
	if got := a.Take(1); got != 0 {
		t.Fatalf("Take on empty = %d", got)
	}
}

func TestAllowanceRefundReturnsUnusedBytes(t *testing.T) {
	a := NewAllowance()
	a.Take(a.Left())
	a.Refund(10)
	if a.Left() != 10 {
		t.Fatalf("Left = %d, want 10", a.Left())
	}
}

func TestAllowanceIgnoresNegativeAndNeverExceedsTheCap(t *testing.T) {
	a := NewAllowance()
	if got := a.Take(-5); got != 0 || a.Left() != 256<<20 {
		t.Fatalf("Take(-5) = %d, Left = %d", got, a.Left())
	}
	a.Refund(-5)
	a.Refund(1 << 40)
	if a.Left() != 256<<20 {
		t.Fatalf("Left = %d, want cap", a.Left())
	}
}

func TestAllowanceConservesBytesUnderConcurrency(t *testing.T) {
	a := NewAllowance()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var outstanding int64
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 2000; i++ {
				got := a.Take(int64(64<<10) + int64(g))
				used := got / 2
				a.Refund(got - used)
				mu.Lock()
				outstanding += used
				mu.Unlock()
			}
		}(g)
	}
	wg.Wait()
	if left := a.Left(); left < 0 || left+outstanding != 256<<20 {
		t.Fatalf("Left %d + used %d != cap", left, outstanding)
	}
}

func TestAllowanceRefundCannotOverflow(t *testing.T) {
	a := NewAllowance()
	a.Take(10)
	a.Refund(1<<63 - 1)
	if a.Left() != 256<<20 {
		t.Fatalf("Left = %d, want cap", a.Left())
	}
}
