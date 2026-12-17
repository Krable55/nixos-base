package main

import (
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// settle waits (bounded) until goroutines are at most base, dumping stacks on failure.
func settle(t testing.TB, base int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		n := runtime.NumGoroutine()
		if n <= base {
			return
		}
		if time.Now().After(deadline) {
			buf := make([]byte, 1<<20)
			buf = buf[:runtime.Stack(buf, true)]
			t.Fatalf("goroutines %d, baseline %d\n%s", n, base, buf)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// openFDs counts open descriptors below 4096 by fstat (darwin cannot list /dev/fd here).
func openFDs(t testing.TB) int {
	t.Helper()
	n := 0
	var st syscall.Stat_t
	for fd := 0; fd < 4096; fd++ {
		if syscall.Fstat(fd, &st) == nil {
			n++
		}
	}
	return n
}

func keyedRun(t *testing.T, hold time.Duration) (*proc, *fakeUpstream) {
	t.Helper()
	dir := t.TempDir()
	writeKey(t, dir, testKey)
	up := startUpstream(t, hold)
	args := []string{"--upstream", "http://" + up.addr, "--listen", "127.0.0.1", "--port", "0"}
	return startRun(t, args, newEnv(map[string]string{"CREDENTIALS_DIRECTORY": dir}).lookup), up
}

func waitUpstream(t *testing.T, up *fakeUpstream) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(up.seen()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("upstream never called")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Slice 4: SIGINT/SIGTERM => bounded graceful Shutdown, then Close; deterministic exit codes.

func TestSignalExitZero(t *testing.T) {
	for _, sig := range []os.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run(sig.String(), func(t *testing.T) {
			p := startRun(t, localArgs(), noEnv)
			health(t, p)
			p.sig <- sig
			if code := p.wait(t, 3*time.Second); code != 0 {
				t.Fatalf("exit %d", code)
			}
			want := "INFO writes off\nINFO listening on 127.0.0.1:" + p.port + "\nINFO shutting down\n"
			if got := p.stderr.String(); got != want || p.stdout.String() != "" {
				t.Fatalf("stderr %q stdout %q", got, p.stdout.String())
			}
			if c, err := net.DialTimeout("tcp4", p.addr(), time.Second); err == nil {
				c.Close()
				t.Fatal("still accepting after exit")
			}
		})
	}
}

// A request in flight when the signal arrives still gets its whole answer.
func TestSignalDrainsInFlight(t *testing.T) {
	p, up := keyedRun(t, 1500*time.Millisecond)
	type result struct {
		code int
		err  error
	}
	got := make(chan result, 1)
	go func() {
		c := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		req, _ := http.NewRequest(http.MethodGet, "http://"+p.addr()+"/tv/v1/home", nil)
		req.Host = "127.0.0.1:" + p.port
		res, err := c.Do(req)
		if err != nil {
			got <- result{err: err}
			return
		}
		_, err = io.ReadAll(res.Body)
		res.Body.Close()
		got <- result{code: res.StatusCode, err: err}
	}()
	waitUpstream(t, up)
	p.sig <- syscall.SIGTERM
	r := <-got
	if r.err != nil || r.code == 0 {
		t.Fatalf("in-flight request: code %d err %v", r.code, r.err)
	}
	if code := p.wait(t, 8*time.Second); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(p.stderr.String(), "\nINFO shutting down\n") {
		t.Fatalf("stderr %q", p.stderr.String())
	}
}

// An upstream that never answers cannot hold the process: Drain, then Close, then exit 0.
func TestSignalBounded(t *testing.T) {
	p, up := keyedRun(t, time.Minute)
	go func() {
		c := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		req, _ := http.NewRequest(http.MethodGet, "http://"+p.addr()+"/tv/v1/home", nil)
		req.Host = "127.0.0.1:" + p.port
		if res, err := c.Do(req); err == nil {
			res.Body.Close()
		}
	}()
	waitUpstream(t, up)
	start := time.Now()
	p.sig <- syscall.SIGTERM
	if code := p.wait(t, 15*time.Second); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if d := time.Since(start); d > 11*time.Second {
		t.Fatalf("stop took %v", d)
	} else {
		t.Logf("stop took %v", d)
	}
}

// brokenListener fails Accept permanently, as a listener closed under the server would.
type brokenListener struct{ net.Listener }

func (b brokenListener) Accept() (net.Conn, error) { return nil, errors.New("test: accept broken") }

func TestServeFailureExitsOne(t *testing.T) {
	listen := func(network, addr string) (net.Listener, error) {
		l, err := net.Listen(network, addr)
		if err != nil {
			return nil, err
		}
		return brokenListener{l}, nil
	}
	p := &proc{sig: make(chan os.Signal, 1), done: make(chan int, 1), stdout: &syncBuf{}, stderr: &syncBuf{}}
	go func() { p.done <- run(localArgs(), noEnv, listen, p.sig, p.stdout, p.stderr) }()
	if code := p.wait(t, 5*time.Second); code != 1 {
		t.Fatalf("exit %d", code)
	}
	got := p.stderr.String()
	if !listeningLine.MatchString(got) || !strings.HasSuffix(got, "\nERROR serve failed\n") ||
		strings.Contains(got, "accept broken") {
		t.Fatalf("stderr %q", got)
	}
}

func TestRunLeavesNothing(t *testing.T) {
	baseG, baseFD := runtime.NumGoroutine(), openFDs(t)
	func() {
		p, up := keyedRun(t, 0)
		for range 5 {
			health(t, p)
			get(t, p.addr(), "127.0.0.1:"+p.port, "/tv/v1/home")
		}
		p.sig <- syscall.SIGTERM
		if code := p.wait(t, 8*time.Second); code != 0 {
			t.Fatalf("exit %d", code)
		}
		_ = up.srv.Close()
	}()
	settle(t, baseG)
	if fd := openFDs(t); fd > baseFD {
		t.Fatalf("open fds %d, baseline %d", fd, baseFD)
	}
}
