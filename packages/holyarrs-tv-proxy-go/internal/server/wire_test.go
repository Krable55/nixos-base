package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/media/transport"
)

// Slice 10: Wire and KeyReader (Python read_key parity; rotation picked up on the next call).

type keyFS struct {
	mu      sync.Mutex
	files   map[string]string
	opens   []string
	closes  int
	openErr error
	readErr error
}

type keyFile struct {
	r  io.Reader
	fs *keyFS
}

func (f *keyFile) Read(p []byte) (int, error) {
	if f.fs.readErr != nil {
		return 0, f.fs.readErr
	}
	return f.r.Read(p)
}
func (f *keyFile) Close() error { f.fs.mu.Lock(); f.fs.closes++; f.fs.mu.Unlock(); return nil }

func (fs *keyFS) open(name string) (io.ReadCloser, error) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.opens = append(fs.opens, name)
	if fs.openErr != nil {
		return nil, fs.openErr
	}
	content, ok := fs.files[name]
	if !ok {
		return nil, errors.New("no such file " + secret)
	}
	return &keyFile{r: strings.NewReader(content), fs: fs}, nil
}

func env(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestKeyReaderParity(t *testing.T) {
	k := testKey
	ws := " \t\n\v\f\r\x1c\x1d\x1e\x1f"
	cases := []struct {
		name, content, want string
	}{
		{"plain", k, k},
		{"newline", k + "\n", k},
		{"python whitespace set", ws + k + ws, k},
		{"interior space", k[:10] + " " + k[10:], ""},
		{"nbsp is not ASCII", " " + k, ""},
		{"NUL is not whitespace", k + "\x00", ""},
		{"high byte after the key", k + "\n\x80", ""},
		{"high byte past 256", k + strings.Repeat(" ", 256-len(k)) + "\x80", k},
		{"key cut at 256", strings.Repeat(" ", 250) + k, ""},
		{"key ends at 256", strings.Repeat(" ", 256-len(k)) + k + "junk", k},
		{"short", k[:len(k)-1], ""},
		{"long", k + "A", ""},
		{"upper prefix", "HAK_" + k[4:], ""},
		{"bad char", k[:len(k)-1] + "+", ""},
		{"dash underscore", "hak_" + strings.Repeat("-_", 21) + "Z", "hak_" + strings.Repeat("-_", 21) + "Z"},
		{"empty", "", ""},
	}
	for _, c := range cases {
		fs := &keyFS{files: map[string]string{"/run/creds/api-key": c.content}}
		read := KeyReader(env(map[string]string{"CREDENTIALS_DIRECTORY": "/run/creds"}), fs.open)
		if got := read(); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if fs.closes != 1 {
			t.Errorf("%s: closes %d", c.name, fs.closes)
		}
	}
}

func TestKeyReaderPaths(t *testing.T) {
	fs := &keyFS{files: map[string]string{"/d/api-key": testKey}}
	if got := KeyReader(env(map[string]string{"CREDENTIALS_DIRECTORY": "/d/"}), fs.open)(); got != testKey {
		t.Fatalf("trailing slash: %q", got)
	}
	if got := KeyReader(env(map[string]string{"CREDENTIALS_DIRECTORY": "/d"}), fs.open)(); got != testKey {
		t.Fatalf("plain dir: %q", got)
	}
	if strings.Join(fs.opens, ",") != "/d/api-key,/d/api-key" {
		t.Fatalf("opened %q", fs.opens)
	}
	for name, e := range map[string]map[string]string{"unset": {}, "empty": {"CREDENTIALS_DIRECTORY": ""}} {
		fs := &keyFS{}
		if got := KeyReader(env(e), fs.open)(); got != "" || len(fs.opens) != 0 {
			t.Errorf("%s: %q, opens %q", name, got, fs.opens)
		}
	}
	bad := &keyFS{openErr: errors.New("denied")}
	if got := KeyReader(env(map[string]string{"CREDENTIALS_DIRECTORY": "/d"}), bad.open)(); got != "" {
		t.Fatalf("open error: %q", got)
	}
	readFail := &keyFS{files: map[string]string{"/d/api-key": testKey}, readErr: errors.New("eio")}
	if got := KeyReader(env(map[string]string{"CREDENTIALS_DIRECTORY": "/d"}), readFail.open)(); got != "" || readFail.closes != 1 {
		t.Fatalf("read error: %q closes %d", got, readFail.closes)
	}
}

// Rotation: every call re-reads the file, so a new key (or a removed one) is seen at once.
func TestKeyReaderRotation(t *testing.T) {
	fs := &keyFS{files: map[string]string{"/d/api-key": testKey}}
	read := KeyReader(env(map[string]string{"CREDENTIALS_DIRECTORY": "/d"}), fs.open)
	other := "hak_" + strings.Repeat("B", 43)
	if read() != testKey {
		t.Fatal("first read")
	}
	fs.mu.Lock()
	fs.files["/d/api-key"] = other
	fs.mu.Unlock()
	if read() != other {
		t.Fatal("rotated key not picked up")
	}
	fs.mu.Lock()
	delete(fs.files, "/d/api-key")
	fs.mu.Unlock()
	if read() != "" {
		t.Fatal("removed key still returned")
	}
	if len(fs.opens) != 3 {
		t.Fatalf("opens %d", len(fs.opens))
	}
}

func TestWireRefusesBadBase(t *testing.T) {
	for _, base := range []string{"", "ftp://h" + secret, "http://user:" + secret + "@h/", "http://h/?" + secret,
		"http://h/#" + secret, "https://h/\x01" + secret} {
		cfg, err := Wire(base, func() string { return testKey })
		if !errors.Is(err, ErrConfig) || cfg.Upstream != nil {
			t.Errorf("%q: %v", base, err)
		}
		if err != nil && strings.Contains(err.Error(), secret) {
			t.Errorf("error echoes the base: %v", err)
		}
	}
	if _, err := Wire("http://h", nil); !errors.Is(err, ErrConfig) {
		t.Errorf("nil key: %v", err)
	}
}

// Wire composes a working Config: the upstream client and the segment origin reach the base
// with the key; the MP4 opener is the confined transport; the clock is the process clock.
func TestWireComposes(t *testing.T) {
	var mu sync.Mutex
	var seen []*http.Request
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Clone(context.Background()))
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/seg") {
			w.Header().Set("Content-Type", "video/mp2t")
			w.Write([]byte("G"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{}`))
	}))
	defer hs.Close()
	key := func() string { return testKey }
	cfg, err := Wire(hs.URL+"/prefix/", key)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Upstream == nil || cfg.Media == nil || cfg.Segments == nil || cfg.Key == nil || cfg.Rand != nil ||
		cfg.Log != nil || cfg.AllowHosts != nil || cfg.Timeouts != (Timeouts{}) {
		t.Fatalf("config %+v", cfg)
	}
	if _, ok := cfg.Media.(*transport.Client); !ok {
		t.Fatalf("media opener %T", cfg.Media)
	}
	if b, err := cfg.Upstream.JSON(context.Background(), "/api/v1/x"); err != nil || string(b) != "{}" {
		t.Fatalf("upstream: %q %v", b, err)
	}
	resp, err := cfg.Segments(context.Background(), "/api/v1/trailer/stream/t/seg", "bytes=0-")
	if err != nil {
		t.Fatalf("segments: %v", err)
	}
	resp.Body.Close()
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 {
		t.Fatalf("requests %d", len(seen))
	}
	for _, r := range seen {
		if r.Header.Get("X-Api-Key") != testKey || !strings.HasPrefix(r.URL.Path, "/prefix/api/v1/") {
			t.Errorf("request %s %v", r.URL.Path, r.Header)
		}
	}
	if seg := seen[1]; seg.Header.Get("Range") != "bytes=0-" || seg.Header.Get("Accept-Encoding") != "identity" ||
		seg.Header.Get("User-Agent") != "holyarrs-tv-proxy/1" {
		t.Errorf("segment headers %v", seg.Header)
	}
	// The process clock.
	m1 := cfg.Clock.Mono()
	time.Sleep(2 * time.Millisecond)
	if m2 := cfg.Clock.Mono(); m2 <= m1 || m1 < 0 {
		t.Errorf("mono %v -> %v", m1, m2)
	}
	if d := time.Since(cfg.Clock.Wall()); d < 0 || d > time.Second {
		t.Errorf("wall off by %v", d)
	}
	fired := make(chan struct{})
	cfg.Clock.AfterFunc(time.Millisecond, func() { close(fired) })
	stop := cfg.Clock.AfterFunc(time.Hour, func() { t.Error("stopped timer fired") })
	if !stop() {
		t.Error("stop of a pending timer returned false")
	}
	select {
	case <-fired:
	case <-time.After(2 * time.Second):
		t.Error("AfterFunc did not fire")
	}
	// The wired Config, completed with a Log, makes a server.
	cfg.Log = func(Level, string) {}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
}

// The production resolver is the pure-Go one, and the dialer uses it.
func TestProductionDeps(t *testing.T) {
	d := productionDeps()
	if d.resolver == nil || !d.resolver.PreferGo || d.dialer == nil || d.dialer.Resolver != d.resolver {
		t.Fatalf("deps %+v", d)
	}
	if d.upstream == nil || d.upstream.Proxy != nil || !d.upstream.DisableKeepAlives || !d.upstream.DisableCompression ||
		d.upstream.ForceAttemptHTTP2 || d.upstream.DialContext == nil {
		t.Fatalf("upstream transport %+v", d.upstream)
	}
}

// A name base resolves through the pure-Go resolver (localhost from the hosts file).
func TestWireLocalhostName(t *testing.T) {
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"ok":1}`))
	}))
	defer hs.Close()
	port := hs.URL[strings.LastIndexByte(hs.URL, ':')+1:]
	cfg, err := Wire("http://localhost:"+port, func() string { return testKey })
	if err != nil {
		t.Fatal(err)
	}
	if b, err := cfg.Upstream.JSON(context.Background(), "/x"); err != nil || string(b) != `{"ok":1}` {
		t.Fatalf("%q %v", b, err)
	}
}
