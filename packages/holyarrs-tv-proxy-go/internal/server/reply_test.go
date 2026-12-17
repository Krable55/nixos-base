package server

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/contract"
)

// Slice 2: the reply writer's exact header sets, Date suppressed, HEAD, the answered guard and
// the write deadline, all checked on the wire of a real net/http server.

// replyServer serves h through a bare http.Server (no guards) and returns its address.
func replyServer(t *testing.T, h func(p *reply)) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	hs := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h(newReply(w, r, 300*time.Millisecond, time.Now))
	})}
	go hs.Serve(l)
	t.Cleanup(func() { hs.Close() })
	return l.Addr().String()
}

func rawOn(t *testing.T, addr, raw string) (net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(c, raw); err != nil {
		t.Fatal(err)
	}
	return c, bufio.NewReader(c)
}

func TestReplyHeaderSets(t *testing.T) {
	cases := []struct {
		name          string
		cors, noStore bool
		want          string
	}{
		{"plain", false, false, "Content-Type Content-Length X-Content-Type-Options"},
		{"no-store", false, true, "Content-Type Content-Length X-Content-Type-Options Cache-Control"},
		{"cors", true, false, "Content-Type Content-Length X-Content-Type-Options Access-Control-Allow-Origin Vary"},
		{"both", true, true, "Content-Type Content-Length X-Content-Type-Options Cache-Control Access-Control-Allow-Origin Vary"},
	}
	for _, c := range cases {
		addr := replyServer(t, func(p *reply) {
			p.cors, p.noStore = c.cors, c.noStore
			p.json(200, []byte(`{"a":1}`))
		})
		_, br := rawOn(t, addr, "GET /x HTTP/1.1\r\nHost: h\r\n\r\n")
		got := readResp(t, br, "GET")
		names := headerNames(got.head)
		if strings.Join(sortedCopy(names), " ") != strings.Join(sortedCopy(strings.Fields(c.want)), " ") {
			t.Errorf("%s: header names %q, want %q", c.name, names, c.want)
		}
		if !strings.HasPrefix(got.head, "HTTP/1.1 200 OK\r\n") || string(got.body) != `{"a":1}` {
			t.Errorf("%s: head %q body %q", c.name, got.head, got.body)
		}
		if got.header.Get("Content-Type") != "application/json; charset=utf-8" || got.header.Get("Content-Length") != "7" ||
			got.header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: header %v", c.name, got.header)
		}
		if c.noStore && got.header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: cache-control %q", c.name, got.header.Get("Cache-Control"))
		}
		if c.cors && (got.header.Get("Access-Control-Allow-Origin") != "null" || got.header.Get("Vary") != "Origin") {
			t.Errorf("%s: cors %v", c.name, got.header)
		}
	}
}

func sortedCopy(s []string) []string {
	out := append([]string(nil), s...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func TestReplyOtherTypeAndError(t *testing.T) {
	addr := replyServer(t, func(p *reply) {
		if p.r.URL.Path == "/img" {
			p.send(200, "image/png", []byte("PNG"))
			return
		}
		p.error(503, contract.Search)
	})
	_, br := rawOn(t, addr, "GET /img HTTP/1.1\r\nHost: h\r\n\r\nGET /e HTTP/1.1\r\nHost: h\r\n\r\n")
	img := readResp(t, br, "GET")
	if img.header.Get("Content-Type") != "image/png" || string(img.body) != "PNG" || img.header.Get("Content-Length") != "3" {
		t.Fatalf("image %q %q", img.head, img.body)
	}
	e := readResp(t, br, "GET")
	wantError(t, e, 503, general)
}

// HEAD: Content-Length of the body that would be sent, no body bytes; the connection stays
// in step (a pipelined GET after it is answered correctly).
func TestReplyHead(t *testing.T) {
	addr := replyServer(t, func(p *reply) { p.json(405, []byte(`{"long":"body"}`)) })
	_, br := rawOn(t, addr, "HEAD /x HTTP/1.1\r\nHost: h\r\n\r\nGET /x HTTP/1.1\r\nHost: h\r\n\r\n")
	h := readResp(t, br, "HEAD")
	if h.status != 405 || h.header.Get("Content-Length") != "15" || len(h.body) != 0 {
		t.Fatalf("HEAD %q %q", h.head, h.body)
	}
	g := readResp(t, br, "GET")
	if string(g.body) != `{"long":"body"}` {
		t.Fatalf("GET after HEAD %q", g.body)
	}
}

func TestReplyAnsweredOnce(t *testing.T) {
	addr := replyServer(t, func(p *reply) {
		p.json(200, []byte(`first`))
		p.json(500, []byte(`second!`))
		p.error(404, contract.General)
		if !p.answered {
			panic("not answered")
		}
	})
	_, br := rawOn(t, addr, "GET /x HTTP/1.1\r\nHost: h\r\n\r\n")
	got := readResp(t, br, "GET")
	if got.status != 200 || string(got.body) != "first" {
		t.Fatalf("got %d %q", got.status, got.body)
	}
}

// A TV that stops reading cannot hold a handler past the reply write deadline.
func TestReplyWriteDeadline(t *testing.T) {
	done := make(chan time.Duration, 1)
	addr := replyServer(t, func(p *reply) {
		start := time.Now()
		p.send(200, "image/png", make([]byte, 32<<20))
		done <- time.Since(start)
	})
	c, err := net.Dial("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetReadBuffer(4096)
	}
	io.WriteString(c, "GET /x HTTP/1.1\r\nHost: h\r\n\r\n")
	select {
	case d := <-done:
		if d > 3*time.Second {
			t.Fatalf("handler took %v", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("handler blocked on a TV that does not read")
	}
}
