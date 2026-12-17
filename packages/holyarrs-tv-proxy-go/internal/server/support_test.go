package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/media/transport"
	"holyarrs-tv-proxy-go/internal/upstream"
)

const (
	testKey     = "hak_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	secret      = "SECRETMARKER"
	videoURL    = "https://rr3---sn-ab5l6n7s.googlevideo.com/videoplayback?sig=SENTINELSIG&ip=203.0.113.7"
	streamToken = "u0pstreamttttttttttttttttttttttt"
	masterPath  = "/api/v1/trailer/stream/" + streamToken + "/manifest.m3u8"
	streamRoot  = "/api/v1/trailer/stream/" + streamToken + "/"
	trailerPath = "/api/v1/trailer/movie/603"
)

// realClock is the process clock; socket deadlines need real wall time.
func realClock() Clock {
	start := time.Now()
	return Clock{
		Wall: time.Now,
		Mono: func() time.Duration { return time.Since(start) + time.Hour },
		AfterFunc: func(d time.Duration, f func()) func() bool {
			t := time.AfterFunc(d, f)
			return t.Stop
		},
	}
}

// answer is one scripted upstream answer.
type answer struct {
	status int
	body   string
	ctype  string        // default application/json
	hold   chan struct{} // if set, the answer waits for it (or the request context unless deaf)
	deaf   bool
	header map[string]string
	ctypes []string // if set, every value is sent as its own Content-Type header
}

// fakeUp is a scripted HolyArrs: a RoundTripper keyed by request URI.
type fakeUp struct {
	t      testing.TB
	mu     sync.Mutex
	routes map[string]answer
	calls  []string
	open   atomic.Int64
	starts chan string
	done   chan string // every finished call's URI, if set (non-blocking)
	writes []sentCall  // every non-GET call, in order
}

// sentCall is one write the proxy made upstream: its method, request URI and body.
type sentCall struct{ method, uri, body string }

func newUp(t testing.TB) *fakeUp { return &fakeUp{t: t, routes: map[string]answer{}} }

func (f *fakeUp) set(path string, r answer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes[path] = r
}

func (f *fakeUp) count(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == path {
			n++
		}
	}
	return n
}

// sent is every write the proxy made upstream so far.
func (f *fakeUp) sent() []sentCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentCall(nil), f.writes...)
}

func (f *fakeUp) total() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }

type trackBody struct {
	r    io.Reader
	once sync.Once
	up   *fakeUp
}

func (b *trackBody) Read(p []byte) (int, error) { return b.r.Read(p) }
func (b *trackBody) Close() error {
	b.once.Do(func() { b.up.open.Add(-1) })
	return nil
}

func (f *fakeUp) RoundTrip(req *http.Request) (*http.Response, error) {
	uri := req.URL.RequestURI()
	if req.Header.Get("X-Api-Key") != testKey {
		f.t.Errorf("upstream call without the key: %q", uri)
	}
	var sent []byte
	if req.Body != nil {
		sent, _ = io.ReadAll(req.Body)
	}
	f.mu.Lock()
	f.calls = append(f.calls, uri)
	r, ok := f.routes[req.Method+" "+uri]
	if req.Method != http.MethodGet {
		f.writes = append(f.writes, sentCall{req.Method, uri, string(sent)})
	} else if !ok {
		r, ok = f.routes[uri]
	}
	starts, done := f.starts, f.done
	f.mu.Unlock()
	if starts != nil {
		select {
		case starts <- uri:
		default:
		}
	}
	if done != nil {
		defer func() {
			select {
			case done <- uri:
			default:
			}
		}()
	}
	if !ok {
		r = answer{status: 404}
	}
	if r.hold != nil && r.deaf {
		<-r.hold
	} else if r.hold != nil {
		select {
		case <-r.hold:
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	}
	ct := r.ctype
	if ct == "" {
		ct = "application/json"
	}
	h := http.Header{"Content-Type": {ct}}
	for k, v := range r.header {
		h.Set(k, v)
	}
	if r.ctypes != nil {
		h["Content-Type"] = r.ctypes
	}
	f.open.Add(1)
	return &http.Response{StatusCode: r.status, Header: h, Body: &trackBody{r: strings.NewReader(r.body), up: f},
		ContentLength: int64(len(r.body)), Request: req}, nil
}

// logs collects log lines and checks every one against the fixed allowlist (G11).
type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) log(level Level, msg string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	name := "LEVEL?"
	if int(level) < 3 {
		name = [...]string{"INFO", "WARNING", "ERROR"}[level]
	}
	l.lines = append(l.lines, name+" "+msg)
}

