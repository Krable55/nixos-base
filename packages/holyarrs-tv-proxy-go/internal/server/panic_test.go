package server

import (
	"context"
	"io"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/media/stream"
	"holyarrs-tv-proxy-go/internal/media/transport"
)

// Slice 9: panics, log sanitisation and the parser-boundary fuzz (G11–G13).

// G12: a panic before the head is 500 JSON with the current flags, logged as a fixed line.
func TestPanicBeforeHead(t *testing.T) {
	var boom atomic.Bool
	r := newRig(t, func(c *Config) {
		key := c.Key
		c.Key = func() string {
			if boom.Load() {
				panic("key reader " + secret)
			}
			return key()
		}
	})
	boom.Store(true)
	got := r.get("/healthz", "Origin: null")
	wantError(t, got, 500, general)
	if got.header.Get("Access-Control-Allow-Origin") != "null" || got.header.Get("Vary") != "Origin" {
		t.Fatalf("flags lost: %v", got.header)
	}
	if !r.log.has("ERROR internal error: panic") {
		t.Fatalf("logs %q", r.log.all())
	}
	// The connection survives a recovered panic.
	boom.Store(false)
	if again := r.get("/healthz"); again.status != 200 {
		t.Fatalf("after a panic: %d", again.status)
	}
	// A panicking segment opener: before any head, so 500 with no-store.
	tok := r.hlsToken()
	r.get("/tv/v1/hls/" + tok + "/v.m3u8")
	r.segs.mu.Lock()
	r.segs.respond = func(context.Context, string, string) (*transport.Response, error) { panic("opener " + secret) }
	r.segs.mu.Unlock()
	got = r.get("/tv/v1/hls/" + tok + "/v/1")
	if got.status != 500 || got.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("opener panic: %d %v", got.status, got.header)
	}
}

// panicBody panics on the read after its data.
type panicBody struct{ *body }

func (p panicBody) Read(b []byte) (int, error) {
	n, err := p.body.Read(b)
	if err == io.EOF {
		panic("body " + secret)
	}
	return n, err
}

// G12: a panic after the head aborts: fewer bytes than Content-Length, then EOF, and
// Media.Close still ran.
func TestPanicAfterHead(t *testing.T) {
	r := newRig(t)
	tok := r.mp4Token()
	var b *body
	r.serveMP4(func(string) (*transport.Response, error) {
		b = newBody([]byte(payload(stream.Chunk)))
		resp := mediaResponse(200, map[string]string{"Content-Type": "video/mp4", "Content-Length": "500000"}, b)
		resp.Body = panicBody{b}
		return resp, nil
	})
	all := string(r.rawAll(r.request("GET", "/tv/v1/media/"+tok)))
	head, rest, _ := strings.Cut(all, "\r\n\r\n")
	if !strings.HasPrefix(head, "HTTP/1.1 200 ") || len(rest) >= 500000 || strings.Contains(all, "500 Internal") {
		t.Fatalf("head %q, %d bytes", head, len(rest))
	}
	waitClosed(t, b)
	waitLog(t, r, "ERROR internal error: panic")
}

// G11: the sanitiser is the server's ErrorLog: nothing net/http prints reaches the log as is.
func TestErrorLogWired(t *testing.T) {
	r := newRig(t)
	r.srv.hs.ErrorLog.Printf("http: Accept error: %s; retrying in 5ms", secret)
	r.srv.hs.ErrorLog.Printf("http: response.WriteHeader on hijacked connection from %s", secret)
	if !r.log.has("WARNING accept error") || !r.log.has("WARNING connection error") {
		t.Fatalf("logs %q", r.log.all())
	}
}

var statusLine = regexp.MustCompile(`HTTP/1\.[01] ([0-9]{3}) `)

// fuzzSend writes raw on a new in-memory connection, half-closes it and reads every byte
// the server sends until it closes.
func fuzzSend(t *testing.T, l *pipeListener, raw []byte) string {
	c, err := l.dial()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, _ = c.Write(raw)
	_ = c.CloseWrite()
	b, err := io.ReadAll(c)
	if err != nil {
		t.Fatalf("reading the answer: %v", err)
	}
	return string(b)
}

// G13: random request bytes carrying a secret marker get only contract JSON answers or the
// fixed net/http refusals; the marker is never echoed; refusals never reach the upstream.
func FuzzRequestBytes(f *testing.F) {
	l := newPipeListener()
	r := newRigOn(f, l, func(c *Config) {
		c.Timeouts.ReadHeader = 300 * time.Millisecond
		c.Timeouts.Idle = 300 * time.Millisecond
	})
	h := "Host: " + r.host + "\r\n"
	for _, s := range []string{
		"GET /healthz HTTP/1.1\r\n" + h + "X-S: " + secret + "\r\n\r\n",
		"GET /tv/v2/search?type=all&q=" + secret + " HTTP/1.1\r\n" + h + "\r\n",
		"GET /tv/v1/media/" + secret + secret + secret + "ab HTTP/1.1\r\n" + h + "\r\n",
		"GET /" + secret + " HTTP/1.1\r\nHost: " + secret + "\r\n\r\n",
		"POST /healthz HTTP/1.1\r\n" + h + "Content-Length: 12\r\n\r\n" + secret,
		"GET /healthz HTTP/1.1\r\n" + h + "Transfer-Encoding: chunked\r\n\r\nc\r\n" + secret + "\r\n0\r\n\r\n",
		"GET /healthz HTTP/1.1\r\n" + h + "Origin: " + secret + "\r\n\r\n",
		"GET http://" + secret + "/healthz HTTP/1.1\r\n" + h + "\r\n",
		"GET /tv/v1/preview/movie:1?" + secret + " HTTP/1.1\r\n" + h + "\r\n",
		"G\x00T /" + secret + " HTTP/1.1\r\n\r\n",
		"GET /healthz HTTP/1.1\r\n" + h + "\r\nGET /" + secret + " HTTP/1.1\r\n" + h + "\r\n",
		"PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n" + secret,
	} {
		f.Add([]byte(s))
	}
	allowed := map[string]bool{"200": true, "400": true, "403": true, "404": true, "405": true, "416": true,
		"429": true, "500": true, "502": true, "503": true, "431": true, "501": true, "505": true, "417": true}
	refusal := map[string]bool{"400": true, "403": true, "405": true, "431": true, "501": true, "505": true, "417": true}
	f.Fuzz(func(t *testing.T, raw []byte) {
		before := r.up.total()
		out := fuzzSend(t, l, raw)
		if strings.Contains(out, secret) {
			t.Fatalf("marker echoed: %q", out)
		}
		all := statusLine.FindAllStringSubmatch(out, -1)
		onlyRefusals := len(all) > 0
		for _, m := range all {
			if !allowed[m[1]] {
				t.Fatalf("status %s: %q", m[1], out)
			}
			if !refusal[m[1]] {
				onlyRefusals = false
			}
		}
		if len(out) > 0 && len(all) == 0 {
			t.Fatalf("answer without a status line: %q", out)
		}
		if onlyRefusals && r.up.total() != before {
			t.Fatalf("a refused request reached the upstream: %q", raw)
		}
		checkLogs(t, r.log.all())
	})
}
