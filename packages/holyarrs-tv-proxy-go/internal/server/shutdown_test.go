package server

import (
	"bufio"
	"context"
	"errors"
	"io"
	"math/rand"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/catalog"
	"holyarrs-tv-proxy-go/internal/media/stream"
	"holyarrs-tv-proxy-go/internal/media/transport"
)

// Slice 11: Shutdown and Close — ownership, idempotence, no leaks (G14).

func waitServed(t *testing.T, r *rig) {
	t.Helper()
	select {
	case err := <-r.served:
		if !errors.Is(err, http.ErrServerClosed) {
			t.Fatalf("Serve returned %v", err)
		}
		r.served <- err // for the rig's cleanup
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return")
	}
}

// G14: with an active stream and an idle keep-alive, Shutdown returns within Drain + 1 s;
// Serve returns ErrServerClosed; the token table is closed; goroutines return to baseline.
func TestShutdownWithStream(t *testing.T) {
	runtime.GC()
	base := runtime.NumGoroutine()
	r := newRig(t) // Drain: 1 s
	tok := r.mp4Token()
	var b *body
	r.serveMP4(func(string) (*transport.Response, error) {
		b = newBody([]byte(payload(stream.Chunk)))
		b.block = make(chan struct{})
		return mediaResponse(200, map[string]string{"Content-Type": "video/mp4", "Content-Length": "9000000"}, b), nil
	})
	streamConn := r.dial()
	io.WriteString(streamConn, r.request("GET", "/tv/v1/media/"+tok))
	sbr := bufio.NewReader(streamConn)
	readHead(t, sbr)
	idle := r.dial()
	ibr := bufio.NewReader(idle)
	io.WriteString(idle, r.request("GET", "/healthz"))
	readResp(t, ibr, "GET")
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := r.srv.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("Shutdown took %v", d)
	}
	waitServed(t, r)
	if _, err := io.Copy(io.Discard, sbr); err != nil && !isClosedErr(err) {
		t.Fatalf("stream end: %v", err)
	}
	if _, err := ibr.ReadByte(); err == nil {
		t.Fatal("idle keep-alive still open")
	}
	waitClosed(t, b)
	if _, ok := r.srv.tokens.Get(tok); ok {
		t.Fatal("token table not closed")
	}
	if !r.log.has("INFO shutting down") {
		t.Fatalf("logs %q", r.log.all())
	}
	streamConn.Close()
	idle.Close()
	settle(t, base)
	// Idempotent: a second Shutdown and a Close return at once with the same result.
	start = time.Now()
	if err := r.srv.Shutdown(ctx); err != nil || r.srv.Close() != nil || time.Since(start) > 100*time.Millisecond {
		t.Fatalf("second Shutdown: %v after %v", err, time.Since(start))
	}
	if n := strings.Count(strings.Join(r.log.all(), "\n"), "shutting down"); n != 1 {
		t.Fatalf("shutting down logged %d times", n)
	}
}

func isClosedErr(err error) bool {
	return errors.Is(err, net.ErrClosed) || strings.Contains(err.Error(), "reset") || errors.Is(err, io.ErrUnexpectedEOF)
}

// A caller deadline shorter than Drain still ends Shutdown promptly, with the caller's error.
func TestShutdownCallerDeadline(t *testing.T) {
	r := newRig(t, func(c *Config) { c.Timeouts.Drain = 5 * time.Second })
	tok := r.mp4Token()
	r.serveMP4(func(string) (*transport.Response, error) {
		b := newBody([]byte(payload(stream.Chunk)))
		b.block = make(chan struct{})
		return mediaResponse(200, map[string]string{"Content-Type": "video/mp4", "Content-Length": "9000000"}, b), nil
	})
	c := r.dial()
	io.WriteString(c, r.request("GET", "/tv/v1/media/"+tok))
	readHead(t, bufio.NewReader(c))
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := r.srv.Shutdown(ctx)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 1500*time.Millisecond {
		t.Fatalf("Shutdown = %v after %v", err, time.Since(start))
	}
	waitServed(t, r)
}

