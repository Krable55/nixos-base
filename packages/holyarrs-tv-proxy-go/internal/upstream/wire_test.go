package upstream

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// cupWire serves canned answers and records the raw request each connection got.
type cupWire struct {
	srv  *httptest.Server
	mu   sync.Mutex
	reqs []*http.Request
	hits atomic.Int32
}

func newCupWire(t *testing.T, h func(w http.ResponseWriter, r *http.Request)) *cupWire {
	t.Helper()
	w := &cupWire{}
	w.srv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.hits.Add(1)
		w.mu.Lock()
		w.reqs = append(w.reqs, r)
		w.mu.Unlock()
		h(rw, r)
	}))
	t.Cleanup(w.srv.Close)
	return w
}

// The production transport: no environment proxy, no compression, no redirect,
// exact headers on the wire, request line as given.
func TestWireDefaultTransport(t *testing.T) {
	cupNoLeak(t)
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("http_proxy", "http://127.0.0.1:1")
	t.Setenv("NO_PROXY", "")
	var got http.Header
	var uri, method string
	var length int64
	w := newCupWire(t, func(rw http.ResponseWriter, r *http.Request) {
		got, uri, method, length = r.Header.Clone(), r.RequestURI, r.Method, r.ContentLength
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write([]byte(`{"items":[]}`))
	})
	c := cupClient(t, w.srv.URL+"/pre/", nil, nil)
	defer c.Close()
	body, err := c.JSON(context.Background(), "/api/v1/x?term=%E2%82%AC")
	if err != nil || string(body) != `{"items":[]}` {
		t.Fatalf("%q %v", body, err)
	}
	if method != "GET" || uri != "/pre/api/v1/x?term=%E2%82%AC" || length != 0 {
		t.Fatalf("%s %s %d", method, uri, length)
	}
	if got.Get("X-Api-Key") != cupKey || got.Get("Accept") != "application/json" || got.Get("User-Agent") != UserAgent {
		t.Fatalf("headers %v", got)
	}
	if got.Get("Accept-Encoding") != "" {
		t.Fatalf("Accept-Encoding sent: %q", got.Get("Accept-Encoding"))
	}
	for k := range got {
		switch k {
		case "X-Api-Key", "Accept", "User-Agent", "Connection": // Connection: close is the transport's own
		default:
			t.Fatalf("unexpected header %s", k)
		}
	}
}

func TestWireRedirectIsNotFollowed(t *testing.T) {
	cupNoLeak(t)
	var other atomic.Int32
	evil := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { other.Add(1) }))
	defer evil.Close()
	w := newCupWire(t, func(rw http.ResponseWriter, r *http.Request) {
		http.Redirect(rw, r, evil.URL+"/steal", http.StatusFound)
	})
	c := cupClient(t, w.srv.URL, nil, nil)
	defer c.Close()
	_, err := c.JSON(context.Background(), "/p")
	if e := cupKindOf(t, err); e.Kind != KindUnavailable || e.Status != 302 {
		t.Fatalf("%+v", e)
	}
	if other.Load() != 0 || w.hits.Load() != 1 {
		t.Fatalf("redirect chased: other=%d hits=%d", other.Load(), w.hits.Load())
	}
}

func TestWireConnectionRefused(t *testing.T) {
	cupNoLeak(t)
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	c := cupClient(t, "http://"+addr, nil, nil)
	defer c.Close()
	_, err := c.JSON(context.Background(), "/p")
	if e := cupKindOf(t, err); e.Kind != KindUnavailable {
		t.Fatalf("%+v", e)
	}
	if strings.Contains(err.Error(), addr) {
		t.Fatal("address leaked")
	}
}

func TestWireSlowServerTimesOut(t *testing.T) {
	cupNoLeak(t)
	release := make(chan struct{})
	w := newCupWire(t, func(rw http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	c, err := New(Config{BaseURL: w.srv.URL, Key: func() string { return cupKey }, Timeout: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	started := time.Now()
	_, err = c.JSON(context.Background(), "/p")
	if cupKindOf(t, err).Kind != KindTimeout || time.Since(started) > 1500*time.Millisecond {
		t.Fatalf("%v after %v", err, time.Since(started))
	}
}

// A server that sends headers and part of the body, then stalls: the deadline covers the body.
func TestWireStalledBodyTimesOut(t *testing.T) {
	cupNoLeak(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	done := make(chan struct{})
	defer close(done)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = bufio.NewReader(conn).ReadString('\n')
		_, _ = conn.Write([]byte("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"a\":"))
		<-done
	}()
	c, _ := New(Config{BaseURL: "http://" + l.Addr().String(), Key: func() string { return cupKey }, Timeout: 100 * time.Millisecond})
	defer c.Close()
	started := time.Now()
	_, err = c.JSON(context.Background(), "/p")
	if cupKindOf(t, err).Kind != KindTimeout || time.Since(started) > 1500*time.Millisecond {
		t.Fatalf("%v after %v", err, time.Since(started))
	}
}

// Content-Length promises more than arrives, then the connection closes: cut short, not a short success.
func TestWireTruncatedBodyIsUnavailable(t *testing.T) {
	cupNoLeak(t)
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer l.Close()
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		_, _ = bufio.NewReader(conn).ReadString('\n')
		_, _ = conn.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\n{}"))
		conn.Close()
	}()
	c := cupClient(t, "http://"+l.Addr().String(), nil, nil)
	defer c.Close()
	_, err := c.JSON(context.Background(), "/p")
	if e := cupKindOf(t, err); e.Kind != KindUnavailable {
		t.Fatalf("%+v", e)
	}
}

func TestWireChunkedBodyOverCapIsUnavailable(t *testing.T) {
	cupNoLeak(t)
	w := newCupWire(t, func(rw http.ResponseWriter, r *http.Request) {
		fl := rw.(http.Flusher)
		chunk := make([]byte, 64*1024)
		for i := 0; i < 40; i++ { // 2.5 MiB, no Content-Length
			if _, err := rw.Write(chunk); err != nil {
				return
			}
			fl.Flush()
		}
	})
	c := cupClient(t, w.srv.URL, nil, nil)
	defer c.Close()
	_, err := c.JSON(context.Background(), "/p")
	if cupKindOf(t, err).Kind != KindUnavailable {
		t.Fatalf("%v", err)
	}
}

func TestWireRaceManyCallsRotatingKeys(t *testing.T) {
	cupNoLeak(t)
	var bad atomic.Int32
	w := newCupWire(t, func(rw http.ResponseWriter, r *http.Request) {
		if k := r.Header.Get("X-Api-Key"); k != cupKey && k != cupKey2 {
			bad.Add(1)
		}
		_, _ = rw.Write([]byte("{}"))
	})
	var flip atomic.Bool
	c := cupClient(t, w.srv.URL, nil, func() string {
		if flip.Swap(!flip.Load()) {
			return cupKey2
		}
		return cupKey
	})
	defer c.Close()
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				if _, err := c.JSON(context.Background(), "/p"); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	if bad.Load() != 0 {
		t.Fatalf("%d requests with a mangled key", bad.Load())
	}
}
