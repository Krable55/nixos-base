package transport

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The tests in this file drive HLSOrigin over real loopback TCP (and TLS). The injected Dial
// records the host:port it is asked for and connects to the test listener instead.

const (
	oKey  = "hak_SENTINELKEYabcdefghijklmnopqrstuvwxyz0123456"
	oPath = "/api/v1/trailer/stream/SENTINELTOK/seg/3.m4s"
)

// oServer is one loopback origin. handle sees the raw request head and the live connection.
type oServer struct {
	t      testing.TB
	ln     net.Listener
	cert   *tls.Certificate
	handle func(c net.Conn, request string)
	mu     sync.Mutex
	reqs   []string
	conns  []net.Conn
	closed chan struct{} // one value per connection whose client side hung up (seen by readers)
	minTLS uint16
	maxTLS uint16
	raw    func(net.Conn) // when set, replaces TLS, request reading and handle
	wg     sync.WaitGroup
}

func newOServer(t testing.TB, cert *tls.Certificate, handle func(c net.Conn, request string), edit ...func(*oServer)) *oServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &oServer{t: t, ln: ln, cert: cert, handle: handle, closed: make(chan struct{}, 64)}
	for _, e := range edit { // before the accept loop starts: fields are read-only afterwards
		e(s)
	}
	s.wg.Add(1)
	go s.accept()
	t.Cleanup(s.stop)
	return s
}

func (s *oServer) accept() {
	defer s.wg.Done()
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns = append(s.conns, c)
		s.mu.Unlock()
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer c.Close()
			if s.raw != nil {
				s.raw(c)
				return
			}
			conn := c
			if s.cert != nil {
				tc := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{*s.cert}, NextProtos: []string{"h2", "http/1.1"},
					MinVersion: s.minTLS, MaxVersion: s.maxTLS})
				if tc.Handshake() != nil {
					return
				}
				conn = tc
			}
			br := bufio.NewReader(conn)
			var head strings.Builder
			for {
				line, err := br.ReadString('\n')
				head.WriteString(line)
				if err != nil {
					return
				}
				if line == "\r\n" {
					break
				}
			}
			s.mu.Lock()
			s.reqs = append(s.reqs, head.String())
			s.mu.Unlock()
			s.handle(conn, head.String())
		}()
	}
}

func (s *oServer) stop() {
	s.ln.Close()
	s.mu.Lock()
	for _, c := range s.conns {
		c.Close()
	}
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *oServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

// waitHangup blocks until the client end of c is closed (a read returns an error).
func waitHangup(c net.Conn) {
	io.Copy(io.Discard, c)
}

// oDial records each hostport and connects to target.
type oDial struct {
	target string
	mu     sync.Mutex
	asked  []string
	calls  atomic.Int32
	hook   func(ctx context.Context) (net.Conn, error) // optional replacement
}

func (d *oDial) dial(ctx context.Context, network, hostport string) (net.Conn, error) {
	d.calls.Add(1)
	d.mu.Lock()
	d.asked = append(d.asked, network+" "+hostport)
	d.mu.Unlock()
	if d.hook != nil {
		return d.hook(ctx)
	}
	var nd net.Dialer
	return nd.DialContext(ctx, "tcp", d.target)
}

func (d *oDial) list() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.asked...)
}

func fixedKey(k string) func() string { return func() string { return k } }

// mustOrigin builds an origin on base whose dials land on srv.
func mustOrigin(t testing.TB, base string, srv *oServer, edit ...func(*HLSOriginConfig)) (*HLSOrigin, *oDial) {
	t.Helper()
	d := &oDial{}
	if srv != nil {
		d.target = srv.ln.Addr().String()
	}
	cfg := HLSOriginConfig{BaseURL: base, Key: fixedKey(oKey), Dial: d.dial}
	for _, e := range edit {
		e(&cfg)
	}
	o, err := NewHLSOrigin(cfg)
	if err != nil {
		t.Fatalf("NewHLSOrigin: %v", err)
	}
	return o, d
}

func reply(raw string) func(net.Conn, string) {
	return func(c net.Conn, _ string) { io.WriteString(c, raw) }
}

func readAll(t testing.TB, r *Response) string {
	t.Helper()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return string(b)
}

// --- slice 1: configuration ---

