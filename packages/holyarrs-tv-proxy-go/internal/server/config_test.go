package server

import (
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Slice 1: New refuses an incomplete Config; the http.Server is frozen; the ErrorLog is
// sanitised; accepted connections are capped.

func TestNewRefusesIncompleteConfig(t *testing.T) {
	r := &rig{t: t, up: newUp(t), mp4: &opener{}, segs: &opener{}, log: &logs{}}
	r.key.Store(testKey)
	edits := map[string]func(*Config){
		"upstream":  func(c *Config) { c.Upstream = nil },
		"media":     func(c *Config) { c.Media = nil },
		"segments":  func(c *Config) { c.Segments = nil },
		"key":       func(c *Config) { c.Key = nil },
		"log":       func(c *Config) { c.Log = nil },
		"wall":      func(c *Config) { c.Clock.Wall = nil },
		"mono":      func(c *Config) { c.Clock.Mono = nil },
		"afterfunc": func(c *Config) { c.Clock.AfterFunc = nil },
		"rand":      func(c *Config) { c.Rand = failReader{} },
		"negative":  func(c *Config) { c.Timeouts.Idle = -time.Second },
	}
	for name, edit := range edits {
		cfg := testConfig(t, r)
		edit(&cfg)
		s, err := New(cfg)
		if !errors.Is(err, ErrConfig) || s != nil {
			t.Errorf("%s: New = %v, %v; want nil, ErrConfig", name, s, err)
		}
	}
	s, err := New(testConfig(t, r))
	if err != nil || s == nil {
		t.Fatalf("complete config: %v", err)
	}
	s.Close()
}

type failReader struct{}

func (failReader) Read([]byte) (int, error) { return 0, errors.New("entropy " + secret) }

func TestFrozenHTTPServer(t *testing.T) {
	r := &rig{t: t, up: newUp(t), mp4: &opener{}, segs: &opener{}, log: &logs{}}
	r.key.Store(testKey)
	s, err := New(testConfig(t, r))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	hs := s.hs
	if hs == nil {
		t.Fatal("no http.Server")
	}
	if hs.Protocols == nil || !hs.Protocols.HTTP1() || hs.Protocols.HTTP2() || hs.Protocols.UnencryptedHTTP2() {
		t.Errorf("protocols %v, want HTTP/1 only", hs.Protocols)
	}
	if !hs.DisableGeneralOptionsHandler {
		t.Error("general OPTIONS handler enabled")
	}
	if hs.ReadHeaderTimeout != 10*time.Second || hs.IdleTimeout != 10*time.Second {
		t.Errorf("read header %v idle %v", hs.ReadHeaderTimeout, hs.IdleTimeout)
	}
	if hs.ReadTimeout != 0 || hs.WriteTimeout != 0 {
		t.Errorf("read %v write %v: both must be 0 (streams set their own deadlines)", hs.ReadTimeout, hs.WriteTimeout)
	}
	if hs.MaxHeaderBytes != MaxHeaderBytes || MaxHeaderBytes != 64<<10 || MaxConns != 64 || PreviewBodyCap != 64<<10 {
		t.Errorf("max header bytes %d", hs.MaxHeaderBytes)
	}
	if hs.ErrorLog == nil || hs.Handler != s || hs.TLSNextProto == nil || len(hs.TLSNextProto) != 0 {
		t.Errorf("error log %v handler %v tlsnextproto %v", hs.ErrorLog, hs.Handler, hs.TLSNextProto)
	}
	if hs.ConnState != nil || hs.BaseContext != nil {
		t.Error("unexpected hooks")
	}
	// Shortened timeouts are taken as given.
	cfg := testConfig(t, r)
	cfg.Timeouts = Timeouts{ReadHeader: time.Second, Idle: 2 * time.Second}
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if s2.hs.ReadHeaderTimeout != time.Second || s2.hs.IdleTimeout != 2*time.Second {
		t.Errorf("shortened: %v %v", s2.hs.ReadHeaderTimeout, s2.hs.IdleTimeout)
	}
}

func TestTimeoutDefaults(t *testing.T) {
	got := Timeouts{}.withDefaults()
	want := Timeouts{ReadHeader: 10 * time.Second, Idle: 10 * time.Second, ReplyWrite: 10 * time.Second,
		MediaWrite: 20 * time.Second, Drain: 9 * time.Second, ResolveV2: 3500 * time.Millisecond,
		Manifest: 2 * time.Second}
	if got != want {
		t.Fatalf("defaults %+v, want %+v", got, want)
	}
	if k := (Timeouts{Idle: time.Second}).withDefaults(); k.Idle != time.Second || k.ReadHeader != 10*time.Second {
		t.Fatalf("partial %+v", k)
	}
}

func TestErrorLogSanitised(t *testing.T) {
	l := &logs{}
	w := sanitiser{l.log}
	for _, line := range []string{
		"http: Accept error: accept tcp 127.0.0.1:8790: " + secret + "; retrying in 5ms\n",
		"http: TLS handshake error from 127.0.0.1:5555: " + secret + "\n",
		"http: superfluous response.WriteHeader call from " + secret + "\n",
		"http: panic serving 10.0.0.2:4000: " + secret + "\n",
		"",
	} {
		n, err := w.Write([]byte(line))
		if err != nil || n != len(line) {
			t.Fatalf("Write = %d, %v", n, err)
		}
	}
	want := []string{"WARNING accept error", "WARNING connection error", "WARNING connection error", "WARNING connection error"}
	if got := l.all(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("logs %q, want %q", got, want)
	}
	checkLogs(t, l.all())
}

func TestConnectionCap(t *testing.T) {
	inner, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := newLimitListener(inner, 2)
	defer l.Close()
	var accepted atomic.Int32
	conns := make(chan net.Conn, 4)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			conns <- c
		}
	}()
	for i := 0; i < 3; i++ {
		c, err := net.Dial("tcp4", inner.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	}
	first := <-conns
	<-conns
	time.Sleep(100 * time.Millisecond)
	if n := accepted.Load(); n != 2 {
		t.Fatalf("accepted %d with a cap of 2", n)
	}
	first.Close()
	first.Close() // a second Close must not free a second slot
	select {
	case <-conns:
	case <-time.After(2 * time.Second):
		t.Fatal("closing a connection did not free its slot")
	}
	time.Sleep(50 * time.Millisecond)
	if n := accepted.Load(); n != 3 {
		t.Fatalf("accepted %d after one close", n)
	}
	if l.Addr().String() != inner.Addr().String() {
		t.Fatal("Addr not passed through")
	}
}

// Closing the limit listener ends a blocked Accept even when every slot is taken.
func TestConnectionCapCloseUnblocks(t *testing.T) {
	inner, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := newLimitListener(inner, 1)
	c, err := net.Dial("tcp4", inner.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	held, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	done := make(chan error, 1)
	go func() { _, err := l.Accept(); done <- err }()
	time.Sleep(50 * time.Millisecond)
	l.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Accept after Close returned a connection")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Accept still blocked after Close")
	}
}
