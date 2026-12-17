package token

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func TestRevokeStopsNewUseOfExactlyThatToken(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	e := hold(t, tb, c, movie, mp4)
	if tb.Revoke(strings.Repeat("A", 32)) {
		t.Fatal("revoked a token that was never issued")
	}
	if _, ok := tb.Get(e.Token()); !ok {
		t.Fatal("a wrong revoke killed the live token")
	}
	if !tb.Revoke(e.Token()) {
		t.Fatal("Revoke of a live token reported false")
	}
	if _, ok := tb.Get(e.Token()); ok {
		t.Fatal("revoked token still answers")
	}
	if tb.Live(e) {
		t.Fatal("revoked entry still live")
	}
	if tb.Revoke(e.Token()) {
		t.Fatal("second Revoke reported true")
	}
}

func TestARevokedTitleGetsANewTokenNotItsOld(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	e := hold(t, tb, c, movie, mp4)
	tb.Revoke(e.Token())
	if _, ok := tb.Reusable(movie); ok {
		t.Fatal("a revoked token is reusable")
	}
	if again := hold(t, tb, c, movie, mp4); again.Token() == e.Token() {
		t.Fatal("a revoked token was reissued")
	}
}

func TestRevokingAnExpiredTokenReportsFalseButStillSignalsIt(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	e := hold(t, tb, c, movie, mp4)
	c.Advance(Lifetime)
	if tb.Revoke(e.Token()) {
		t.Fatal("an expired token reported as revoked-live")
	}
	if !closed(e.Revoked()) {
		t.Fatal("Revoked channel left open for a revoked token")
	}
}

func TestRevokeKeepsTheOvertakingMark(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	e, _, _ := tb.Hold(5, movie, Source{URL: mp4, Expires: far(c)})
	tb.Revoke(e.Token())
	if _, _, err := tb.Hold(4, show, Source{URL: mp4, Expires: far(c)}); status(err) != 503 {
		t.Fatalf("err = %v, want 503", err)
	}
	if _, _, err := tb.Hold(5, show, Source{URL: mp4, Expires: far(c)}); err != nil {
		t.Fatalf("err = %v", err)
	}
}

func TestRevokeAll(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	tb.RevokeAll() // empty: no-op
	e := hold(t, tb, c, movie, mp4)
	tb.RevokeAll()
	tb.RevokeAll()
	if _, ok := tb.Get(e.Token()); ok || !closed(e.Revoked()) {
		t.Fatal("RevokeAll left the token live")
	}
	if n := hold(t, tb, c, show, mp4); n.Token() == e.Token() {
		t.Fatal("table unusable after RevokeAll")
	}
}

func TestRevokedChannelClosesOnReplacementNotOnReuse(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	m := hold(t, tb, c, movie, mp4)
	hold(t, tb, c, movie, mp4)
	if closed(m.Revoked()) {
		t.Fatal("reuse closed the Revoked channel")
	}
	hold(t, tb, c, show, mp4)
	if !closed(m.Revoked()) {
		t.Fatal("replacement did not close the Revoked channel")
	}
}

func TestExpiryReplacementClosesTheOldChannelToo(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	m := hold(t, tb, c, movie, mp4)
	c.Advance(Lifetime)
	hold(t, tb, c, movie, mp4)
	if !closed(m.Revoked()) {
		t.Fatal("the expired token's channel stayed open")
	}
}

func TestRevokedChannelWakesWaitersAndLeavesNoGoroutine(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	e := hold(t, tb, c, movie, mp4)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); <-e.Revoked() }()
	}
	tb.Revoke(e.Token())
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("waiters were not released")
	}
}

func TestRevocationDoesNotCorruptAnAlreadyAuthorizedOperation(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	e := hold(t, tb, c, movie, mp4)
	granted := e.Allowance().Take(1000)
	tb.RevokeAll()
	if e.URL() != mp4 || e.Title() != movie {
		t.Fatal("a snapshot lost its material when revoked")
	}
	e.Allowance().Refund(400)
	if got := e.Allowance().Left(); got != 256<<20-granted+400 {
		t.Fatalf("allowance after revoke = %d", got)
	}
}

func TestTheTableDropsRevokedMaterial(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	tb.Hold(0, movie, Source{URL: mp4, Expires: far(c), HLS: "private"})
	tb.RevokeAll()
	if tb.cur.p().url != "" || tb.cur.p().hls != nil {
		t.Fatal("the table still holds a revoked token's private material")
	}
}

func TestClose(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	e := hold(t, tb, c, movie, mp4)
	tb.Close()
	tb.Close() // idempotent
	if _, ok := tb.Get(e.Token()); ok || !closed(e.Revoked()) {
		t.Fatal("Close left the token live")
	}
	if _, ok := tb.Reusable(movie); ok {
		t.Fatal("closed table offers a reusable entry")
	}
	if _, _, err := tb.Hold(tb.Ticket(), movie, Source{URL: mp4, Expires: far(c)}); !errors.Is(err, ErrClosed) {
		t.Fatalf("Hold after Close: %v, want ErrClosed", err)
	}
	if tb.Revoke(e.Token()) {
		t.Fatal("Revoke after Close reported true")
	}
	tb.RevokeAll()
}

func TestCloseOnAnEmptyTable(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	tb.Close()
	if _, _, err := tb.Hold(0, movie, Source{URL: mp4, Expires: far(c)}); !errors.Is(err, ErrClosed) {
		t.Fatalf("err = %v", err)
	}
}

func TestNoRefusalCheckWhenClosedBeforeExpiryIsChecked(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	tb.Close()
	// An unusable expiry is still a 404 (the request is wrong), not ErrClosed.
	if _, _, err := tb.Hold(0, movie, Source{URL: mp4, Expires: c.Wall()}); status(err) != 404 {
		t.Fatalf("err = %v, want 404", err)
	}
}