func TestHLSOriginRefusesUnusableBaseURLsWithoutEchoingThem(t *testing.T) {
	bad := []string{
		"", "SENTINEL", "ftp://SENTINEL.test/", "http//SENTINEL.test", "http:/SENTINEL.test", "http://",
		"http:///SENTINEL", "http://user:SENTINEL@origin.test/", "http://SENTINEL@origin.test/",
		"http://origin.test/SENTINEL?q", "http://origin.test/?", "http://origin.test/#SENTINEL",
		"http://origin.test:0/", "http://origin.test:65536/", "http://origin.test:99999999999999999999/",
		"http://origin.test:SENTINEL/", "http://origin.test:/", "http://origin.test:+80/",
		"http://SENTINEL origin.test/", "http://origin.test/a b", "http://origin.test/\x7f",
		"http://origin.test/\x00", "http://origin.test/é", "http://origin.test\\SENTINEL",
		"http://origin.test/a\\b", "http://origin.test/../SENTINEL", "http://origin.test/a/../b",
		"http://origin.test/a/./b", "http://origin.test/.", "http://origin.test//SENTINEL",
		"http://origin.test/a//b", "http://origin.test/%2e%2e/SENTINEL", "http://origin.test/a%2Fb",
		"http://[fe80::1%25en0]/", "http://[SENTINEL]/", "http://[::1/", "http://::1/", "http://[127.0.0.1]/",
		"http://orig_in.test%00/", "http://origin.test:80:80/", "http://" + strings.Repeat("a", 254) + "/",
		"http://origin..test/", "http://.origin.test/", "http://-origin.test/",
		"http://origin.test/" + strings.Repeat("a", 2049),
	}
	for _, base := range bad {
		o, err := NewHLSOrigin(HLSOriginConfig{BaseURL: base, Key: fixedKey(oKey), Dial: (&oDial{}).dial})
		if o != nil || !errors.Is(err, ErrDestination) {
			t.Errorf("%q: got %v, %v; want ErrDestination", base, o, err)
			continue
		}
		if err.Error() != "destination" || strings.Contains(err.Error(), "SENTINEL") {
			t.Errorf("%q: error text %q", base, err.Error())
		}
	}
}

func TestHLSOriginNeedsAKeyReaderAndADialer(t *testing.T) {
	d := &oDial{}
	for name, cfg := range map[string]HLSOriginConfig{
		"no key":  {BaseURL: "http://origin.test", Dial: d.dial},
		"no dial": {BaseURL: "http://origin.test", Key: fixedKey(oKey)},
		"neither": {BaseURL: "http://origin.test"},
	} {
		o, err := NewHLSOrigin(cfg)
		if o != nil || err == nil || err.Error() != "config" {
			t.Errorf("%s: got %v, %v; want config refusal", name, o, err)
		}
	}
}

func TestHLSOriginAcceptsUsableBaseURLs(t *testing.T) {
	good := []string{
		"http://origin.test", "http://origin.test/", "HTTP://Origin.Test:8080", "https://origin.test:8443/base/",
		"http://127.0.0.1:8096", "http://[::1]:9000/x", "https://[2001:db8::1]/", "http://origin.test:00080/a/b",
		"http://a-b_c.origin.test/x.y~z/", "http://origin.test///",
	}
	for _, base := range good {
		if _, err := NewHLSOrigin(HLSOriginConfig{BaseURL: base, Key: fixedKey(oKey), Dial: (&oDial{}).dial}); err != nil {
			t.Errorf("%q: %v", base, err)
		}
	}
}

var _ = time.Second

// --- slice 2: the request ---

func TestHLSOriginSendsExactlyPythonsFiveHeaders(t *testing.T) {
	srv := newOServer(t, nil, reply("HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok"))
	o, d := mustOrigin(t, "http://Origin.Test:8080/holy/arrs/", srv)
	for _, rng := range []string{"bytes=0-", ""} {
		resp, err := o.Open(context.Background(), oPath, rng)
		if err != nil {
			t.Fatalf("range %q: %v", rng, err)
		}
		if got := readAll(t, resp); got != "ok" || resp.Status != 200 || resp.ContentLength != 2 {
			t.Fatalf("answer %d %d %q", resp.Status, resp.ContentLength, got)
		}
		resp.Body.Close()
	}
	want := []string{
		"GET /holy/arrs" + oPath + " HTTP/1.1\r\nHost: origin.test:8080\r\nX-Api-Key: " + oKey +
			"\r\nRange: bytes=0-\r\nAccept-Encoding: identity\r\nUser-Agent: holyarrs-tv-proxy/1\r\n\r\n",
		"GET /holy/arrs" + oPath + " HTTP/1.1\r\nHost: origin.test:8080\r\nX-Api-Key: " + oKey +
			"\r\nAccept-Encoding: identity\r\nUser-Agent: holyarrs-tv-proxy/1\r\n\r\n",
	}
	got := srv.requests()
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("requests:\n%q\nwant\n%q", got, want)
	}
	if asked := d.list(); len(asked) != 2 || asked[0] != "tcp origin.test:8080" || asked[1] != asked[0] {
		t.Fatalf("dialled %q", asked)
	}
}

