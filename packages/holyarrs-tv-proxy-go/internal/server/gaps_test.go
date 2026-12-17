package server

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// Tests added for mutation survivors of run 1 (see mutation-log-run1.txt).

// Mutant 3: CORS needs an allowed Host; a refused Host never gets ACAO, even on a CORS path.
func TestNoCORSOnBadHost(t *testing.T) {
	r := newRig(t)
	got := r.send("GET /healthz HTTP/1.1\r\nHost: evil:1\r\nOrigin: null\r\n\r\n", "GET")
	if got.status != 403 || got.header.Get("Access-Control-Allow-Origin") != "" || got.header.Get("Vary") != "" {
		t.Fatalf("%d %v", got.status, got.header)
	}
}

// Mutant 31: a playlist failure is logged once, by the playlist reader, never as a segment.
func TestHLSPlaylistFailureLoggedOnce(t *testing.T) {
	r := newRig(t)
	tok := r.hlsToken()
	r.up.set(streamRoot+"seg/43", answer{status: 500})
	wantError(t, r.get("/tv/v1/hls/"+tok+"/a.m3u8"), 502, general)
	for _, l := range r.log.all() {
		if strings.Contains(l, "hls seg") {
			t.Fatalf("segment log for a playlist failure: %q", l)
		}
	}
}

// Mutants 37, 39: a master read during a v2 offer is logged as "hls master"; a master with
// two Content-Type headers is refused (SingleType) and the offer falls back to MP4 only.
func TestPreviewMasterRefused(t *testing.T) {
	for name, a := range map[string]answer{
		"status":    {status: 500},
		"two types": {status: 200, body: "#EXTM3U\n", ctypes: []string{playlistType, playlistType}},
	} {
		r := newRig(t)
		r.up.set("/api/v1/trailer/show/7", answer{status: 200, body: hlsTrailer(t)})
		r.up.set(masterPath, a)
		got := r.get("/tv/v2/preview/show:7")
		if got.status != 200 || strings.Contains(string(got.body), `"hls"`) || !strings.Contains(string(got.body), `"mp4"`) {
			t.Errorf("%s: %d %q", name, got.status, got.body)
		}
		if !r.log.has("WARNING upstream hls master: unavailable") {
			t.Errorf("%s: logs %q", name, r.log.all())
		}
	}
}

// Mutant 38: a trailer answer over BODY_CAP (64 KiB) is unavailable.
func TestPreviewBodyCap(t *testing.T) {
	r := newRig(t)
	body := mp4Trailer(t)
	big := body[:len(body)-1] + `,"pad":"` + strings.Repeat("x", PreviewBodyCap) + `"}`
	r.up.set(trailerPath, answer{status: 200, body: big})
	wantError(t, r.get("/tv/v1/preview/movie:603"), 503, previewErr)
	// Just under the cap is served.
	ok := body[:len(body)-1] + `,"pad":"` + strings.Repeat("x", PreviewBodyCap-len(body)-20) + `"}`
	r.up.set("/api/v1/trailer/movie/604", answer{status: 200, body: ok})
	if got := r.get("/tv/v1/preview/movie:604"); got.status != 200 {
		t.Fatalf("under the cap: %d %q", got.status, got.body)
	}
}

// Mutants 48, 51: Close ends a preview held upstream at once (the server context) and returns
// only after every handler has finished.
func TestCloseEndsPreviewAndWaits(t *testing.T) {
	r := newRig(t, func(c *Config) { c.Timeouts.Drain = 3 * time.Second })
	hold := make(chan struct{})
	defer close(hold)
	r.up.starts = make(chan string, 1)
	r.up.done = make(chan string, 1)
	r.up.set(trailerPath, answer{status: 200, body: mp4Trailer(t), hold: hold})
	c := r.dial()
	io.WriteString(c, r.request("GET", "/tv/v1/preview/movie:603"))
	<-r.up.starts
	r.srv.handlers.mu.Lock()
	running := r.srv.handlers.n
	r.srv.handlers.mu.Unlock()
	if running != 1 {
		t.Fatalf("handlers counted %d during a held preview, want 1", running)
	}
	start := time.Now()
	r.srv.Close()
	if d := time.Since(start); d > time.Second {
		t.Fatalf("Close waited %v", d)
	}
	r.srv.handlers.mu.Lock()
	n := r.srv.handlers.n
	r.srv.handlers.mu.Unlock()
	if n != 0 {
		t.Fatalf("Close returned with %d handlers running", n)
	}
	select {
	case <-r.up.done:
	case <-time.After(time.Second):
		t.Fatal("upstream preview call not cancelled")
	}
	waitServed(t, r)
}

// flakyListener fails its first Accept.
type flakyListener struct {
	net.Listener
	failed bool
}

func (f *flakyListener) Accept() (net.Conn, error) {
	if !f.failed {
		f.failed = true
		return nil, errors.New("temporary")
	}
	return f.Listener.Accept()
}

// Mutant 64: a failed Accept gives its slot back.
func TestConnectionCapAcceptError(t *testing.T) {
	inner, _ := net.Listen("tcp4", "127.0.0.1:0")
	l := newLimitListener(&flakyListener{Listener: inner}, 1)
	defer l.Close()
	if _, err := l.Accept(); err == nil {
		t.Fatal("first Accept should fail")
	}
	c, _ := net.Dial("tcp4", inner.Addr().String())
	defer c.Close()
	done := make(chan error, 1)
	go func() {
		conn, err := l.Accept()
		if conn != nil {
			conn.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("slot lost to a failed Accept")
	}
	_ = context.Background
}

// Mutant 68: any negative timeout is refused, however small.
func TestNegativeTimeoutRefused(t *testing.T) {
	r := &rig{t: t, up: newUp(t), mp4: &opener{}, segs: &opener{}, log: &logs{}}
	r.key.Store(testKey)
	for _, tm := range []Timeouts{{Drain: -1}, {ReadHeader: -1}, {Manifest: -1}, {MediaWrite: -1}} {
		cfg := testConfig(t, r)
		cfg.Timeouts = tm
		if _, err := New(cfg); !errors.Is(err, ErrConfig) {
			t.Errorf("%+v: %v", tm, err)
		}
	}
}

func TestWriterLogger(t *testing.T) {
	var sb strings.Builder
	l := WriterLogger(&sb)
	l(Info, "a b")
	l(Warning, "upstream x: timeout")
	l(Error, "internal error: panic")
	if sb.String() != "INFO a b\nWARNING upstream x: timeout\nERROR internal error: panic\n" {
		t.Fatalf("%q", sb.String())
	}
}
