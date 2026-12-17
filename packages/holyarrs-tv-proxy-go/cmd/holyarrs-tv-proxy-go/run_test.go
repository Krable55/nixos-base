package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// syncBuf is a goroutine-safe stderr/stdout capture.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

var listeningLine = regexp.MustCompile(`(?m)^INFO listening on ([0-9.]+):([0-9]+)\n`)

// proc is one in-process run on real TCP.
type proc struct {
	sig    chan os.Signal
	done   chan int
	stdout *syncBuf
	stderr *syncBuf
	ip     string
	port   string
	code   int
	ended  bool
}

func startRun(t *testing.T, args []string, env func(string) (string, bool)) *proc {
	return startRunWith(t, args, env, net.Listen)
}

func startRunWith(t *testing.T, args []string, env func(string) (string, bool),
	listen func(string, string) (net.Listener, error)) *proc {
	t.Helper()
	p := &proc{sig: make(chan os.Signal, 2), done: make(chan int, 1), stdout: &syncBuf{}, stderr: &syncBuf{}}
	go func() { p.done <- run(args, env, listen, p.sig, p.stdout, p.stderr) }()
	t.Cleanup(func() {
		if !p.ended {
			p.sig <- syscall.SIGTERM
			p.wait(t, 20*time.Second)
		}
	})
	deadline := time.After(5 * time.Second)
	for {
		if m := listeningLine.FindStringSubmatch(p.stderr.String()); m != nil {
			p.ip, p.port = m[1], m[2]
			return p
		}
		select {
		case code := <-p.done:
			p.ended, p.code = true, code
			t.Fatalf("run ended before listening: %d %q", code, p.stderr.String())
		case <-deadline:
			t.Fatalf("no listening line: %q", p.stderr.String())
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func (p *proc) wait(t *testing.T, limit time.Duration) int {
	t.Helper()
	if p.ended {
		return p.code
	}
	select {
	case p.code = <-p.done:
		p.ended = true
	case <-time.After(limit):
		t.Fatalf("run did not return within %v; stderr %q", limit, p.stderr.String())
	}
	return p.code
}

func (p *proc) addr() string { return net.JoinHostPort("127.0.0.1", p.port) }

// get sends one GET with the given Host header on a fresh connection.
func get(t *testing.T, addr, host, path string) (int, string) {
	t.Helper()
	c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, Proxy: nil}}
	req, err := http.NewRequest(http.MethodGet, "http://"+addr+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	res, err := c.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func health(t *testing.T, p *proc) (status string, ready bool) {
	t.Helper()
	code, body := get(t, p.addr(), "127.0.0.1:"+p.port, "/healthz")
	if code != 200 {
		t.Fatalf("healthz %d %q", code, body)
	}
	var h struct {
		Status string `json:"status"`
		Ready  bool   `json:"ready"`
	}
	if err := json.Unmarshal([]byte(body), &h); err != nil {
		t.Fatalf("healthz body %q: %v", body, err)
	}
	return h.Status, h.Ready
}

func localArgs(extra ...string) []string {
	return append([]string{"--upstream", "http://127.0.0.1:9", "--listen", "127.0.0.1", "--port", "0"}, extra...)
}

// Slice 2: tcp4 listen, port 0, the bound port in the allowed set, the startup log.

func TestListenPort0AllowedHosts(t *testing.T) {
	p := startRun(t, localArgs("--allow-host", "tv.lan:5410"), noEnv)
	if p.ip != "127.0.0.1" || p.port == "0" {
		t.Fatalf("listening on %s:%s", p.ip, p.port)
	}
	if s, _ := health(t, p); s != "ok" {
		t.Fatalf("status %q", s)
	}
	for host, want := range map[string]int{
		"127.0.0.1:" + p.port: 200, "localhost:" + p.port: 200, "tv.lan:5410": 200,
		"tv.lan:" + p.port: 403, "127.0.0.1:1": 403, "evil.example": 403,
	} {
		if code, _ := get(t, p.addr(), host, "/healthz"); code != want {
			t.Errorf("Host %q: %d, want %d", host, code, want)
		}
	}
}

func TestListenLogsBoundAddress(t *testing.T) {
	args := []string{"--upstream", "http://127.0.0.1:9", "--listen", "localhost", "--port", "0"}
	p := startRun(t, args, noEnv)
	if p.ip != "127.0.0.1" {
		t.Fatalf("listening on %s, want the bound address 127.0.0.1", p.ip)
	}
	if lines := strings.Count(p.stderr.String(), "\n"); lines != 2 {
		t.Fatalf("stderr %q", p.stderr.String())
	}
}

// B-tcp4: --listen 0.0.0.0 takes IPv4 only, as Python's AF_INET socket does.
func TestListenTCP4Only(t *testing.T) {
	args := []string{"--upstream", "http://127.0.0.1:9", "--listen", "0.0.0.0", "--port", "0"}
	p := startRun(t, args, noEnv)
	if p.ip != "0.0.0.0" {
		t.Fatalf("listening on %s", p.ip)
	}
	c, err := net.DialTimeout("tcp4", p.addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("IPv4 dial: %v", err)
	}
	c.Close()
	if c, err := net.DialTimeout("tcp6", net.JoinHostPort("::1", p.port), 2*time.Second); err == nil {
		c.Close()
		t.Fatalf("[::1]:%s accepted a connection", p.port)
	}
}
