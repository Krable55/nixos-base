package server

import (
	"bufio"
	"io"
	"net"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/media/stream"
	"holyarrs-tv-proxy-go/internal/media/transport"
)

// Slice 8: cancellation, leaks, the connection cap and view flights that outlive the TV
// (G7, G8, G15).

// G7: the TV closing mid-copy ends the copy: Media.Close ran (upstream body closed), the
// slots are free again and goroutines return to the baseline, all within a second.
func TestMediaDisconnect(t *testing.T) {
	r := newRig(t)
	tok := r.mp4Token()
	var mu sync.Mutex
	var bodies []*body
	r.serveMP4(func(string) (*transport.Response, error) {
		b := newBody([]byte(payload(stream.Chunk)))
		b.block = make(chan struct{})
		mu.Lock()
		bodies = append(bodies, b)
		mu.Unlock()
		return mediaResponse(200, map[string]string{"Content-Type": "video/mp4", "Content-Length": "10000000"}, b), nil
	})
	runtime.GC()
	base := runtime.NumGoroutine()
	c := r.dial()
	io.WriteString(c, r.request("GET", "/tv/v1/media/"+tok))
	br := bufio.NewReader(c)
	readHead(t, br)
	if _, err := io.ReadFull(br, make([]byte, 1000)); err != nil {
		t.Fatal(err)
	}
	c.Close()
	start := time.Now()
	mu.Lock()
	b := bodies[0]
	mu.Unlock()
	waitClosed(t, b)
	settle(t, base)
	if d := time.Since(start); d > time.Second {
		t.Fatalf("cleanup took %v", d)
	}
	waitLog(t, r, "INFO media stream ended: canceled")
	// Both slots are free: two streams open at once again.
	var conns []net.Conn
	for i := 0; i < stream.Streams; i++ {
		c := r.dial()
		io.WriteString(c, r.request("GET", "/tv/v1/media/"+tok))
		if h := readHead(t, bufio.NewReader(c)); !strings.HasPrefix(h, "HTTP/1.1 200 ") {
			t.Fatalf("stream %d after disconnect: %q", i, h)
		}
		conns = append(conns, c)
	}
	for _, c := range conns {
		c.Close()
	}
	mu.Lock()
	all := append([]*body(nil), bodies...)
	mu.Unlock()
	for _, b := range all {
		waitClosed(t, b)
	}
}

// G7: a stream longer than ReadHeader + Idle is not cut by the server's timeouts.
func TestLongStreamNotCut(t *testing.T) {
	r := newRig(t, func(c *Config) {
		c.Timeouts.ReadHeader = 150 * time.Millisecond
		c.Timeouts.Idle = 150 * time.Millisecond
	})
	tok := r.mp4Token()
	data := payload(12000)
	r.serveMP4(func(string) (*transport.Response, error) {
		b := newBody([]byte(data))
		b.delay, b.maxRead = 80*time.Millisecond, 1000
		return mediaResponse(200, map[string]string{"Content-Type": "video/mp4", "Content-Length": strconv.Itoa(len(data))}, b), nil
	})
	start := time.Now()
	got := r.get("/tv/v1/media/" + tok)
	if got.status != 200 || string(got.body) != data {
		t.Fatalf("stream %d, %d bytes", got.status, len(got.body))
	}
	if d := time.Since(start); d < 600*time.Millisecond {
		t.Fatalf("stream took only %v: not longer than the timeouts", d)
	}
}

