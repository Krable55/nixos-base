package transport

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func fast(w *world, setup time.Duration) *Client {
	cfg := w.cfg()
	cfg.Setup = setup
	c, err := New(cfg)
	if err != nil {
		panic(err)
	}
	return c
}

func within(t *testing.T, limit time.Duration, f func()) time.Duration {
	t.Helper()
	start := time.Now()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(limit):
		t.Fatalf("still blocked after %v", limit)
	}
	return time.Since(start)
}

func settled(t *testing.T, before int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		runtime.GC()
		if n := runtime.NumGoroutine(); n <= before {
			return
		} else if time.Now().After(deadline) {
			buf := make([]byte, 1<<16)
			t.Fatalf("goroutines: %d now, %d before\n%s", n, before, buf[:runtime.Stack(buf, true)])
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTheDefaultSetupTimeoutIsPythons(t *testing.T) {
	if SetupTimeout != 5*time.Second {
		t.Fatalf("SetupTimeout = %v", SetupTimeout)
	}
}

func TestAResolverThatIgnoresItsContextCannotHoldARequest(t *testing.T) {
	before := runtime.NumGoroutine()
	w := plain(t)
	release := make(chan struct{})
	var returned atomic.Bool
	w.dnsFunc = func(ctx context.Context, host string) ([]netip.Addr, error) {
		<-release // ignores ctx
		returned.Store(true)
		return []netip.Addr{ip(okayIP)}, nil
	}
	var err error
	took := within(t, 3*time.Second, func() { _, err = fast(w, 60*time.Millisecond).Open(context.Background(), Request{URL: video(hostA)}) })
	if !errors.Is(err, ErrTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if took < 50*time.Millisecond {
		t.Fatalf("gave up after %v, before the deadline", took)
	}
	if len(w.dialedList()) != 0 {
		t.Fatalf("dialled %v after the deadline", w.dialedList())
	}
	close(release)
	settled(t, before)
}

func TestALateDialedConnectionIsClosed(t *testing.T) {
	before := runtime.NumGoroutine()
	w := plain(t)
	release := make(chan struct{})
	late := make(chan net.Conn, 1)
	cfg := w.cfg()
	cfg.Setup = 60 * time.Millisecond
	cfg.Dialer = dialerFunc(func(ctx context.Context, network, address string) (net.Conn, error) {
		<-release
		a, b := net.Pipe()
		late <- b
		return a, nil
	})
	c, _ := New(cfg)
	var err error
	within(t, 3*time.Second, func() { _, err = c.Open(context.Background(), Request{URL: video(hostA)}) })
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
	close(release)
	peer := <-late
	peer.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := peer.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("late connection was not closed: %v", err)
	}
	settled(t, before)
}

type dialerFunc func(ctx context.Context, network, address string) (net.Conn, error)

func (f dialerFunc) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return f(ctx, network, address)
}

func TestEverySetupPhaseIsBoundedByTheDeadline(t *testing.T) {
	phases := map[string]Origin{
		"no tls hello": nil, // handled below: the origin never speaks TLS
		"no response":  func(s *Session) { io.Copy(io.Discard, s.W) },
		"partial head": func(s *Session) {
			io.WriteString(s.W, "HTTP/1.1 200 OK\r\nContent-Length: 5\r\n")
			io.Copy(io.Discard, s.W)
		},
		"drip head":      func(s *Session) { slowHead(s, 40*time.Millisecond) },
		"redirect stall": nil,
	}
	for name, origin := range phases {
		before := runtime.NumGoroutine()
		w := plain(t)
		switch name {
		case "no tls hello":
			w.origins[ip(okayIP)] = func(s *Session) {}
			w.silent = true
		case "redirect stall":
			w.serve(okayIP, Reply(redirectTo("https://"+hostB+"/v")))
			w.resolve(hostB, ipB)
			w.serve(ipB, func(s *Session) { io.Copy(io.Discard, s.W) })
		default:
			w.serve(okayIP, origin)
		}
		var err error
		took := within(t, 3*time.Second, func() { _, err = fast(w, 150*time.Millisecond).Open(context.Background(), Request{URL: video(hostA)}) })
		if !errors.Is(err, ErrTimeout) || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: err = %v", name, err)
		}
		if took > time.Second {
			t.Errorf("%s: took %v", name, took)
		}
		w.shutdown()
		settled(t, before)
	}
}

