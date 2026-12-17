package upstream

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

const cupKey = "hak_" + "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" // 4 + 43
const cupKey2 = "hak_" + "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"

// cupReply is one canned upstream answer.
type cupReply struct {
	status int
	header http.Header
	body   []byte
	// length is the Content-Length the response claims; -1 means unknown.
	length int64
	// err makes the transport itself fail.
	err error
	// block makes the transport wait for the request context instead of answering.
	block bool
	// bodyOverride replaces the body reader entirely.
	bodyOverride func() io.ReadCloser
	// panicValue makes the transport panic.
	panicValue any
}

// cupTransport is a deterministic fake RoundTripper recording what it saw.
type cupTransport struct {
	mu     sync.Mutex
	reply  func(*http.Request) cupReply
	seen   []*http.Request
	bodies []*cupBody
}

func cupFixed(r cupReply) func(*http.Request) cupReply {
	return func(*http.Request) cupReply { return r }
}

func (t *cupTransport) Requests() []*http.Request {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]*http.Request(nil), t.seen...)
}

func (t *cupTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.mu.Lock()
	t.seen = append(t.seen, req)
	reply := t.reply(req)
	t.mu.Unlock()
	if reply.panicValue != nil {
		panic(reply.panicValue)
	}
	if reply.block {
		<-req.Context().Done()
		return nil, req.Context().Err()
	}
	if reply.err != nil {
		return nil, reply.err
	}
	status := reply.status
	if status == 0 {
		status = 200
	}
	length := reply.length
	if length == 0 && reply.body != nil {
		length = int64(len(reply.body))
	}
	body := &cupBody{Reader: bytes.NewReader(reply.body)}
	var rc io.ReadCloser = body
	if reply.bodyOverride != nil {
		rc = reply.bodyOverride()
	}
	t.mu.Lock()
	t.bodies = append(t.bodies, body)
	t.mu.Unlock()
	header := reply.header
	if header == nil {
		header = http.Header{}
	}
	return &http.Response{StatusCode: status, Status: fmt.Sprint(status), Header: header, Body: rc,
		ContentLength: length, Request: req, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1}, nil
}

// cupBody records reads and closes.
type cupBody struct {
	*bytes.Reader
	mu     sync.Mutex
	reads  int
	closed bool
}

func (b *cupBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	b.reads++
	b.mu.Unlock()
	return b.Reader.Read(p)
}
func (b *cupBody) Close() error { b.mu.Lock(); b.closed = true; b.mu.Unlock(); return nil }

func (t *cupTransport) allClosed() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, b := range t.bodies {
		b.mu.Lock()
		c := b.closed
		b.mu.Unlock()
		if !c {
			return false
		}
	}
	return true
}

func cupClient(t testing.TB, base string, tr http.RoundTripper, key func() string) *Client {
	t.Helper()
	if key == nil {
		key = func() string { return cupKey }
	}
	c, err := New(Config{BaseURL: base, Key: key, Transport: tr})
	if err != nil {
		t.Fatalf("New(%q): %v", base, err)
	}
	return c
}

func cupJSONReply(body string) cupReply {
	return cupReply{body: []byte(body), header: http.Header{"Content-Type": {"application/json"}}}
}

// cupGoroutines counts goroutines whose stack mentions this module or net/http
// client machinery; it needs no dependency.
func cupGoroutines() int {
	buf := make([]byte, 1<<20)
	buf = buf[:runtime.Stack(buf, true)]
	n := 0
	for _, g := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(g, "holyarrs-tv-proxy-go/internal/upstream") && !strings.Contains(g, "cupGoroutines") &&
			!strings.Contains(g, "testing.tRunner") {
			n++
		}
	}
	return n
}

// cupNoLeak fails the test if goroutines of this package outlive it.
func cupNoLeak(t *testing.T) {
	t.Helper()
	before := cupGoroutines()
	t.Cleanup(func() {
		deadline := time.Now().Add(2 * time.Second)
		for {
			if cupGoroutines() <= before {
				return
			}
			if time.Now().After(deadline) {
				buf := make([]byte, 1<<16)
				buf = buf[:runtime.Stack(buf, true)]
				t.Fatalf("goroutine leak: %d > %d\n%s", cupGoroutines(), before, buf)
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
}

func cupCtx() context.Context { return context.Background() }
