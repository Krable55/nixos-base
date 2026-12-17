package token

import (
	"errors"
	"testing"
	"time"
)

func status(err error) int {
	var pe *Error
	if errors.As(err, &pe) {
		return pe.Status
	}
	return 0
}

func TestTicketsCountFromZero(t *testing.T) {
	tb := newTable(t, newClock())
	for want := uint64(0); want < 3; want++ {
		if got := tb.Ticket(); got != want {
			t.Fatalf("Ticket = %d, want %d", got, want)
		}
	}
}

func TestSameTitleReusesItsTokenURLExpiryAndAudio(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	first := hold(t, tb, c, movie, mp4)
	c.Advance(100 * time.Second)
	again, left, err := tb.Hold(tb.Ticket(), movie, Source{URL: "https://other.googlevideo.com/x", Audio: false, Expires: far(c)})
	if err != nil {
		t.Fatal(err)
	}
	if again.Token() != first.Token() || again.URL() != mp4 || !again.Audio() || left != 1100 {
		t.Fatalf("reuse: token same=%v url=%q audio=%v left=%d", again.Token() == first.Token(), again.URL(), again.Audio(), left)
	}
	if again.Allowance() != first.Allowance() {
		t.Fatal("a reused token got a new allowance")
	}
}

func TestATokenIsReusedOnlyWhileThirtySecondsRemain(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	first := hold(t, tb, c, movie, mp4)
	c.Advance(1170 * time.Second)
	e, left, err := tb.Hold(tb.Ticket(), movie, Source{URL: mp4, Expires: far(c)})
	if err != nil || e.Token() != first.Token() || left != 30 {
		t.Fatalf("at 30s left: err=%v same=%v left=%d", err, e.Token() == first.Token(), left)
	}
	c.Advance(time.Second)
	e, left, err = tb.Hold(tb.Ticket(), movie, Source{URL: mp4, Expires: far(c)})
	if err != nil || e.Token() == first.Token() || left != 1200 {
		t.Fatalf("at 29s left: err=%v same=%v left=%d", err, e.Token() == first.Token(), left)
	}
	if _, ok := tb.Get(first.Token()); ok {
		t.Fatal("the replaced token still answers")
	}
}

func TestReuseBoundaryIsExactToTheNanosecond(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	first := hold(t, tb, c, movie, mp4)
	c.Advance(1170*time.Second + time.Nanosecond) // 30s - 1ns left
	if got, _ := tb.Reusable(movie); got.Token() == first.Token() {
		t.Fatal("Reusable offered a token with under 30s left")
	}
	e, _, _ := tb.Hold(tb.Ticket(), movie, Source{URL: mp4, Expires: far(c)})
	if e.Token() == first.Token() {
		t.Fatal("Hold reused a token with under 30s left")
	}
}

func TestANewTitleRevokesTheOlderToken(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	m := hold(t, tb, c, movie, mp4)
	s := hold(t, tb, c, show, mp4)
	if _, ok := tb.Get(m.Token()); ok {
		t.Fatal("the older title's token survived")
	}
	if _, ok := tb.Get(s.Token()); !ok {
		t.Fatal("the newest token is not live")
	}
	again := hold(t, tb, c, movie, mp4)
	if again.Token() == m.Token() || again.Token() == s.Token() {
		t.Fatal("a revoked token was reissued")
	}
	if _, ok := tb.Get(s.Token()); ok {
		t.Fatal("show survived the movie's return")
	}
}

func TestAnExpiredTokenIsReplacedNotReused(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	first := hold(t, tb, c, movie, mp4)
	c.Advance(Lifetime)
	if e := hold(t, tb, c, movie, mp4); e.Token() == first.Token() {
		t.Fatal("an expired token was reused")
	}
}

func TestAFailedHoldRevokesNothing(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	first := hold(t, tb, c, movie, mp4)
	_, _, err := tb.Hold(tb.Ticket(), show, Source{URL: mp4, Expires: c.Wall().Add(time.Minute)})
	if status(err) != 404 {
		t.Fatalf("err = %v", err)
	}
	if _, ok := tb.Get(first.Token()); !ok {
		t.Fatal("a refused request revoked the live token")
	}
}

func TestASlowOlderRequestCannotRevokeANewerToken(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	old, newer := tb.Ticket(), tb.Ticket()
	s, _, err := tb.Hold(newer, show, Source{URL: mp4, Expires: far(c)})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = tb.Hold(old, movie, Source{URL: mp4, Expires: far(c)})
	if status(err) != 503 {
		t.Fatalf("overtaken request: err = %v, want 503", err)
	}
	if _, ok := tb.Get(s.Token()); !ok {
		t.Fatal("the overtaken request revoked the newer token")
	}
}