func slowHead(s *Session, gap time.Duration) {
	for _, b := range []byte("HTTP/1.1 200 OK\r\nX-Slow: " + strings.Repeat("a", 200)) {
		if _, err := s.W.Write([]byte{b}); err != nil {
			return
		}
		time.Sleep(gap)
	}
}

func TestOneDeadlineSpansAllHops(t *testing.T) {
	w := chainWorld(t)
	w.serve(okayIP, func(s *Session) { time.Sleep(60 * time.Millisecond); Reply(redirectTo("/again"))(s) })
	var err error
	took := within(t, 3*time.Second, func() { _, err = fast(w, 150*time.Millisecond).Open(context.Background(), Request{URL: video(hostA)}) })
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
	if len(w.dialedList()) >= 4 || took > time.Second {
		t.Fatalf("%d hops in %v: each hop got a fresh deadline", len(w.dialedList()), took)
	}
}

func TestACancelledCallerEndsSetupAndIsReportedAsCancelled(t *testing.T) {
	before := runtime.NumGoroutine()
	w := plain(t)
	ctx, cancel := context.WithCancel(context.Background())
	w.serve(okayIP, func(s *Session) { cancel(); io.Copy(io.Discard, s.W) })
	var err error
	took := within(t, 3*time.Second, func() { _, err = w.client(t).Open(ctx, Request{URL: video(hostA)}) })
	if !errors.Is(err, ErrCanceled) || !errors.Is(err, context.Canceled) || errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
	if took > time.Second {
		t.Fatalf("took %v", took)
	}
	w.shutdown()
	settled(t, before)
}

func TestACancelledContextNeverReachesTheNetwork(t *testing.T) {
	w := plain(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	resp, err := w.client(t).Open(ctx, Request{URL: video(hostA)})
	if resp != nil || !errors.Is(err, ErrCanceled) {
		t.Fatalf("resp=%v err=%v", resp, err)
	}
	// a resolver started in the background would have recorded itself by now
	time.Sleep(100 * time.Millisecond)
	if len(w.resolvedList())+len(w.dialedList()) != 0 {
		t.Fatalf("resolved %v dialled %v", w.resolvedList(), w.dialedList())
	}
}

func TestTheSetupDeadlineDoesNotLimitTheBody(t *testing.T) {
	w := plain(t)
	w.serve(okayIP, func(s *Session) {
		io.WriteString(s.W, head(200, "Content-Length: 4"))
		for i := 0; i < 4; i++ {
			time.Sleep(80 * time.Millisecond)
			io.WriteString(s.W, "x")
		}
	})
	resp, err := fast(w, 150*time.Millisecond).Open(context.Background(), Request{URL: video(hostA)})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body) // 320ms of body, more than twice the setup deadline
	if err != nil || string(got) != "xxxx" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestTheBodyIsStreamedNotBuffered(t *testing.T) {
	w := plain(t)
	gate := make(chan struct{})
	w.serve(okayIP, func(s *Session) {
		io.WriteString(s.W, head(200, "Content-Length: 10")+"hello")
		<-gate
		io.WriteString(s.W, "world")
	})
	resp, err := open(t, w, video(hostA))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 5)
	within(t, 2*time.Second, func() { _, err = io.ReadFull(resp.Body, buf) })
	if err != nil || string(buf) != "hello" {
		t.Fatalf("%q %v: the first bytes waited for the rest", buf, err)
	}
	close(gate)
	rest, _ := io.ReadAll(resp.Body)
	if string(rest) != "world" {
		t.Fatalf("rest %q", rest)
	}
}

func TestCancellingTheCallerClosesABlockedBodyRead(t *testing.T) {
	before := runtime.NumGoroutine()
	w := plain(t)
	w.serve(okayIP, Hold(head(200, "Content-Length: 100")+"hello"))
	ctx, cancel := context.WithCancel(context.Background())
	resp, err := w.client(t).Open(ctx, Request{URL: video(hostA)})
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	io.ReadFull(resp.Body, buf)
	errc := make(chan error, 1)
	go func() { _, err := resp.Body.Read(buf); errc <- err }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-errc:
		if !errors.Is(err, ErrCanceled) || !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the read stayed blocked after cancellation")
	}
	select {
	case <-w.sessions()[0].Done:
	case <-time.After(2 * time.Second):
		t.Fatal("the connection stayed open")
	}
	resp.Body.Close()
	w.shutdown()
	settled(t, before)
}

