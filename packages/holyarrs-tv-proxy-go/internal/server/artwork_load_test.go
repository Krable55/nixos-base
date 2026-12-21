package server

// T8a / F-T8-01: the T8 load probe in-process. 32 and then 64 clients each fetch a 5 MiB
// artwork image at once and read it slowly. Before the fix every request buffered its own
// copy (plus io.ReadAll slack), so live heap went to several hundred MiB, past MemoryMax=128M.
// Now artwork bodies wait for a fixed byte budget, so the heap stays bounded, and every client
// still gets its 200: nobody is refused.

import (
	"io"
	"net"
	"net/http"
	"runtime"
	"runtime/metrics"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const loadImage = 5 << 20 // upstream.ImageCap

// heapBound is the most live-heap growth the probe allows: MemoryMax=128M less 32 MiB for the
// runtime, stacks, connection buffers and the process's baseline.
const heapBound = 96 << 20

// distinctSources hides each accepted connection's IP from the per-source limit.
type distinctSources struct{ net.Listener }

type sourceless struct{ net.Conn }

type opaqueAddr struct{}

func (opaqueAddr) Network() string { return "probe" }
func (opaqueAddr) String() string  { return "probe-client" }

func (sourceless) RemoteAddr() net.Addr { return opaqueAddr{} }

func (l distinctSources) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return sourceless{c}, nil
}

func liveHeapBytes() uint64 {
	s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(s)
	return s[0].Value.Uint64()
}

func TestArtworkLoadHeapIsBounded(t *testing.T) {
	if testing.Short() {
		t.Skip("load probe")
	}
	tl, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	// Every client here is 127.0.0.1; the probe models 64 TV-like hosts, so each connection
	// is its own source and only the global cap (MaxConns) applies.
	r := newRigOn(t, distinctSources{tl}, func(c *Config) { c.Timeouts.ReplyWrite = 30 * time.Second })
	r.up.set("/api/v1/artwork/big.jpg", answer{status: 200, body: strings.Repeat("J", loadImage), ctype: "image/jpeg"})
	probeArtworkHeap(t, r, func(int) string { return "/img/c/big.jpg" })
}

// probeArtworkHeap has 32 and then 64 slow clients fetch a capped image at once, the i-th from
// target(i), and fails unless each gets the whole image and live heap growth stays under heapBound.
func probeArtworkHeap(t *testing.T, r *rig, target func(i int) string) {
	t.Helper()
	client := &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{
		DisableKeepAlives: true, MaxConnsPerHost: 0,
		DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
	}}
	defer client.CloseIdleConnections()

	runtime.GC()
	base := liveHeapBytes()
	var peak atomic.Uint64
	stop, sampled := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(sampled)
		for {
			if h := liveHeapBytes(); h > peak.Load() {
				peak.Store(h)
			}
			select {
			case <-stop:
				return
			case <-time.After(250 * time.Microsecond):
			}
		}
	}()
	for _, n := range []int{32, 64} {
		var wg sync.WaitGroup
		var bad atomic.Int64
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				res, err := client.Get("http://" + r.addr + target(i))
				if err != nil {
					t.Logf("get: %v", err)
					bad.Add(1)
					return
				}
				defer res.Body.Close()
				time.Sleep(50 * time.Millisecond) // a slow TV: the server's write waits on it
				got, err := io.Copy(io.Discard, res.Body)
				if err != nil || res.StatusCode != 200 || got != loadImage {
					t.Logf("answer: %d %d %v", res.StatusCode, got, err)
					bad.Add(1)
				}
			}()
		}
		wg.Wait()
		if bad.Load() != 0 {
			t.Fatalf("%d clients: %d did not get the whole image", n, bad.Load())
		}
	}
	close(stop)
	<-sampled
	grow := int64(peak.Load()) - int64(base)
	t.Logf("live heap growth peak %.1f MiB (bound %d MiB)", float64(grow)/(1<<20), heapBound>>20)
	if !raceBuild && grow > heapBound {
		t.Fatalf("live heap grew %.1f MiB under 64 concurrent 5 MiB artwork fetches (bound %d MiB)",
			float64(grow)/(1<<20), heapBound>>20)
	}
}

// Each artwork answer gives its bytes back once sent: more full-cap images in a row than the
// budget holds all answer at once, none waits for the call deadline.
func TestArtworkReleasesBudgetAfterSend(t *testing.T) {
	r := newRig(t)
	r.up.set("/api/v1/artwork/big.jpg", answer{status: 200, body: strings.Repeat("J", loadImage), ctype: "image/jpeg"})
	for i := range 12 {
		start := time.Now()
		got := r.get("/img/c/big.jpg")
		if got.status != 200 || len(got.body) != loadImage {
			t.Fatalf("fetch %d: %d (%d bytes)", i, got.status, len(got.body))
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Fatalf("fetch %d waited %v: an earlier answer kept its budget", i, d)
		}
	}
}

// TVs that ask for full-cap images and leave without reading give their bytes back when the
// write fails: the next client is answered at once.
func TestArtworkBudgetFreedWhenClientsLeave(t *testing.T) {
	tl, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := newRigOn(t, distinctSources{tl})
	r.up.set("/api/v1/artwork/big.jpg", answer{status: 200, body: strings.Repeat("J", loadImage), ctype: "image/jpeg"})
	var conns []net.Conn
	for range 12 { // twice what the budget holds
		c := r.dial()
		if _, err := io.WriteString(c, r.request("GET", "/img/c/big.jpg")); err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	time.Sleep(300 * time.Millisecond) // the first six are admitted and blocked writing
	for _, c := range conns {
		if tc, ok := c.(*net.TCPConn); ok {
			_ = tc.SetLinger(0) // reset: the server's write fails now
		}
		c.Close()
	}
	start := time.Now()
	got := r.get("/img/c/big.jpg")
	if got.status != 200 || len(got.body) != loadImage {
		t.Fatalf("after the TVs left: %d", got.status)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("waited %v for bytes held by clients that had left", d)
	}
}
