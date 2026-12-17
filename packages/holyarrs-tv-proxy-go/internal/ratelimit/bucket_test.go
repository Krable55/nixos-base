package ratelimit

import (
	"math"
	"sync"
	"testing"
	"time"
)

// cupBucketClock is a hand-driven monotonic clock.
type cupBucketClock struct {
	mu  sync.Mutex
	now time.Duration
}

func (c *cupBucketClock) Now() time.Duration  { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *cupBucketClock) Set(d time.Duration) { c.mu.Lock(); c.now = d; c.mu.Unlock() }
func (c *cupBucketClock) Add(d time.Duration) { c.mu.Lock(); c.now += d; c.mu.Unlock() }

func cupTakes(b *Bucket, n int) []bool {
	out := make([]bool, n)
	for i := range out {
		out[i] = b.Take()
	}
	return out
}

func cupSixThenRefused() []bool { return []bool{true, true, true, true, true, true, false} }

func cupEqualBools(a, b []bool) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Port of test_search.py BucketTest.test_six_then_refused_then_refilled_at_one_and_a_half_a_second.
func TestBucketSixThenRefusedThenRefilled(t *testing.T) {
	clk := &cupBucketClock{now: 10 * time.Second}
	b := NewBucket(6, 1.5, clk.Now)
	if got := cupTakes(b, 7); !cupEqualBools(got, cupSixThenRefused()) {
		t.Fatalf("initial burst = %v", got)
	}
	clk.Add(500 * time.Millisecond)
	if b.Take() {
		t.Fatal("0.75 of a token must be refused")
	}
	clk.Add(200 * time.Millisecond)
	if !b.Take() {
		t.Fatal("1.05 tokens must be granted")
	}
	if b.Take() {
		t.Fatal("0.05 tokens must be refused")
	}
	clk.Add(100 * time.Second)
	if got := cupTakes(b, 7); !cupEqualBools(got, cupSixThenRefused()) {
		t.Fatalf("never above capacity: %v", got)
	}
}

// Port of test_a_clock_that_goes_back_gives_nothing.
func TestBucketClockGoingBackGivesNothing(t *testing.T) {
	clk := &cupBucketClock{now: 10 * time.Second}
	b := NewBucket(1, 1.5, clk.Now)
	if !b.Take() {
		t.Fatal("first take")
	}
	clk.Set(5 * time.Second)
	if b.Take() {
		t.Fatal("a clock that went back must give nothing")
	}
	// The stamp follows the clock back (Python: stamp = now), so refill resumes from there.
	clk.Add(time.Second)
	if !b.Take() {
		t.Fatal("refill resumes from the reduced stamp")
	}
}

func TestBucketZeroCapacityAndZeroRate(t *testing.T) {
	clk := &cupBucketClock{}
	if NewBucket(0, 1.5, clk.Now).Take() {
		t.Fatal("capacity 0 grants nothing")
	}
	clk.Add(time.Hour)
	z := NewBucket(1, 0, clk.Now)
	if !z.Take() || z.Take() {
		t.Fatal("rate 0: one token, never refilled")
	}
	clk.Add(time.Hour)
	if z.Take() {
		t.Fatal("rate 0 never refills")
	}
}

func TestBucketHostileParametersDoNotPanicOrOverGrant(t *testing.T) {
	clk := &cupBucketClock{}
	for _, rate := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -3} {
		for _, capacity := range []int{-5, 0, 1, 3, math.MaxInt32} {
			b := NewBucket(capacity, rate, clk.Now)
			granted := 0
			for i := 0; i < 50; i++ {
				clk.Add(time.Second)
				if b.Take() {
					granted++
				}
			}
			limit := capacity
			if capacity < 0 {
				limit = 0
			}
			if math.IsInf(rate, 1) {
				continue // an infinite rate refills to capacity each take
			}
			if granted > limit {
				t.Fatalf("rate %v capacity %d granted %d", rate, capacity, granted)
			}
		}
	}
	if NewBucket(1, 1, nil) == nil {
		t.Fatal("nil clock constructor must not panic")
	}
}

func TestBucketConcurrentTakesNeverExceedCapacity(t *testing.T) {
	clk := &cupBucketClock{}
	b := NewBucket(6, 0, clk.Now)
	var wg sync.WaitGroup
	var mu sync.Mutex
	granted := 0
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if b.Take() {
				mu.Lock()
				granted++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if granted != 6 {
		t.Fatalf("granted %d, want 6", granted)
	}
}

// Fuzz-style state sequence: random steps never panic and never grant more than
// capacity + elapsed*rate.
func FuzzBucketSequence(f *testing.F) {
	f.Add([]byte{1, 2, 3, 200, 0, 0, 255})
	f.Fuzz(func(t *testing.T, steps []byte) {
		clk := &cupBucketClock{now: time.Second}
		b := NewBucket(6, 1.5, clk.Now)
		granted := 0
		var elapsed time.Duration
		for _, s := range steps {
			switch s % 3 {
			case 0:
				if b.Take() {
					granted++
				}
			case 1:
				d := time.Duration(s) * 10 * time.Millisecond
				clk.Add(d)
				elapsed += d
			default:
				clk.Set(clk.Now() - time.Duration(s)*time.Millisecond) // the clock may go back
			}
		}
		if float64(granted) > 6+1.5*elapsed.Seconds()+1e-9 {
			t.Fatalf("granted %d over %v", granted, elapsed)
		}
	})
}
