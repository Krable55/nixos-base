package relay

import (
	"context"
	"errors"
	"strings"
	"testing"

	"holyarrs-tv-proxy-go/internal/media/stream"
	"holyarrs-tv-proxy-go/internal/media/transport"
)

func TestNewRefusesMissingDependencies(t *testing.T) {
	f := newFixture(t)
	full := f.config()
	cases := map[string]func(*Config){
		"tokens":   func(c *Config) { c.Tokens = nil },
		"mp4":      func(c *Config) { c.MP4 = nil },
		"segments": func(c *Config) { c.Segments = nil },
		"playlist": func(c *Config) { c.Playlist = nil },
		"now":      func(c *Config) { c.Now = nil },
	}
	for name, change := range cases {
		c := full
		change(&c)
		r, err := New(c)
		if r != nil || !errors.Is(err, ErrConfig) {
			t.Errorf("%s: got %v, %v", name, r, err)
		}
	}
	if r, err := New(full); r == nil || err != nil {
		t.Fatalf("full config: %v %v", r, err)
	}
}

func TestErrorTextIsFixed(t *testing.T) {
	cases := []struct {
		err    *Error
		status int
		reason string
	}{
		{ErrConfig, 500, "config"},
		{ErrNotFound, 404, "not found"},
		{ErrUnavailable, 503, "unavailable"},
		{ErrUpstream, 502, "upstream"},
		{ErrLeft, 0, "disconnected"},
	}
	for _, c := range cases {
		if c.err.Status() != c.status || c.err.Reason() != c.reason || c.err.Error() != "relay: "+c.reason {
			t.Errorf("%v: status %d reason %q", c.err, c.err.Status(), c.err.Reason())
		}
	}
	if !errors.Is(&Error{status: 404, reason: "not found"}, ErrNotFound) || errors.Is(ErrNotFound, ErrUpstream) {
		t.Fatal("Is matches on reason")
	}
}

// classify turns anything a dependency returns into a relay error that names no upstream detail.
func TestClassifySanitizes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	secret := errors.New("dial 203.0.113.9:443 https://rr1.googlevideo.com/v?sig=SECRET X-Api-Key: KEY")
	cases := []struct {
		err    error
		ctx    context.Context
		status int
	}{
		{secret, context.Background(), 502},
		{transport.ErrDial, context.Background(), 502},
		{transport.ErrCanceled, ctx, 0},
		{secret, ctx, 0},
		{stream.ErrRange, context.Background(), 416},
		{stream.ErrBusy, context.Background(), 429},
		{stream.ErrGone, context.Background(), 404},
		{stream.ErrCanceled, context.Background(), 0},
		{stream.ErrType, context.Background(), 502},
	}
	for i, c := range cases {
		e := classify(c.ctx, c.err)
		if e.Status() != c.status {
			t.Errorf("%d: status %d, want %d", i, e.Status(), c.status)
		}
		for _, bad := range []string{"203.0.113", "googlevideo", "SECRET", "KEY", "Api"} {
			if strings.Contains(e.Error(), bad) || strings.Contains(e.Reason(), bad) {
				t.Errorf("%d: leaks %q in %q", i, bad, e.Error())
			}
		}
	}
	if classify(context.Background(), stream.ErrType).Reason() != "type" {
		t.Fatal("stream reasons are kept: they are fixed words")
	}
	if e := classify(context.Background(), ErrPlaylist); e.Status() != 502 || e.Reason() != "playlist" {
		t.Fatal("relay errors pass through unchanged")
	}
	if classify(context.Background(), transport.ErrDial).Reason() != "dial" {
		t.Fatal("transport reasons are kept: they are fixed words")
	}
}