func TestHLSOriginHostHeaderAndDialTargetFollowPython(t *testing.T) {
	cases := []struct{ base, host, dial, target string }{
		{"http://origin.test", "origin.test", "tcp origin.test:80", "/x"},
		{"http://origin.test:80/", "origin.test", "tcp origin.test:80", "/x"},
		{"http://origin.test:00080/b", "origin.test", "tcp origin.test:80", "/b/x"},
		{"http://origin.test:443", "origin.test:443", "tcp origin.test:443", "/x"},
		{"http://192.168.50.36:8096", "192.168.50.36:8096", "tcp 192.168.50.36:8096", "/x"},
		{"http://[::1]:9000", "[::1]:9000", "tcp [::1]:9000", "/x"},
		{"http://[0:0::1]///", "[::1]", "tcp [::1]:80", "/x"},
	}
	for _, c := range cases {
		srv := newOServer(t, nil, reply("HTTP/1.1 204 No Content\r\n\r\n"))
		o, d := mustOrigin(t, c.base, srv)
		resp, err := o.Open(context.Background(), "/x", "")
		if err != nil {
			t.Fatalf("%s: %v", c.base, err)
		}
		resp.Body.Close()
		reqs := srv.requests()
		if len(reqs) != 1 || !strings.HasPrefix(reqs[0], "GET "+c.target+" HTTP/1.1\r\nHost: "+c.host+"\r\n") {
			t.Errorf("%s: request %q", c.base, reqs)
		}
		if asked := d.list(); len(asked) != 1 || asked[0] != c.dial {
			t.Errorf("%s: dialled %q", c.base, asked)
		}
	}
}

