package token

import (
	"encoding/base64"
	"errors"
	"io"
	"regexp"
	"strings"
	"testing"
	"time"
)

func newTable(t testing.TB, c *fakeClock) *Table {
	t.Helper()
	tb, err := New(Config{Wall: c.Wall, Mono: c.Mono, Rand: &counterReader{}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return tb
}

const (
	movie = "movie:603"
	show  = "show:1399"
	mp4   = "https://rr1---sn-x.googlevideo.com/videoplayback?secret=SECRETQUERY"
)

// far is an upstream expiry long enough that the lifetime is capped at 20 minutes.
func far(c *fakeClock) time.Time { return c.Wall().Add(2 * time.Hour) }

func hold(t testing.TB, tb *Table, c *fakeClock, title, url string) Entry {
	t.Helper()
	e, _, err := tb.Hold(tb.Ticket(), title, Source{URL: url, Audio: true, Expires: far(c)})
	if err != nil {
		t.Fatalf("Hold(%s): %v", title, err)
	}
	return e
}

func TestNewRequiresBothClocks(t *testing.T) {
	c := newClock()
	if _, err := New(Config{Mono: c.Mono}); err == nil {
		t.Fatal("New without Wall succeeded")
	}
	if _, err := New(Config{Wall: c.Wall}); err == nil {
		t.Fatal("New without Mono succeeded")
	}
}

func TestNilRandFallsBackToSystemEntropy(t *testing.T) {
	c := newClock()
	tb, err := New(Config{Wall: c.Wall, Mono: c.Mono})
	if err != nil {
		t.Fatal(err)
	}
	a, b := hold(t, tb, c, movie, mp4), hold(t, tb, c, show, mp4)
	if len(a.Token()) != 32 || a.Token() == b.Token() {
		t.Fatalf("tokens %q %q", a.Token(), b.Token())
	}
}

func TestTokensAre24RandomBytesInURLSafeBase64(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	e := hold(t, tb, c, movie, mp4)
	want := base64.RawURLEncoding.EncodeToString([]byte{
		0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 2, 0, 0, 0, 0, 0, 0, 0})
	if e.Token() != want {
		t.Fatalf("token = %q, want %q", e.Token(), want)
	}
	if !regexp.MustCompile(`^[A-Za-z0-9_-]{32}$`).MatchString(e.Token()) {
		t.Fatalf("token %q is not 32 URL-safe characters", e.Token())
	}
}

func TestTokenCarriesNothingFromTheUpstream(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	e := hold(t, tb, c, movie, mp4)
	for _, secret := range []string{"googlevideo", "SECRETQUERY", "movie", "603"} {
		if strings.Contains(e.Token(), secret) {
			t.Fatalf("token %q contains %q", e.Token(), secret)
		}
	}
}

func TestEntryHoldsTheIssuedMaterial(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	e, left, err := tb.Hold(tb.Ticket(), movie, Source{URL: mp4, Audio: true, Expires: far(c), HLS: "playlists"})
	if err != nil {
		t.Fatal(err)
	}
	if e.Title() != movie || e.URL() != mp4 || !e.Audio() || e.HLS() != "playlists" {
		t.Fatalf("entry fields wrong: %q %q %v %v", e.Title(), e.URL(), e.Audio(), e.HLS())
	}
	if e.Allowance() == nil || e.Allowance().Left() != 256<<20 {
		t.Fatal("entry has no full allowance")
	}
	if e.Deadline() != c.Mono()+20*time.Minute || left != 1200 {
		t.Fatalf("deadline %v left %d", e.Deadline(), left)
	}
}

func TestLifetimeIsCappedAndShortenedByTheUpstreamExpiry(t *testing.T) {
	cases := []struct {
		expires time.Duration
		left    int64
	}{
		{11 * time.Minute, 60},                      // the shortest accepted expiry
		{11*time.Minute + 999*time.Millisecond, 60}, // whole seconds, rounded down
		{11*time.Minute + 1*time.Second, 61},
		{30*time.Minute - time.Second, 1199},
		{30 * time.Minute, 1200}, // the cap
		{24 * time.Hour, 1200},
	}
	for _, tc := range cases {
		c := newClock()
		tb := newTable(t, c)
		_, left, err := tb.Hold(tb.Ticket(), movie, Source{URL: mp4, Expires: c.Wall().Add(tc.expires)})
		if err != nil || left != tc.left {
			t.Errorf("expires +%v: left %d err %v, want %d", tc.expires, left, err, tc.left)
		}
	}
}

func TestAnUpstreamExpiryUnderElevenMinutesIsUnavailable(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	_, _, err := tb.Hold(tb.Ticket(), movie, Source{URL: mp4, Expires: c.Wall().Add(11*time.Minute - time.Nanosecond)})
	var pe *Error
	if !errors.As(err, &pe) || pe.Status != 404 {
		t.Fatalf("err = %v, want status 404", err)
	}
	if _, ok := tb.Get("anything"); ok {
		t.Fatal("a refused hold left a token")
	}
}

func TestGetHonoursTheExactDeadline(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	e := hold(t, tb, c, movie, mp4)
	c.Advance(20*time.Minute - time.Nanosecond)
	if got, ok := tb.Get(e.Token()); !ok || got.Token() != e.Token() {
		t.Fatal("token gone one nanosecond early")
	}
	c.Advance(time.Nanosecond)
	if _, ok := tb.Get(e.Token()); ok {
		t.Fatal("token alive at its deadline")
	}
}

func TestGetRejectsEveryOtherToken(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	e := hold(t, tb, c, movie, mp4)
	for _, bad := range []string{"", "A", strings.Repeat("A", 32), strings.Repeat("é", 32), e.Token() + "A", e.Token()[:31]} {
		if _, ok := tb.Get(bad); ok {
			t.Errorf("Get(%q) succeeded", bad)
		}
	}
}

func TestGetComparesInConstantTime(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	e := hold(t, tb, c, movie, mp4)
	calls := 0
	orig := constantTimeEqual
	constantTimeEqual = func(x, y []byte) int { calls++; return orig(x, y) }
	defer func() { constantTimeEqual = orig }()
	tb.Get(e.Token())
	tb.Get(strings.Repeat("A", 32))
	tb.Get(strings.Repeat("é", 32))
	if calls != 3 {
		t.Fatalf("constant-time compare called %d times, want 3", calls)
	}
}

func TestGetOnAnEmptyTableIsFalse(t *testing.T) {
	c := newClock()
	if _, ok := newTable(t, c).Get(strings.Repeat("A", 32)); ok {
		t.Fatal("empty table answered")
	}
}

type failingReader struct{ n int }

func (r *failingReader) Read(p []byte) (int, error) {
	if r.n > 0 {
		r.n--
		return len(p), nil
	}
	return 3, io.ErrUnexpectedEOF // a short read with an error
}

func TestEntropyFailureFailsClosedAndLeavesTheTableUnchanged(t *testing.T) {
	c := newClock()
	tb, _ := New(Config{Wall: c.Wall, Mono: c.Mono, Rand: &failingReader{n: 1}})
	first := hold(t, tb, c, movie, mp4)
	_, _, err := tb.Hold(tb.Ticket(), show, Source{URL: mp4, Expires: far(c)})
	if !errors.Is(err, ErrEntropy) {
		t.Fatalf("err = %v, want ErrEntropy", err)
	}
	if _, ok := tb.Get(first.Token()); !ok {
		t.Fatal("a failed hold revoked the live token")
	}
}

func TestShortReadWithoutErrorIsCompleted(t *testing.T) {
	c := newClock()
	tb, _ := New(Config{Wall: c.Wall, Mono: c.Mono, Rand: io.MultiReader(strings.NewReader("abcdefgh"), strings.NewReader("ijklmnopqrstuvwx"))})
	e := hold(t, tb, c, movie, mp4)
	if want := base64.RawURLEncoding.EncodeToString([]byte("abcdefghijklmnopqrstuvwx")); e.Token() != want {
		t.Fatalf("token %q want %q", e.Token(), want)
	}
}