// Close ends everything at once; Serve after Shutdown or Close refuses; a second Serve on a
// serving Server is refused and closes its listener.
func TestCloseAndServeOwnership(t *testing.T) {
	r := newRig(t)
	l2, _ := net.Listen("tcp4", "127.0.0.1:0")
	if err := r.srv.Serve(l2); !errors.Is(err, ErrServing) {
		t.Fatalf("second Serve: %v", err)
	}
	if _, err := net.DialTimeout("tcp4", l2.Addr().String(), time.Second); err == nil {
		t.Fatal("refused listener still open")
	}
	tok := r.mp4Token()
	var b *body
	r.serveMP4(func(string) (*transport.Response, error) {
		b = newBody(nil)
		b.block = make(chan struct{})
		return mediaResponse(200, map[string]string{"Content-Type": "video/mp4", "Content-Length": "100"}, b), nil
	})
	c := r.dial()
	io.WriteString(c, r.request("GET", "/tv/v1/media/"+tok))
	readHead(t, bufio.NewReader(c))
	start := time.Now()
	if err := r.srv.Close(); err != nil || time.Since(start) > time.Second {
		t.Fatalf("Close: %v after %v", err, time.Since(start))
	}
	waitServed(t, r)
	waitClosed(t, b)
	l3, _ := net.Listen("tcp4", "127.0.0.1:0")
	if err := r.srv.Serve(l3); !errors.Is(err, http.ErrServerClosed) {
		t.Fatalf("Serve after Close: %v", err)
	}
	if err := r.srv.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown after Close: %v", err)
	}
}

// Shutdown before Serve tears down without serving; the listener is closed by Serve.
func TestShutdownBeforeServe(t *testing.T) {
	r := &rig{t: t, up: newUp(t), mp4: &opener{}, segs: &opener{}, log: &logs{}}
	r.key.Store(testKey)
	s, err := New(testConfig(t, r))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	l, _ := net.Listen("tcp4", "127.0.0.1:0")
	if err := s.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		t.Fatalf("Serve after Shutdown: %v", err)
	}
	if _, err := net.DialTimeout("tcp4", l.Addr().String(), time.Second); err == nil {
		t.Fatal("listener left open")
	}
}

// A preview resolve in flight ends at Shutdown (the detached context is the server's).
func TestShutdownEndsPreview(t *testing.T) {
	r := newRig(t)
	hold := make(chan struct{})
	defer close(hold)
	r.up.starts = make(chan string, 1)
	r.up.set(trailerPath, answer{status: 200, body: mp4Trailer(t), hold: hold})
	c := r.dial()
	io.WriteString(c, r.request("GET", "/tv/v1/preview/movie:603"))
	<-r.up.starts
	start := time.Now()
	r.srv.Shutdown(context.Background())
	if d := time.Since(start); d > 2500*time.Millisecond {
		t.Fatalf("Shutdown waited %v on a held preview", d)
	}
	waitServed(t, r)
}