func TestHLSOriginReadsTheKeyOnEveryOpen(t *testing.T) {
	srv := newOServer(t, nil, reply("HTTP/1.1 204 No Content\r\n\r\n"))
	var n atomic.Int32
	o, _ := mustOrigin(t, "http://origin.test", srv, func(c *HLSOriginConfig) {
		c.Key = func() string { return "hak_" + strings.Repeat(string(rune('A'+n.Add(1))), 3) }
	})
	for i := 0; i < 2; i++ {
		resp, err := o.Open(context.Background(), "/x", "")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	reqs := srv.requests()
	if len(reqs) != 2 || !strings.Contains(reqs[0], "X-Api-Key: hak_BBB\r\n") || !strings.Contains(reqs[1], "X-Api-Key: hak_CCC\r\n") {
		t.Fatalf("keys not re-read: %q", reqs)
	}
}

// refusedBeforeDial asserts err is want, its text is fixed, and nothing was dialled.
func refusedBeforeDial(t *testing.T, label string, d *oDial, err error, want *Error) {
	t.Helper()
	if !errors.Is(err, want) || err.Error() != want.reason {
		t.Errorf("%s: err %v, want %v", label, err, want)
	}
	if n := d.calls.Load(); n != 0 {
		t.Errorf("%s: %d dials", label, n)
	}
}

func TestHLSOriginWithoutAKeyNeverDials(t *testing.T) {
	o, d := mustOrigin(t, "http://origin.test", nil, func(c *HLSOriginConfig) { c.Key = fixedKey("") })
	resp, err := o.Open(context.Background(), oPath, "")
	if resp != nil {
		t.Fatal("response without key")
	}
	refusedBeforeDial(t, "no key", d, err, ErrNoKey)
}

func TestHLSOriginRefusesUnsafeKeysPathsAndRangesBeforeDialling(t *testing.T) {
	keys := []string{"hak_a\r\nX-Evil: 1", "hak_a\n", "hak_a\r", "hak a", "hak_\x00", "hak_\x7f", "hak_é", "hak_\t",
		strings.Repeat("k", 257)}
	paths := []string{"", "x", "/", "//a", "/a//b", "/a/", "/a/../b", "/..", "/.", "/./a", "/a/.", "/a b", "/a?b", "/a#b",
		"/a\\b", "/a%2e", "/a%2F..", "/a\r\nX-Evil: 1", "/é", "/a\x00", "/a\x7f", "/a@b", "/a:b", "/a;b",
		"/" + strings.Repeat("a", 2048), "http://evil.test/x", "/a\tb"}
	ranges := []string{"bytes=0-\r\nX-Evil: 1", "bytes=0-\n", "bytes=\x00", "bytes=\x7f", "bytes=é", strings.Repeat("a", 101)}
	for _, k := range keys {
		o, d := mustOrigin(t, "http://origin.test", nil, func(c *HLSOriginConfig) { c.Key = fixedKey(k) })
		_, err := o.Open(context.Background(), "/x", "")
		refusedBeforeDial(t, "key "+k, d, err, ErrRequest)
	}
	for _, p := range paths {
		o, d := mustOrigin(t, "http://origin.test/base", nil)
		_, err := o.Open(context.Background(), p, "")
		refusedBeforeDial(t, "path "+p, d, err, ErrRequest)
	}
	for _, r := range ranges {
		o, d := mustOrigin(t, "http://origin.test", nil)
		_, err := o.Open(context.Background(), "/x", r)
		refusedBeforeDial(t, "range "+r, d, err, ErrRequest)
	}
}

// --- slice 3: head as sent, body ownership ---

func openOnce(t *testing.T, handle func(net.Conn, string)) (*Response, error, *oServer) {
	t.Helper()
	srv := newOServer(t, nil, handle)
	o, _ := mustOrigin(t, "http://origin.test", srv)
	resp, err := o.Open(context.Background(), oPath, "")
	return resp, err, srv
}

func TestHLSOriginKeepsEveryHeaderAsSent(t *testing.T) {
	resp, err, _ := openOnce(t, reply("HTTP/1.1 206 Partial\r\nContent-Type: video/mp4\r\nX-A: 1\r\nx-a: 2\r\n"+
		"Content-Range: bytes 0-2/9\r\nContent-Length: 3\r\n\r\nabcEXTRA"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if got := resp.Header["X-A"]; len(got) != 2 || got[0] != "1" || got[1] != "2" {
		t.Fatalf("duplicates %q", got)
	}
	if resp.Status != 206 || resp.ContentLength != 3 || resp.Chunked || resp.Redirects != 0 ||
		resp.Header["Content-Range"][0] != "bytes 0-2/9" {
		t.Fatalf("head %+v", resp)
	}
	if got := readAll(t, resp); got != "abc" {
		t.Fatalf("body %q: bytes past Content-Length leaked", got)
	}
}

func TestHLSOriginFramingIsObservable(t *testing.T) {
	resp, err, _ := openOnce(t, reply("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n3\r\nabc\r\n0\r\n\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !resp.Chunked || resp.ContentLength != -1 || resp.Header["Transfer-Encoding"][0] != "chunked" {
		t.Fatalf("chunked head %+v", resp)
	}
	if got := readAll(t, resp); got != "abc" {
		t.Fatalf("chunked body %q", got)
	}
	resp.Body.Close()

	resp, err, _ = openOnce(t, reply("HTTP/1.1 200 OK\r\nContent-Length: 4\r\nTransfer-Encoding: chunked\r\n\r\n2\r\nok\r\n0\r\n\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !resp.Chunked || len(resp.Header["Content-Length"]) != 1 {
		t.Fatalf("length plus chunked must stay observable as both: %+v", resp)
	}
	resp.Body.Close()

	resp, err, _ = openOnce(t, reply("HTTP/1.1 200 OK\r\nContent-Type: video/mp2t\r\n\r\nuntil-eof"))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Chunked || resp.ContentLength != -1 {
		t.Fatalf("close-delimited head %+v", resp)
	}
	if got := readAll(t, resp); got != "until-eof" {
		t.Fatalf("close-delimited body %q", got)
	}
	resp.Body.Close()
}

func TestHLSOriginRefusesMalformedAndSmuggledHeadsAndHangsUp(t *testing.T) {
	heads := map[string]string{
		"garbage":           "SENTINEL garbage\r\n\r\n",
		"http/0.9":          "SENTINEL",
		"interim":           "HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n",
		"space in name":     "HTTP/1.1 200 OK\r\nBad Name: x\r\n\r\n",
		"colon-less":        "HTTP/1.1 200 OK\r\nSENTINEL\r\n\r\n",
		"two lengths":       "HTTP/1.1 200 OK\r\nContent-Length: 1\r\nContent-Length: 2\r\n\r\nab",
		"bad length":        "HTTP/1.1 200 OK\r\nContent-Length: -1\r\n\r\n",
		"length list":       "HTTP/1.1 200 OK\r\nContent-Length: 1, 2\r\n\r\nab",
		"te list":           "HTTP/1.1 200 OK\r\nTransfer-Encoding: gzip, chunked\r\n\r\n0\r\n\r\n",
		"te unknown":        "HTTP/1.1 200 OK\r\nTransfer-Encoding: SENTINEL\r\n\r\n",
		"nul in value":      "HTTP/1.1 200 OK\r\nX-A: a\x00b\r\n\r\n",
		"bare cr":           "HTTP/1.1 200 OK\r\nX-A: a\rContent-Length: 0\r\n\r\n",
		"status 99":         "HTTP/1.1 099 X\r\n\r\n",
		"version 2":         "HTTP/2.0 200 OK\r\n\r\n",
		"too long":          "HTTP/1.1 200 OK\r\nX-A: " + strings.Repeat("a", 70<<10) + "\r\n\r\n",
		"too many":          "HTTP/1.1 200 OK\r\n" + strings.Repeat("X-A: a\r\n", 102) + "\r\n",
		"hangup before end": "HTTP/1.1 200 OK\r\nContent-Length: 1\r\n",
		"silence then eof":  "",
	}
	for name, raw := range heads {
		hung := make(chan struct{})
		resp, err, _ := openOnce(t, func(c net.Conn, _ string) {
			io.WriteString(c, raw)
			if name == "hangup before end" || name == "silence then eof" || name == "http/0.9" {
				close(hung)
				return
			}
			waitHangup(c)
			close(hung)
		})
		if resp != nil || !errors.Is(err, ErrResponse) || err.Error() != "response" {
			t.Errorf("%s: got %v, %v; want ErrResponse", name, resp, err)
		}
		select {
		case <-hung:
		case <-time.After(2 * time.Second):
			t.Errorf("%s: connection left open after a refused answer", name)
		}
	}
}

func TestHLSOriginBodyHonoursAnIdleReadDeadline(t *testing.T) {
	resp, err, _ := openOnce(t, func(c net.Conn, _ string) {
		io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 10\r\n\r\nab")
		waitHangup(c)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 2)
	if _, err := io.ReadFull(resp.Body, buf); err != nil {
		t.Fatal(err)
	}
	resp.Body.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	start := time.Now()
	_, err = resp.Body.Read(buf)
	if !errors.Is(err, ErrTimeout) || time.Since(start) > time.Second {
		t.Fatalf("idle read: %v after %v", err, time.Since(start))
	}
}

func TestHLSOriginCloseHangsUpWithoutDraining(t *testing.T) {
	hung := make(chan struct{})
	resp, err, _ := openOnce(t, func(c net.Conn, _ string) {
		io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 1000000000\r\n\r\n")
		chunk := make([]byte, 32<<10)
		for {
			if _, err := c.Write(chunk); err != nil {
				close(hung)
				return
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	resp.Body.Close()
	if time.Since(start) > 100*time.Millisecond {
		t.Fatalf("Close took %v: it drained", time.Since(start))
	}
	select {
	case <-hung:
	case <-time.After(2 * time.Second):
		t.Fatal("origin still writing after Close")
	}
	if _, err := resp.Body.Read(make([]byte, 1)); !errors.Is(err, ErrRead) {
		t.Fatalf("read after close: %v", err)
	}
}

func TestHLSOriginCallerContextEndsTheBody(t *testing.T) {
	for _, mode := range []string{"cancel", "deadline"} {
		hung := make(chan struct{})
		srv := newOServer(t, nil, func(c net.Conn, _ string) {
			io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 10\r\n\r\n")
			waitHangup(c)
			close(hung)
		})
		o, _ := mustOrigin(t, "http://origin.test", srv)
		var ctx context.Context
		var cancel context.CancelFunc
		if mode == "cancel" {
			ctx, cancel = context.WithCancel(context.Background())
		} else {
			ctx, cancel = context.WithTimeout(context.Background(), 300*time.Millisecond)
		}
		resp, err := o.Open(ctx, oPath, "")
		if err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
		if mode == "cancel" {
			time.AfterFunc(50*time.Millisecond, cancel)
		}
		start := time.Now()
		_, err = resp.Body.Read(make([]byte, 1))
		want := ErrCanceled
		if !errors.Is(err, want) || time.Since(start) > 2*time.Second {
			t.Errorf("%s: read %v after %v", mode, err, time.Since(start))
		}
		select {
		case <-hung:
		case <-time.After(2 * time.Second):
			t.Errorf("%s: connection not closed when the caller's context ended", mode)
		}
		resp.Body.Close()
		cancel()
	}
}

// --- slice 4: TLS ---

func tlsServer(t *testing.T, ca *pki, name string, edit func(*oServer)) (*oServer, chan tls.ConnectionState) {
	t.Helper()
	cert := ca.leaf(t, name)
	states := make(chan tls.ConnectionState, 4)
	var edits []func(*oServer)
	if edit != nil {
		edits = append(edits, edit)
	}
	srv := newOServer(t, &cert, func(c net.Conn, _ string) {
		states <- c.(*tls.Conn).ConnectionState()
		io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
	}, edits...)
	return srv, states
}

func TestHLSOriginVerifiesTLSForTheConfiguredHostOnly(t *testing.T) {
	ca := newPKI(t)
	srv, states := tlsServer(t, ca, "origin.test", nil)
	o, d := mustOrigin(t, "https://Origin.test/base", srv, func(c *HLSOriginConfig) {
		c.TLS = &tls.Config{RootCAs: ca.pool, ServerName: "SENTINEL.evil.test", NextProtos: []string{"h2"}, MinVersion: tls.VersionTLS10}
	})
	resp, err := o.Open(context.Background(), oPath, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, resp); got != "ok" {
		t.Fatalf("body %q", got)
	}
	resp.Body.Close()
	st := <-states
	if st.ServerName != "origin.test" || st.NegotiatedProtocol != "http/1.1" || st.Version < tls.VersionTLS12 {
		t.Fatalf("sni %q alpn %q version %x", st.ServerName, st.NegotiatedProtocol, st.Version)
	}
	if asked := d.list(); len(asked) != 1 || asked[0] != "tcp origin.test:443" {
		t.Fatalf("dialled %q", asked)
	}
	if reqs := srv.requests(); len(reqs) != 1 || !strings.HasPrefix(reqs[0], "GET /base"+oPath+" HTTP/1.1\r\nHost: origin.test\r\n") {
		t.Fatalf("request %q", reqs)
	}
}

func TestHLSOriginRefusesBadTLSBeforeSendingAnything(t *testing.T) {
	ca, other := newPKI(t), newPKI(t)
	cases := map[string]struct {
		name string
		cfg  *tls.Config
		edit func(*oServer)
	}{
		"wrong name":   {"SENTINEL.evil.test", &tls.Config{RootCAs: ca.pool}, nil},
		"untrusted":    {"origin.test", &tls.Config{RootCAs: other.pool}, nil},
		"skip ignored": {"origin.test", &tls.Config{RootCAs: other.pool, InsecureSkipVerify: true}, nil},
		"system roots": {"origin.test", nil, nil},
		"tls 1.1":      {"origin.test", &tls.Config{RootCAs: ca.pool, MinVersion: tls.VersionTLS10}, func(s *oServer) { s.minTLS, s.maxTLS = tls.VersionTLS10, tls.VersionTLS11 }},
	}
	for label, c := range cases {
		srv, _ := tlsServer(t, ca, c.name, c.edit)
		o, _ := mustOrigin(t, "https://origin.test:8443", srv, func(cfg *HLSOriginConfig) { cfg.TLS = c.cfg })
		resp, err := o.Open(context.Background(), oPath, "")
		if resp != nil || !errors.Is(err, ErrTLS) || err.Error() != "tls" {
			t.Errorf("%s: got %v, %v; want ErrTLS", label, resp, err)
		}
		if reqs := srv.requests(); len(reqs) != 0 {
			t.Errorf("%s: request sent over unverified TLS: %q", label, reqs)
		}
	}
}

func TestHLSOriginOverPlainHTTPNeverStartsTLS(t *testing.T) {
	srv := newOServer(t, nil, func(c net.Conn, req string) { io.WriteString(c, "HTTP/1.1 204 No Content\r\n\r\n") })
	o, _ := mustOrigin(t, "http://origin.test:443", srv, func(c *HLSOriginConfig) { c.TLS = &tls.Config{} })
	resp, err := o.Open(context.Background(), oPath, "")
	if err != nil {
		t.Fatalf("plain http with a TLS config: %v", err)
	}
	resp.Body.Close()
}

// --- slice 5: setup deadline, cancellation, redirects ---

func TestHLSOriginReturnsRedirectsWithoutFollowingThem(t *testing.T) {
	for _, code := range []int{301, 302, 303, 307, 308} {
		srv := newOServer(t, nil, reply("HTTP/1.1 "+itoa(code)+" X\r\nLocation: http://evil.test/SENTINEL\r\nContent-Length: 0\r\n\r\n"))
		o, d := mustOrigin(t, "http://origin.test", srv)
		resp, err := o.Open(context.Background(), oPath, "bytes=0-")
		if err != nil {
			t.Fatalf("%d: %v", code, err)
		}
		if resp.Status != code || resp.Redirects != 0 || resp.Header["Location"][0] != "http://evil.test/SENTINEL" {
			t.Errorf("%d: %+v", code, resp)
		}
		resp.Body.Close()
		if d.calls.Load() != 1 || len(srv.requests()) != 1 {
			t.Errorf("%d: %d dials, %d requests: a redirect was followed", code, d.calls.Load(), len(srv.requests()))
		}
	}
}

func TestHLSOriginDialFailuresAreFixedReasons(t *testing.T) {
	for name, hook := range map[string]func(context.Context) (net.Conn, error){
		"error": func(context.Context) (net.Conn, error) {
			return nil, errors.New("SENTINEL dial tcp 192.168.50.36:8096: connect: connection refused")
		},
		"nothing": func(context.Context) (net.Conn, error) { return nil, nil },
	} {
		o, d := mustOrigin(t, "http://origin.test", nil)
		d.hook = hook
		resp, err := o.Open(context.Background(), oPath, "")
		if resp != nil || !errors.Is(err, ErrDial) || err.Error() != "dial" {
			t.Errorf("%s: %v, %v", name, resp, err)
		}
	}
}

func TestHLSOriginDefaultSetupIsPythons(t *testing.T) {
	o, _ := mustOrigin(t, "http://origin.test", nil)
	if o.state().setup != SetupTimeout || SetupTimeout != 5*time.Second {
		t.Fatalf("setup %v", o.state().setup)
	}
}

func fastOrigin(t *testing.T, base string, srv *oServer, setup time.Duration) (*HLSOrigin, *oDial) {
	return mustOrigin(t, base, srv, func(c *HLSOriginConfig) { c.Setup = setup })
}

func TestHLSOriginADialerThatIgnoresItsContextCannotHoldOpen(t *testing.T) {
	before := runtime.NumGoroutine()
	release := make(chan struct{})
	lateClosed := make(chan struct{})
	o, d := fastOrigin(t, "http://origin.test", nil, 100*time.Millisecond)
	d.hook = func(context.Context) (net.Conn, error) {
		<-release
		a, b := net.Pipe()
		go func() { waitHangup(b); close(lateClosed) }()
		return a, nil
	}
	var err error
	elapsed := within(t, time.Second, func() { _, err = o.Open(context.Background(), oPath, "") })
	if !errors.Is(err, ErrTimeout) || !errors.Is(err, context.DeadlineExceeded) || elapsed < 90*time.Millisecond {
		t.Fatalf("err %v after %v", err, elapsed)
	}
	close(release)
	select {
	case <-lateClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("a connection dialled after the deadline was not closed")
	}
	settled(t, before)
}

func TestHLSOriginEverySetupPhaseIsBoundedByOneDeadline(t *testing.T) {
	ca := newPKI(t)
	phases := map[string]struct {
		base   string
		handle func(net.Conn, string)
		raw    func(net.Conn) // replaces the whole server side (for a TLS stall)
	}{
		"head silent": {base: "http://origin.test", handle: func(c net.Conn, _ string) { waitHangup(c) }},
		"head trickle": {base: "http://origin.test", handle: func(c net.Conn, _ string) {
			io.WriteString(c, "HTTP/1.1 200 OK\r\n")
			for i := 0; i < 40; i++ {
				if _, err := io.WriteString(c, "X-A: a\r\n"); err != nil {
					return
				}
				time.Sleep(30 * time.Millisecond)
			}
		}},
		"tls stall": {base: "https://origin.test", raw: func(c net.Conn) { waitHangup(c) }},
	}
	for name, p := range phases {
		raw := p.raw
		srv := newOServer(t, nil, p.handle, func(s *oServer) { s.raw = raw })
		o, _ := mustOrigin(t, p.base, srv, func(c *HLSOriginConfig) {
			c.Setup = 150 * time.Millisecond
			c.TLS = &tls.Config{RootCAs: ca.pool}
		})
		var err error
		elapsed := within(t, 2*time.Second, func() { _, err = o.Open(context.Background(), oPath, "") })
		if !errors.Is(err, ErrTimeout) || err.Error() != "timeout" || elapsed < 140*time.Millisecond {
			t.Errorf("%s: err %v after %v", name, err, elapsed)
		}
	}
}

func TestHLSOriginACancelledCallerEndsSetupAsCancelled(t *testing.T) {
	hung := make(chan struct{})
	srv := newOServer(t, nil, func(c net.Conn, _ string) { waitHangup(c); close(hung) })
	o, _ := mustOrigin(t, "http://origin.test", srv)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	var err error
	within(t, time.Second, func() { _, err = o.Open(ctx, oPath, "") })
	if !errors.Is(err, ErrCanceled) || !errors.Is(err, context.Canceled) || err.Error() != "canceled" {
		t.Fatalf("err %v", err)
	}
	select {
	case <-hung:
	case <-time.After(2 * time.Second):
		t.Fatal("connection kept after cancellation")
	}
}

func TestHLSOriginACallerDeadlineBeforeSetupIsCancelled(t *testing.T) {
	srv := newOServer(t, nil, func(c net.Conn, _ string) { waitHangup(c) })
	o, _ := mustOrigin(t, "http://origin.test", srv)
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	_, err := o.Open(ctx, oPath, "")
	if !errors.Is(err, ErrCanceled) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v", err)
	}
}

func TestHLSOriginADeadContextNeverDials(t *testing.T) {
	o, d := mustOrigin(t, "http://origin.test", nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := o.Open(ctx, oPath, "")
	if !errors.Is(err, ErrCanceled) || d.calls.Load() != 0 {
		t.Fatalf("err %v, %d dials", err, d.calls.Load())
	}
}

func TestHLSOriginSetupDeadlineDoesNotLimitTheBody(t *testing.T) {
	srv := newOServer(t, nil, func(c net.Conn, _ string) {
		io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 4\r\n\r\nab")
		time.Sleep(300 * time.Millisecond)
		io.WriteString(c, "cd")
	})
	o, _ := fastOrigin(t, "http://origin.test", srv, 100*time.Millisecond)
	resp, err := o.Open(context.Background(), oPath, "")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if got := readAll(t, resp); got != "abcd" {
		t.Fatalf("body %q", got)
	}
}

func TestHLSOriginConcurrentOpensLeakNothing(t *testing.T) {
	before := runtime.NumGoroutine()
	srv := newOServer(t, nil, func(c net.Conn, req string) {
		if strings.Contains(req, "/hang") {
			waitHangup(c)
			return
		}
		io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
	})
	o, _ := fastOrigin(t, "http://origin.test", srv, 100*time.Millisecond)
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			p := "/ok"
			switch i % 3 {
			case 1:
				p = "/hang"
			case 2:
				time.AfterFunc(20*time.Millisecond, cancel)
				p = "/hang"
			}
			resp, err := o.Open(ctx, p, "")
			if err == nil {
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
		}(i)
	}
	wg.Wait()
	srv.stop()
	settled(t, before)
}

// --- slice 7: zero values ---

func TestAZeroOrNilHLSOriginRefusesInsteadOfPanicking(t *testing.T) {
	for name, o := range map[string]*HLSOrigin{"nil": nil, "zero": {}} {
		var resp *Response
		var err error
		func() {
			defer func() {
				if r := recover(); r != nil {
					err = errors.New("panicked")
				}
			}()
			resp, err = o.Open(context.Background(), oPath, "")
		}()
		if resp != nil || err == nil || err.Error() != "config" {
			t.Errorf("%s: %v, %v; want config refusal", name, resp, err)
		}
	}
}