func TestACallerDeadlineEndsTheBodyToo(t *testing.T) {
	w := plain(t)
	w.serve(okayIP, Hold(head(200, "Content-Length: 100")+"hello"))
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	resp, err := w.client(t).Open(ctx, Request{URL: video(hostA)})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, err = io.ReadAll(resp.Body)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}

func TestAnIdleReadDeadlineEndsAReadWithATimeoutReason(t *testing.T) {
	w := plain(t)
	w.serve(okayIP, Hold(head(200, "Content-Length: 100")+"hello"))
	resp, err := open(t, w, video(hostA))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	io.ReadFull(resp.Body, make([]byte, 5))
	if err := resp.Body.SetReadDeadline(time.Now().Add(80 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var rerr error
	took := within(t, 2*time.Second, func() { _, rerr = resp.Body.Read(make([]byte, 1)) })
	if !errors.Is(rerr, ErrTimeout) || !errors.Is(rerr, os.ErrDeadlineExceeded) || took < 60*time.Millisecond {
		t.Fatalf("err = %v after %v", rerr, took)
	}
	if strings.Contains(rerr.Error(), "127.0.0.1") {
		t.Fatalf("read error leaks an address: %v", rerr)
	}
}

func TestCloseDoesNotDrainAndHangsUpAtOnce(t *testing.T) {
	w := plain(t)
	w.serve(okayIP, func(s *Session) {
		io.WriteString(s.W, head(200, "Content-Length: 1000000000")+"hello")
		Hold("")(s)
	})
	resp, err := open(t, w, video(hostA))
	if err != nil {
		t.Fatal(err)
	}
	took := within(t, 2*time.Second, func() { resp.Body.Close() })
	if took > 500*time.Millisecond {
		t.Fatalf("Close took %v", took)
	}
	select {
	case <-w.sessions()[0].Done:
	case <-time.After(2 * time.Second):
		t.Fatal("the origin never saw the hang-up")
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := resp.Body.Read(make([]byte, 1)); err == nil {
		t.Fatal("read after close succeeded")
	}
}

func TestBodyErrorsAreFixedReasonsAndEOFIsPassedThrough(t *testing.T) {
	w := plain(t)
	w.serve(okayIP, Reply(head(200, "Content-Length: 10")+"hello")) // hangs up early
	resp, err := open(t, w, video(hostA))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, err = io.ReadAll(resp.Body)
	if err != io.ErrUnexpectedEOF {
		t.Fatalf("short body: %v", err)
	}
	w.serve(okayIP, Reply(head(200, "Transfer-Encoding: chunked")+"zz\r\n"))
	resp, err = open(t, w, video(hostA))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if _, err = io.ReadAll(resp.Body); !errors.Is(err, ErrRead) {
		t.Fatalf("bad chunk: %v", err)
	}
	w.serve(okayIP, Reply(head(200, "Content-Length: 3")+"abc"))
	resp, err = open(t, w, video(hostA))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if got, err := io.ReadAll(resp.Body); err != nil || string(got) != "abc" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestConcurrentOpensLeakNothing(t *testing.T) {
	before := runtime.NumGoroutine()
	w := chainWorld(t)
	var mu sync.Mutex
	n := 0
	w.serve(okayIP, func(s *Session) {
		mu.Lock()
		n++
		k := n
		mu.Unlock()
		switch k % 4 {
		case 0:
			Reply(redirectTo("https://" + hostB + "/v"))(s)
		case 1:
			Reply(head(200, "Content-Length: 3") + "abc")(s)
		case 2:
			Hold(head(200, "Content-Length: 100") + "partial")(s)
		default:
			io.WriteString(s.W, "garbage")
		}
	})
	w.serve(ipB, Reply(head(200, "Content-Length: 0")))
	c := w.client(t)
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), time.Duration(20+i*5)*time.Millisecond)
			defer cancel()
			resp, err := c.Open(ctx, Request{URL: video(hostA)})
			if err != nil {
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}(i)
	}
	wg.Wait()
	w.shutdown()
	settled(t, before)
}
