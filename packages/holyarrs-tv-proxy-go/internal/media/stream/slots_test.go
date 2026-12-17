package stream

import (
	"errors"
	"sync"
	"testing"

	"holyarrs-tv-proxy-go/internal/media/token"
)

func TestPythonSlotCounts(t *testing.T) {
	if Streams != 2 || Segments != 4 || Manifests != 2 {
		t.Fatalf("%d %d %d", Streams, Segments, Manifests)
	}
}

func TestAThirdStreamWaitsForAFreeSlot(t *testing.T) {
	s := NewSlots(Streams)
	a, ok1 := s.TryAcquire()
	_, ok2 := s.TryAcquire()
	_, ok3 := s.TryAcquire()
	if !ok1 || !ok2 || ok3 || s.InUse() != 2 {
		t.Fatalf("%v %v %v in use %d", ok1, ok2, ok3, s.InUse())
	}
	a()
	a() // a second release frees nothing more
	if s.InUse() != 1 {
		t.Fatalf("in use %d", s.InUse())
	}
	if _, ok := s.TryAcquire(); !ok {
		t.Fatal("freed slot not reusable")
	}
	if _, ok := s.TryAcquire(); ok {
		t.Fatal("double release over-freed")
	}
}

func TestSlotsAreSafeForConcurrentUse(t *testing.T) {
	s := NewSlots(Segments)
	var wg sync.WaitGroup
	var mu sync.Mutex
	most := 0
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if release, ok := s.TryAcquire(); ok {
				mu.Lock()
				most = max(most, s.InUse())
				mu.Unlock()
				release()
			}
		}()
	}
	wg.Wait()
	if most > Segments || s.InUse() != 0 {
		t.Fatalf("most %d in use %d", most, s.InUse())
	}
}

func TestZeroOrNegativeSlotsAdmitNothing(t *testing.T) {
	for _, n := range []int{0, -1} {
		if _, ok := NewSlots(n).TryAcquire(); ok {
			t.Fatalf("%d slots admitted", n)
		}
	}
	var none *Slots
	if _, ok := none.TryAcquire(); ok || none.InUse() != 0 {
		t.Fatal("nil slots admitted")
	}
}

func TestAdmitChecksTheAllowanceBeforeTakingASlot(t *testing.T) {
	s := NewSlots(1)
	spent := token.NewAllowance()
	spent.Take(token.AllowanceCap)
	if _, err := Admit(spent, s); !errors.Is(err, ErrBudget) || statusOf(err) != 429 || s.InUse() != 0 {
		t.Fatalf("%v in use %d", err, s.InUse())
	}
	full := token.NewAllowance()
	release, err := Admit(full, s)
	if err != nil || s.InUse() != 1 {
		t.Fatalf("%v", err)
	}
	if _, err := Admit(full, s); !errors.Is(err, ErrBusy) || statusOf(err) != 429 {
		t.Fatalf("%v", err)
	}
	release()
	if _, err := Admit(nil, s); !errors.Is(err, ErrBudget) {
		t.Fatalf("nil allowance: %v", err)
	}
	if s.InUse() != 0 {
		t.Fatalf("in use %d", s.InUse())
	}
}

func TestValidRangesAreForwardedVerbatim(t *testing.T) {
	for _, v := range []string{"bytes=100-", "bytes=100-199", "bytes=7-7", "bytes=007-010",
		"bytes=999999999999-999999999999", "bytes=0-"} {
		got, err := CheckRange([]string{v})
		if err != nil || got != v {
			t.Fatalf("%q: %q %v", v, got, err)
		}
	}
	if got, err := CheckRange(nil); err != nil || got != "" {
		t.Fatalf("none: %q %v", got, err)
	}
}

func TestEveryOtherRangeIs416(t *testing.T) {
	for _, v := range []string{"bytes=-500", "bytes=0-1,3-4", "bytes=0-1, 3-4", "bytes=1-0", "bytes=200-100", "bytes= 0-",
		"bytes =0-", "bytes=0 -", "bytes=0- 1", "bytes=0- ", "bytes=0-\t", "bytes=1000000000000-",
		"bytes=0-1000000000000", "bytes=", "bytes=-", "Bytes=0-", "items=0-", "0-", "bytes=+1-",
		"bytes=0x1-", "bytes=1_0-", "bytes=\xb2-", "garbage", "", "bytes=0-\r\n 1", " bytes=0-", "bytes=0-1\n"} {
		if got, err := CheckRange([]string{v}); !errors.Is(err, ErrRange) || statusOf(err) != 416 || got != "" {
			t.Fatalf("%q: %q %v", v, got, err)
		}
	}
	if _, err := CheckRange([]string{"bytes=0-", "bytes=0-"}); !errors.Is(err, ErrRange) {
		t.Fatalf("two: %v", err)
	}
	if _, err := CheckRange([]string{}); err != nil {
		t.Fatalf("empty list: %v", err)
	}
}