// Churn: concurrent views, previews, media (full, aborted, abandoned) and refusals, then
// Shutdown: goroutines back to baseline, every media body and upstream body closed.
func TestChurnThenShutdown(t *testing.T) {
	runtime.GC()
	base := runtime.NumGoroutine()
	r := newRig(t)
	r.up.set("/api/v1/discover?row=trending", answer{status: 200, body: v1Body(1)})
	r.up.set("/api/v1/discover?row=popular", answer{status: 503})
	r.up.set("/api/v1/artwork/a.png", answer{status: 200, body: "png", ctype: "image/png"})
	tok := r.mp4Token()
	var mu sync.Mutex
	var bodies []*body
	r.serveMP4(func(string) (*transport.Response, error) {
		b := newBody([]byte(payload(5000)))
		if rand.Intn(3) == 0 {
			b.failErr = transport.ErrRead
		}
		mu.Lock()
		bodies = append(bodies, b)
		mu.Unlock()
		return mediaResponse(200, map[string]string{"Content-Type": "video/mp4", "Content-Length": "5000"}, b), nil
	})
	targets := []string{"/tv/v1/home", "/healthz", "/img/c/a.png", "/tv/v1/media/" + tok, "/nope", "/tv/v1/preview/movie:603",
		"/tv/v2/search?type=all&q=ab", "/tv/v1/media/x?"}
	var wg sync.WaitGroup
	for w := 0; w < 16; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				c, err := net.DialTimeout("tcp4", r.addr, 2*time.Second)
				if err != nil {
					continue
				}
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				io.WriteString(c, r.request("GET", targets[(w+i)%len(targets)], "Connection: close"))
				if (w+i)%5 == 0 {
					c.Close() // abandoned at once
					continue
				}
				io.Copy(io.Discard, io.LimitReader(c, 1+int64(rand.Intn(8000))))
				c.Close()
			}
		}(w)
	}
	wg.Wait()
	if err := r.srv.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitServed(t, r)
	settle(t, base)
	mu.Lock()
	defer mu.Unlock()
	for i, b := range bodies {
		if !b.isClosed() {
			t.Fatalf("media body %d of %d not closed", i, len(bodies))
		}
	}
	if n := r.up.open.Load(); n != 0 {
		t.Fatalf("upstream bodies open: %d", n)
	}
}

// Carried low 3: a write accepted before shutdown still answers, and its upstream call is not cut,
// under the default drain: the drain covers the write's whole 8 s deadline, so the connection is
// never force-closed while an accepted write can still apply upstream. The upstream call here
// takes 5.5 s, past the old 5 s drain and inside the write deadline.
func TestShutdownLetsAcceptedWriteFinish(t *testing.T) {
	if testing.Short() {
		t.Skip("waits past the old 5 s drain")
	}
	w := newWriteRig(t, func(c *Config) { c.Timeouts.Drain = 0 }) // the default
	w.up.starts = make(chan string, 16)
	hold := make(chan struct{})
	w.up.set("POST /api/v1/hidden", answer{status: 200, body: `{}`, hold: hold})
	w.clk.advance(11 * time.Second)
	body := `{"title":"movie:438631","pairing_token":"` + w.tok + `"}`
	raw := w.request("POST", "/tv/v2/title/hide", "Content-Length: "+strconv.Itoa(len(body)),
		"Content-Type: "+textPlain, "Origin: null") + body
	c := w.dial()
	if _, err := io.WriteString(c, raw); err != nil {
		t.Fatal(err)
	}
	got := make(chan []byte, 1)
	go func() { b, _ := io.ReadAll(c); got <- b }()
	select {
	case uri := <-w.up.starts:
		if uri != "/api/v1/hidden" {
			t.Fatalf("first upstream call %q", uri)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the write never reached upstream")
	}
	down := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		down <- w.srv.Shutdown(ctx)
	}()
	time.Sleep(5500 * time.Millisecond)
	close(hold)
	var b []byte
	select {
	case b = <-got:
	case <-time.After(10 * time.Second):
		t.Fatal("no answer")
	}
	if !strings.HasPrefix(string(b), "HTTP/1.1 200 ") || !strings.Contains(string(b), `"hidden":true`) {
		t.Fatalf("accepted write was cut by shutdown: %q", b)
	}
	if err := <-down; err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}

// The default drain is the write deadline plus a small bounded margin: long enough that no
// accepted write outlives it, short enough that a stop stays prompt.
func TestDefaultDrainCoversWriteDeadline(t *testing.T) {
	d := Timeouts{}.withDefaults().Drain
	if d < catalog.WriteDeadline+500*time.Millisecond || d > catalog.WriteDeadline+2*time.Second {
		t.Fatalf("default Drain %v; want the write deadline %v plus 0.5 to 2 s", d, catalog.WriteDeadline)
	}
}