func TestAnEqualTicketIsNotOvertaken(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	if _, _, err := tb.Hold(7, movie, Source{URL: mp4, Expires: far(c)}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := tb.Hold(7, show, Source{URL: mp4, Expires: far(c)}); err != nil {
		t.Fatalf("equal ticket refused: %v", err)
	}
}

func TestOvertakingIsRememberedAfterTheTokenExpires(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	if _, _, err := tb.Hold(5, movie, Source{URL: mp4, Expires: far(c)}); err != nil {
		t.Fatal(err)
	}
	c.Advance(time.Hour)
	if _, _, err := tb.Hold(4, show, Source{URL: mp4, Expires: far(c)}); status(err) != 503 {
		t.Fatalf("err = %v, want 503", err)
	}
}

func TestAnOlderTicketStillReusesItsOwnTitleAndKeepsTheNewerTicket(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	first, _, _ := tb.Hold(9, movie, Source{URL: mp4, Expires: far(c)})
	again, _, err := tb.Hold(3, movie, Source{URL: mp4, Expires: far(c)})
	if err != nil || again.Token() != first.Token() || again.Ticket() != 9 {
		t.Fatalf("err=%v same=%v ticket=%d", err, again.Token() == first.Token(), again.Ticket())
	}
	newer, _, _ := tb.Hold(12, movie, Source{URL: mp4, Expires: far(c)})
	if newer.Ticket() != 12 {
		t.Fatalf("ticket = %d, want 12", newer.Ticket())
	}
}

func TestReuseKeepsHeldHLSAndAdoptsOneOnlyWhenNoneIsHeld(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	tb.Hold(0, movie, Source{URL: mp4, Expires: far(c)})
	e, _, _ := tb.Hold(1, movie, Source{Expires: far(c), HLS: "first"})
	if e.HLS() != "first" {
		t.Fatalf("HLS = %v, want first", e.HLS())
	}
	e, _, _ = tb.Hold(2, movie, Source{Expires: far(c), HLS: "second"})
	if e.HLS() != "first" {
		t.Fatalf("HLS = %v, want first kept", e.HLS())
	}
}

func TestAnHLSOnlyTokenLaterGainsAnMP4AndItsDeadlineOnlyShortens(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	hlsOnly, _, _ := tb.Hold(0, movie, Source{Expires: far(c), HLS: "h"})
	if hlsOnly.URL() != "" {
		t.Fatal("HLS-only entry has a URL")
	}
	// A later answer whose upstream expires in 11m gives a 60s lifetime, shorter than 1200s.
	e, left, _ := tb.Hold(1, movie, Source{URL: mp4, Audio: true, Expires: c.Wall().Add(11 * time.Minute)})
	if e.URL() != mp4 || !e.Audio() || left != 60 || e.Deadline() != c.Mono()+60*time.Second {
		t.Fatalf("gain: url=%q audio=%v left=%d deadline=%v", e.URL(), e.Audio(), left, e.Deadline())
	}
	if hlsOnly.URL() != "" || hlsOnly.Deadline() != c.Mono()+Lifetime {
		t.Fatal("an earlier snapshot was mutated")
	}
	// A longer expiry never lengthens it, and a held URL is never replaced.
	e, left, _ = tb.Hold(2, movie, Source{URL: "https://z.googlevideo.com/", Expires: far(c)})
	if e.URL() != mp4 || left != 60 {
		t.Fatalf("second: url=%q left=%d", e.URL(), left)
	}
}

func TestAnHLSOnlyAnswerKeepsADeadlineItDoesNotShorten(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	tb.Hold(0, movie, Source{URL: mp4, Expires: far(c)})
	e, left, _ := tb.Hold(1, movie, Source{Expires: c.Wall().Add(11 * time.Minute), HLS: "h"})
	if left != 1200 || e.Deadline() != c.Mono()+Lifetime {
		t.Fatalf("an answer with no URL moved the deadline: left=%d", left)
	}
}

func TestReusableIsAPureRead(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	if _, ok := tb.Reusable(movie); ok {
		t.Fatal("empty table has a reusable entry")
	}
	first := hold(t, tb, c, movie, mp4)
	got, ok := tb.Reusable(movie)
	if !ok || got.Token() != first.Token() {
		t.Fatal("Reusable missed the held entry")
	}
	if _, ok := tb.Reusable(show); ok {
		t.Fatal("Reusable matched another title")
	}
	before := tb.Ticket()
	tb.Reusable(movie)
	if tb.Ticket() != before+1 {
		t.Fatal("Reusable consumed a ticket")
	}
}
