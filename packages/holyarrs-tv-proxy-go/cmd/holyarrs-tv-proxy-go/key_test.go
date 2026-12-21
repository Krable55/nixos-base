package main

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/capability"
)

const testKey2 = "hak_" + "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"

// envRecorder is a process environment that records every name looked up. Its values
// include key-looking decoys that must never be read.
type envRecorder struct {
	mu     sync.Mutex
	vars   map[string]string
	looked map[string]int
}

func newEnv(vars map[string]string) *envRecorder {
	return &envRecorder{vars: vars, looked: map[string]int{}}
}

func (e *envRecorder) lookup(name string) (string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.looked[name]++
	v, ok := e.vars[name]
	return v, ok
}

func (e *envRecorder) names() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var n []string
	for k := range e.looked {
		n = append(n, k)
	}
	return n
}

// fakeUpstream records the X-Api-Key of each request; hold > 0 delays every answer but the
// startup /auth/me probe, which it refuses with 401 (writes stay off).
type fakeUpstream struct {
	mu     sync.Mutex
	keys   []string
	probes int
	hold   time.Duration
	srv    *http.Server
	addr   string
}

func startUpstream(t *testing.T, hold time.Duration) *fakeUpstream {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	u := &fakeUpstream{hold: hold, addr: l.Addr().String()}
	u.srv = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The startup write capability check: refused at once, never held, and counted apart
		// so seen() and hold stay about TV requests.
		if r.URL.Path == capability.ProbePath {
			u.mu.Lock()
			u.probes++
			u.mu.Unlock()
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		u.mu.Lock()
		u.keys = append(u.keys, r.Header.Get("X-Api-Key"))
		u.mu.Unlock()
		if u.hold > 0 {
			select {
			case <-time.After(u.hold):
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[]}`))
	})}
	go func() { _ = u.srv.Serve(l) }()
	t.Cleanup(func() { _ = u.srv.Close() })
	return u
}

func (u *fakeUpstream) seen() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string{}, u.keys...)
}

func writeKey(t *testing.T, dir, content string) {
	t.Helper()
	tmp := filepath.Join(dir, ".api-key.tmp")
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, "api-key")); err != nil { // atomic, as systemd's tmpfs copy appears
		t.Fatal(err)
	}
}

// Slice 3: the key comes only from $CREDENTIALS_DIRECTORY/api-key, re-read per use.

func TestKeyMissingStartsNotReady(t *testing.T) {
	for name, vars := range map[string]map[string]string{
		"no CREDENTIALS_DIRECTORY": {"HOLYARRS_API_KEY": testKey, "API_KEY": testKey},
		"empty directory":          {"CREDENTIALS_DIRECTORY": t.TempDir()},
		"missing directory":        {"CREDENTIALS_DIRECTORY": filepath.Join(t.TempDir(), "gone")},
	} {
		t.Run(name, func(t *testing.T) {
			env := newEnv(vars)
			p := startRun(t, localArgs("--allow-host", testKey), env.lookup)
			if s, ready := health(t, p); s != "ok" || ready {
				t.Fatalf("health %q ready=%v", s, ready)
			}
			for _, n := range env.names() {
				if n != "CREDENTIALS_DIRECTORY" && n != writesSetting && n != mediaSetting {
					t.Errorf("looked up environment variable %q", n)
				}
			}
		})
	}
}

func TestKeyRotation(t *testing.T) {
	dir := t.TempDir()
	up := startUpstream(t, 0)
	env := newEnv(map[string]string{"CREDENTIALS_DIRECTORY": dir, "HOLYARRS_API_KEY": testKey2})
	args := []string{"--upstream", "http://" + up.addr, "--listen", "127.0.0.1", "--port", "0"}
	p := startRun(t, args, env.lookup)
	steps := []struct {
		content string // "" removes the file
		ready   bool
	}{
		{"", false},
		{testKey + "\n", true},
		{"not-a-key", false},
		{" \t" + testKey2 + "\r\n", true},
		{testKey + "é", false},
		{strings.Repeat(" ", 250) + testKey, false}, // past the 256-byte read cap
		{"", false},
		{testKey, true},
	}
	for i, st := range steps {
		if st.content == "" {
			_ = os.Remove(filepath.Join(dir, "api-key"))
		} else {
			writeKey(t, dir, st.content)
		}
		if _, ready := health(t, p); ready != st.ready {
			t.Fatalf("step %d: ready=%v, want %v", i, ready, st.ready)
		}
	}
	// The same credential reaches the upstream, read at the time of the call.
	writeKey(t, dir, testKey2)
	if code, _ := get(t, p.addr(), "127.0.0.1:"+p.port, "/tv/v1/home"); code == 0 {
		t.Fatal("no answer")
	}
	keys := up.seen()
	if len(keys) == 0 || keys[len(keys)-1] != testKey2 {
		t.Fatalf("upstream saw keys %q", keys)
	}
	for _, n := range env.names() {
		if n != "CREDENTIALS_DIRECTORY" && n != writesSetting && n != mediaSetting {
			t.Errorf("looked up environment variable %q", n)
		}
	}
	if out := p.stderr.String() + p.stdout.String(); strings.Contains(out, "hak_") || strings.Contains(out, dir) ||
		strings.Contains(out, up.addr) {
		t.Errorf("output carries a secret or path: %q", out)
	}
}