func (l *logs) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

func (l *logs) has(line string) bool {
	for _, x := range l.all() {
		if x == line {
			return true
		}
	}
	return false
}

// allowedLog is every line the server (and the catalog through it) may log.
var allowedLog = []*regexp.Regexp{
	regexp.MustCompile(`^INFO shutting down$`),
	regexp.MustCompile(`^INFO pair: (approved|denied)$`),
	regexp.MustCompile(`^WARNING (connection|accept) error$`),
	regexp.MustCompile(`^ERROR internal error: [a-z]+$`),
	regexp.MustCompile(`^WARNING upstream (artwork|preview|hls playlist|hls master|media|hls seg): [a-z_ ]+$`),
	regexp.MustCompile(`^INFO (media|hls seg): (client left|[0-9]{3})$`),
	regexp.MustCompile(`^INFO (media|hls seg) stream ended: [a-z_ ]+$`),
	regexp.MustCompile(`^INFO hls: master selected (audio|silent)$`),
	regexp.MustCompile(`^WARNING hls: (no usable variant|master refused: (reference|choice|master|playlist))$`),
	// catalog lines: "upstream <label>: <kind>" with labels from fixed words and keyed digests
	regexp.MustCompile(`^(INFO|WARNING) upstream [a-z0-9_ .:-]+: [a-z_]+$`),
}

func checkLogs(t testing.TB, lines []string, forbidden ...string) {
	t.Helper()
	for _, line := range lines {
		ok := false
		for _, re := range allowedLog {
			if re.MatchString(line) {
				ok = true
				break
			}
		}
		if !ok {
			t.Errorf("log line outside the allowlist: %q", line)
		}
		for _, f := range append([]string{testKey, secret, streamToken, "googlevideo", "127.0.0.1", "SENTINELSIG", "/api/"}, forbidden...) {
			if f != "" && strings.Contains(line, f) {
				t.Errorf("log line %q holds %q", line, f)
			}
		}
	}
}

// body is a fake media body: data, then EOF, or failErr, or (block) a wait for Close.
type body struct {
	mu      sync.Mutex
	r       *bytes.Reader
	block   chan struct{}
	failErr error
	closes  int
	closed  bool
	reads   chan struct{} // signalled when a read reaches the end of data (non-blocking)
	delay   time.Duration // slept before every read that returns data
	maxRead int           // if > 0, the most bytes one read returns
}

func newBody(b []byte) *body { return &body{r: bytes.NewReader(b)} }

func (b *body) Read(p []byte) (int, error) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return 0, transport.ErrRead
	}
	if b.r.Len() > 0 {
		if b.maxRead > 0 && len(p) > b.maxRead {
			p = p[:b.maxRead]
		}
		if b.delay > 0 {
			d := b.delay
			b.mu.Unlock()
			time.Sleep(d)
			b.mu.Lock()
		}
		n, _ := b.r.Read(p)
		b.mu.Unlock()
		return n, nil
	}
	if b.reads != nil {
		select {
		case b.reads <- struct{}{}:
		default:
		}
	}
	if b.failErr != nil {
		err := b.failErr
		b.mu.Unlock()
		return 0, err
	}
	if b.block != nil {
		block := b.block
		b.mu.Unlock()
		<-block
		return 0, transport.ErrRead
	}
	b.mu.Unlock()
	return 0, io.EOF
}

func (b *body) SetReadDeadline(time.Time) error { return nil }

func (b *body) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closes++
	if !b.closed && b.block != nil {
		close(b.block)
	}
	b.closed = true
	return nil
}

func (b *body) isClosed() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.closed }