// G8: the TV leaving during a view fetch does not cancel the flight: it completes, the next
// identical request is a cache hit and the upstream call count is unchanged.
func TestFlightSurvivesDisconnect(t *testing.T) {
	r := newRig(t)
	hold := make(chan struct{})
	r.up.starts = make(chan string, 4)
	r.up.done = make(chan string, 4)
	r.up.set("/api/v1/discover?row=trending", answer{status: 200, body: v1Body(1), hold: hold})
	r.up.set("/api/v1/discover?row=popular", answer{status: 200, body: v1Body(2), hold: hold})
	c := r.dial()
	io.WriteString(c, r.request("GET", "/tv/v1/home"))
	for i := 0; i < 2; i++ {
		select {
		case <-r.up.starts:
		case <-time.After(5 * time.Second):
			t.Fatal("flights not started")
		}
	}
	c.Close()
	time.Sleep(100 * time.Millisecond)
	close(hold)
	for i := 0; i < 2; i++ {
		select {
		case <-r.up.done:
		case <-time.After(5 * time.Second):
			t.Fatal("flights cancelled with the TV")
		}
	}
	time.Sleep(50 * time.Millisecond)
	calls := r.up.total()
	got := r.get("/tv/v1/home")
	if got.status != 200 || r.up.total() != calls {
		t.Fatalf("after the TV left: %d, calls %d -> %d", got.status, calls, r.up.total())
	}
}

// Artwork follows the request context: the TV leaving cancels the upstream call at once.
func TestArtworkCancelled(t *testing.T) {
	r := newRig(t)
	hold := make(chan struct{})
	defer close(hold)
	r.up.starts = make(chan string, 1)
	r.up.done = make(chan string, 1)
	r.up.set("/api/v1/artwork/slow.png", answer{status: 200, body: "x", ctype: "image/png", hold: hold})
	c := r.dial()
	io.WriteString(c, r.request("GET", "/img/c/slow.png"))
	<-r.up.starts
	c.Close()
	select {
	case <-r.up.done:
	case <-time.After(2 * time.Second):
		t.Fatal("artwork call not cancelled when the TV left")
	}
}

// openFDs counts the process's open descriptors by probing each number.
func openFDs() int {
	n := 0
	var st syscall.Stat_t
	for fd := 0; fd < 4096; fd++ {
		if syscall.Fstat(fd, &st) == nil {
			n++
		}
	}
	return n
}

// G15: with MaxConns+10 connections at once, at most MaxConns are served together; all are
// answered once slots free; open FDs stay under 200.
func TestConnectionCapServed(t *testing.T) {
	r := newRigOn(t, spreadSources(t)) // one source address per connection: the global cap, not perSourceConns
	hold := make(chan struct{})
	var started atomic.Int32
	r.up.set("/api/v1/artwork/cap.png", answer{status: 200, body: "x", ctype: "image/png", hold: hold, deaf: true})
	r.up.starts = make(chan string, 2*MaxConns)
	var wg sync.WaitGroup
	statuses := make(chan int, MaxConns+10)
	maxFDs := 0
	for i := 0; i < MaxConns+10; i++ {
		c, err := net.DialTimeout("tcp4", r.addr, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(20 * time.Second))
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer c.Close()
			io.WriteString(c, r.request("GET", "/img/c/cap.png"))
			got := readResp(t, bufio.NewReader(c), "GET")
			statuses <- got.status
		}()
	}
	go func() {
		for range r.up.starts {
			started.Add(1)
		}
	}()
	// Every held request is in flight until hold closes, so the number started is the
	// number served at once.
	deadline := time.Now().Add(5 * time.Second)
	for started.Load() < MaxConns && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	maxFDs = openFDs()
	atCap := started.Load()
	if atCap != MaxConns {
		t.Errorf("requests served at once %d, want exactly %d", atCap, MaxConns)
	}
	close(hold)
	wg.Wait()
	r.up.mu.Lock()
	close(r.up.starts) // every call is over: ends the counting goroutine
	r.up.starts = nil
	r.up.mu.Unlock()
	close(statuses)
	n := 0
	for s := range statuses {
		if s != 200 {
			t.Errorf("status %d", s)
		}
		n++
	}
	if n != MaxConns+10 {
		t.Errorf("answered %d", n)
	}
	if maxFDs >= 200 {
		t.Errorf("open FDs %d (client and server sockets together)", maxFDs)
	}
	t.Logf("served at once %d, started in all %d, FDs %d", atCap, started.Load(), maxFDs)
}
