package token

import (
	"testing"
	"time"
)

func TestFloorSecondsRoundsTowardNegativeInfinity(t *testing.T) {
	cases := map[time.Duration]time.Duration{
		0:                                 0,
		time.Nanosecond:                   0,
		1500 * time.Millisecond:           time.Second,
		2 * time.Second:                   2 * time.Second,
		-time.Nanosecond:                  -time.Second,
		-1500 * time.Millisecond:          -2 * time.Second,
		-2 * time.Second:                  -2 * time.Second,
		-2*time.Second - time.Millisecond: -3 * time.Second,
	}
	for in, want := range cases {
		if got := floorSeconds(in); got != want {
			t.Errorf("floorSeconds(%v) = %v, want %v", in, got, want)
		}
	}
}

func TestErrorMessagesAreFixedAndDistinct(t *testing.T) {
	if got := (&Error{Status: 404}).Error(); got != "token: no preview" {
		t.Errorf("404 message %q", got)
	}
	if got := (&Error{Status: 503}).Error(); got != "token: preview unavailable" {
		t.Errorf("503 message %q", got)
	}
}

// The empty slot is a zero record; with a monotonic clock below zero it would look live unless
// the table checks that something is held.
func TestAnEmptyTableNeverAnswersEvenWithANegativeClock(t *testing.T) {
	c := newClock()
	c.mono = -1000 * time.Second
	tb := newTable(t, c)
	if _, ok := tb.Get(""); ok {
		t.Error("Get on an empty table answered")
	}
	if _, ok := tb.Reusable(""); ok {
		t.Error("Reusable on an empty table answered")
	}
	if tb.Revoke("") {
		t.Error("Revoke on an empty table reported live")
	}
}

// A wall clock that jumps between the expiry check and the lifetime calculation yields a deadline
// already in the past (as Python's floor does), never a panic or a long-lived token.
func TestAWallJumpBetweenCheckAndHoldGivesADeadToken(t *testing.T) {
	c := newClock()
	calls := 0
	tb, _ := New(Config{
		Mono: c.Mono, Rand: &counterReader{},
		Wall: func() time.Time {
			calls++
			if calls > 1 {
				return c.wall.Add(12 * time.Minute)
			}
			return c.wall
		},
	})
	e, left, err := tb.Hold(0, movie, Source{URL: mp4, Expires: c.wall.Add(11 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if left >= 0 || tb.Live(e) {
		t.Fatalf("left = %d, live = %v; want a dead token", left, tb.Live(e))
	}
}