func mediaResponse(status int, header map[string]string, b *body) *transport.Response {
	h := http.Header{}
	length := int64(-1)
	for k, v := range header {
		h.Set(k, v)
		if k == "Content-Length" {
			length, _ = strconv.ParseInt(v, 10, 64)
		}
	}
	return &transport.Response{Status: status, Header: h, ContentLength: length, Body: b}
}

// opener records every MP4 or segment open and answers with respond.
type opener struct {
	mu      sync.Mutex
	calls   [][2]string
	respond func(ctx context.Context, target, rng string) (*transport.Response, error)
}

func (o *opener) record(ctx context.Context, target, rng string) (*transport.Response, error) {
	o.mu.Lock()
	o.calls = append(o.calls, [2]string{target, rng})
	respond := o.respond
	o.mu.Unlock()
	if respond == nil {
		return nil, transport.ErrDial
	}
	return respond(ctx, target, rng)
}

func (o *opener) Open(ctx context.Context, r transport.Request) (*transport.Response, error) {
	return o.record(ctx, r.URL, r.Range)
}

func (o *opener) segment(ctx context.Context, path, rng string) (*transport.Response, error) {
	return o.record(ctx, path, rng)
}

func (o *opener) list() [][2]string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([][2]string(nil), o.calls...)
}

// rig is one served Server on 127.0.0.1:0 with fakes behind it.
type rig struct {
	t        testing.TB
	up       *fakeUp
	mp4      *opener
	segs     *opener
	log      *logs
	key      atomic.Value
	cfg      Config
	srv      *Server
	addr     string
	host     string
	served   chan error
	listener net.Listener
}

func testConfig(t testing.TB, r *rig) Config {
	client, err := upstream.New(upstream.Config{BaseURL: "http://holyarrs.test:8080", Transport: r.up,
		Key: func() string { return r.key.Load().(string) }})
	if err != nil {
		t.Fatal(err)
	}
	return Config{
		Upstream: client,
		Media:    r.mp4,
		Segments: r.segs.segment,
		Key:      func() string { return r.key.Load().(string) },
		Clock:    realClock(),
		Log:      r.log.log,
		Timeouts: Timeouts{Drain: time.Second},
	}
}

func newRig(t testing.TB, edit ...func(*Config)) *rig { return newRigOn(t, nil, edit...) }

// newRigOn serves on l (nil: a new 127.0.0.1:0 TCP listener).
func newRigOn(t testing.TB, l net.Listener, edit ...func(*Config)) *rig {
	t.Helper()
	r := &rig{t: t, up: newUp(t), mp4: &opener{}, segs: &opener{}, log: &logs{}, served: make(chan error, 1), listener: l}
	r.key.Store(testKey)
	r.cfg = testConfig(t, r)
	for _, e := range edit {
		e(&r.cfg)
	}
	srv, err := New(r.cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	r.srv = srv
	if l == nil {
		tl, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		l = tl
	}
	r.addr = l.Addr().String()
	r.host = r.addr
	go func() { r.served <- srv.Serve(l) }()
	for deadline := time.Now().Add(5 * time.Second); ; {
		srv.mu.Lock()
		up := srv.serving
		srv.mu.Unlock()
		if up {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Serve did not start")
		}
		time.Sleep(time.Millisecond)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		select {
		case err := <-r.served:
			if !errors.Is(err, http.ErrServerClosed) {
				t.Errorf("Serve returned %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("Serve did not return")
		}
		checkLogs(t, r.log.all())
	})
	return r
}

func (r *rig) dial() net.Conn {
	r.t.Helper()
	c, err := net.DialTimeout("tcp4", r.addr, 5*time.Second)
	if err != nil {
		r.t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(15 * time.Second))
	r.t.Cleanup(func() { c.Close() })
	return c
}

// resp is one parsed answer.
type resp struct {
	status int
	header http.Header
	body   []byte
	head   string // the raw status line and headers as received
}

// readResp reads one answer from br; method decides whether a body follows. The body is read
// from br itself (by Content-Length, chunked, or to EOF), so pipelined answers stay in br.
func readResp(t testing.TB, br *bufio.Reader, method string) *resp {
	t.Helper()
	var head bytes.Buffer
	for {
		line, err := br.ReadString('\n')
		head.WriteString(line)
		if err != nil {
			t.Fatalf("reading head: %v (got %q)", err, head.String())
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}
	res, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(head.Bytes())), &http.Request{Method: "HEAD"})
	if err != nil {
		t.Fatalf("parsing answer: %v (%q)", err, head.String())
	}
	out := &resp{status: res.StatusCode, header: res.Header, head: head.String()}
	if method == "HEAD" || res.StatusCode == 204 || res.StatusCode == 304 {
		return out
	}
	switch {
	case len(res.TransferEncoding) > 0:
		out.body, err = io.ReadAll(httputil.NewChunkedReader(br))
	case res.Header.Get("Content-Length") != "":
		n, _ := strconv.Atoi(res.Header.Get("Content-Length"))
		out.body = make([]byte, n)
		_, err = io.ReadFull(br, out.body)
	default:
		out.body, err = io.ReadAll(br)
	}
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	return out
}

// request is raw request bytes for target on the rig's Host, with extra header lines.
func (r *rig) request(method, target string, extra ...string) string {
	s := method + " " + target + " HTTP/1.1\r\nHost: " + r.host + "\r\n"
	for _, h := range extra {
		s += h + "\r\n"
	}
	return s + "\r\n"
}

// send writes raw on a new connection and reads one answer.
func (r *rig) send(raw, method string) *resp {
	r.t.Helper()
	c := r.dial()
	if _, err := io.WriteString(c, raw); err != nil {
		r.t.Fatal(err)
	}
	return readResp(r.t, bufio.NewReader(c), method)
}

func (r *rig) get(target string, extra ...string) *resp {
	r.t.Helper()
	return r.send(r.request("GET", target, extra...), "GET")
}

// rawAll writes raw on a new connection and returns every byte until EOF.
func (r *rig) rawAll(raw string) []byte {
	r.t.Helper()
	c := r.dial()
	if _, err := io.WriteString(c, raw); err != nil {
		r.t.Fatal(err)
	}
	b, _ := io.ReadAll(c)
	return b
}

// errorBody is the contract error body a table gives for status.
func errorBody(code, message string, retryable bool) string {
	b, _ := json.Marshal(map[string]any{"code": code, "message": message, "retryable": retryable})
	return `{"error":` + string(b) + `,"schema_version":1}`
}

var (
	general = map[int]string{
		400: errorBody("bad_request", "The request is not allowed.", false),
		403: errorBody("forbidden", "The request is not allowed.", false),
		404: errorBody("not_found", "Not found.", false),
		405: errorBody("method_not_allowed", "Only GET is allowed.", false),
		416: errorBody("bad_range", "The range is not allowed.", false),
		429: errorBody("rate_limited", "The preview limit is reached.", true),
		500: errorBody("internal", "The proxy failed.", false),
		502: errorBody("bad_gateway", "The video is not available.", true),
		503: errorBody("upstream_unavailable", "Titles are temporarily unavailable.", true),
	}
	previewErr = map[int]string{
		404: errorBody("not_found", "No preview is available.", false),
		503: errorBody("unavailable", "The preview cannot be resolved.", true),
	}
)

// sameJSON reports whether a and b decode to the same value.
func sameJSON(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return fmt.Sprint(x) == fmt.Sprint(y)
}

func wantError(t testing.TB, got *resp, status int, table map[int]string) {
	t.Helper()
	if got.status != status {
		t.Fatalf("status %d, want %d (body %q)", got.status, status, got.body)
	}
	if !sameJSON(got.body, []byte(table[status])) {
		t.Fatalf("body %q, want %q", got.body, table[status])
	}
}

// headerNames is the sorted set of header names in a raw head (status line excluded).
func headerNames(head string) []string {
	var out []string
	for _, line := range strings.Split(head, "\r\n")[1:] {
		if i := strings.IndexByte(line, ':'); i > 0 {
			out = append(out, line[:i])
		}
	}
	return out
}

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

func readFixture(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("../media/source/testdata/" + name + ".m3u8")
	if err != nil {
		t.Fatal(err)
	}
	return b
}
