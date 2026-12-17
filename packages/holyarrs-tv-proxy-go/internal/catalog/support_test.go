package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/cache"
	"holyarrs-tv-proxy-go/internal/route"
	"holyarrs-tv-proxy-go/internal/upstream"
	"holyarrs-tv-proxy-go/internal/views"
)

const testKey = "hak_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

// fakeClock is a hand-driven monotonic clock with timers; Wall follows it from a fixed epoch.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Duration
	timers []*fakeTimer
}

type fakeTimer struct {
	at            time.Duration
	f             func()
	stopped, done bool
}

var epoch = time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)

const monoStart = 1000 * time.Second

func newClock() *fakeClock { return &fakeClock{now: monoStart} }

func (c *fakeClock) Mono() time.Duration { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *fakeClock) Wall() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return epoch.Add(c.now - monoStart)
}

func (c *fakeClock) AfterFunc(d time.Duration, f func()) func() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{at: c.now + d, f: f}
	c.timers = append(c.timers, t)
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		was := !t.stopped && !t.done
		t.stopped = true
		return was
	}
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now += d
	c.mu.Unlock()
	for {
		c.mu.Lock()
		var due *fakeTimer
		for _, t := range c.timers {
			if !t.stopped && !t.done && t.at <= c.now && (due == nil || t.at < due.at) {
				due = t
			}
		}
		if due != nil {
			due.done = true
		}
		live := c.timers[:0]
		for _, t := range c.timers {
			if !t.stopped && !t.done {
				live = append(live, t)
			}
		}
		if due != nil {
			live = append(live, due) // keep until fired below; dropped next round
		}
		c.timers = live
		c.mu.Unlock()
		if due == nil {
			return
		}
		due.f()
	}
}

// timersAt counts live timers due at exactly at (used to observe deadlines to the nanosecond).
func (c *fakeClock) timersAt(at time.Duration) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, t := range c.timers {
		if !t.stopped && !t.done && t.at == at {
			n++
		}
	}
	return n
}

func (c *fakeClock) clock() cache.Clock {
	return cache.Clock{Mono: c.Mono, Wall: c.Wall, AfterFunc: c.AfterFunc}
}

// reply is one scripted upstream answer.
type reply struct {
	status int
	body   string
	hold   chan struct{} // if set, the answer waits for it (or for the request context)
	panic  bool          // the transport panics
	deaf   bool          // hold ignores the request context
}

// fakeUp is a scripted HolyArrs: a RoundTripper keyed by request URI.
type fakeUp struct {
	t      testing.TB
	mu     sync.Mutex
	routes map[string]reply
	calls  []string
	open   atomic.Int64 // bodies handed out and not closed
	starts chan string  // every call's URI, if set (non-blocking)
	def    *reply       // the answer for unscripted paths; nil means 404
	// deadlines is each call's request-context deadline by URI (the last call's; zero for none).
	deadlines map[string]time.Time
}

func newUp(t testing.TB) *fakeUp { return &fakeUp{t: t, routes: map[string]reply{}} }

func (f *fakeUp) set(path string, r reply) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes[path] = r
}

func (f *fakeUp) json(path string, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		f.t.Fatal(err)
	}
	f.set(path, reply{status: 200, body: string(b)})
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

// holdAll makes every unscripted call wait until the returned release is called.
func (f *fakeUp) holdAll() (release func()) {
	ch := make(chan struct{})
	f.mu.Lock()
	f.def = &reply{status: 502, hold: ch}
	f.mu.Unlock()
	var once sync.Once
	return func() { once.Do(func() { close(ch) }) }
}

// started waits (bounded) for the next upstream call to start and returns its URI.
func (f *fakeUp) started(t testing.TB) string {
	t.Helper()
	select {
	case uri := <-f.starts:
		return uri
	case <-time.After(5 * time.Second):
		t.Fatalf("no upstream call started")
		return ""
	}
}

func (f *fakeUp) total() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }

func (f *fakeUp) callList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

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
	f.mu.Lock()
	f.calls = append(f.calls, uri)
	if f.deadlines == nil {
		f.deadlines = map[string]time.Time{}
	}
	f.deadlines[uri], _ = req.Context().Deadline()
	r, ok := f.routes[uri]
	starts := f.starts
	f.mu.Unlock()
	if starts != nil {
		select {
		case starts <- uri:
		default:
		}
	}
	if !ok {
		r = reply{status: 404}
		if f.def != nil {
			r = *f.def
		}
	}
	if r.panic {
		panic("transport boom")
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
	f.open.Add(1)
	body := &trackBody{r: strings.NewReader(r.body), up: f}
	return &http.Response{StatusCode: r.status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: body, ContentLength: int64(len(r.body)), Request: req}, nil
}

// logs collects log lines.
type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) log(level Level, msg string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, [...]string{"INFO", "WARNING", "ERROR"}[level]+" "+msg)
}

func (l *logs) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

func (l *logs) has(line string) bool {
	for _, s := range l.all() {
		if s == line {
			return true
		}
	}
	return false
}

// rig is a Catalog with a fake clock, a fake upstream and captured logs.
type rig struct {
	t   testing.TB
	clk *fakeClock
	up  *fakeUp
	log *logs
	cat *Catalog
	cfg Config
}

var labelKey = []byte("0123456789abcdef0123456789abcdef")

func testConfig(t testing.TB, clk *fakeClock, up *fakeUp, l *logs) Config {
	t.Helper()
	client, err := upstream.New(upstream.Config{BaseURL: "http://holyarrs.test", Key: func() string { return testKey },
		Transport: up})
	if err != nil {
		t.Fatal(err)
	}
	return Config{Upstream: client, Clock: clk.clock(), Log: l.log,
		SearchLabel: views.NewSearchLabeler(labelKey), TitleLabel: views.NewTitleLabeler(labelKey),
		DownloadIDs: views.NewDownloadIDs(labelKey)}
}

func newRig(t testing.TB) *rig {
	t.Helper()
	r := &rig{t: t, clk: newClock(), up: newUp(t), log: &logs{}}
	r.cfg = testConfig(t, r.clk, r.up, r.log)
	cat, err := New(r.cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	r.cat = cat
	t.Cleanup(func() {
		done := make(chan struct{})
		go func() { cat.Close(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("Close did not return")
		}
	})
	return r
}

func (r *rig) ask(target string) Answer {
	r.t.Helper()
	res := route.Classify(target)
	if res.Status != 200 {
		r.t.Fatalf("target %q does not route: %d", target, res.Status)
	}
	return r.cat.Answer(context.Background(), res)
}

// askAsync runs ask in a goroutine and returns its answer channel.
func (r *rig) askAsync(ctx context.Context, target string) <-chan Answer {
	res := route.Classify(target)
	ch := make(chan Answer, 1)
	go func() { ch <- r.cat.Answer(ctx, res) }()
	return ch
}

func decodeBody(t testing.TB, b []byte) map[string]any {
	t.Helper()
	var v map[string]any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		t.Fatalf("body is not JSON: %v: %q", err, b)
	}
	return v
}

// waitFor polls cond for up to 5 s.
func waitFor(t testing.TB, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// goroutineBaseline returns a check that goroutines return to the count at call time.
func goroutineBaseline(t testing.TB) func() {
	t.Helper()
	before := runtime.NumGoroutine()
	return func() {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for runtime.NumGoroutine() > before {
			if time.Now().After(deadline) {
				buf := make([]byte, 1<<20)
				n := runtime.Stack(buf, true)
				t.Fatalf("goroutines: %d > baseline %d\n%s", runtime.NumGoroutine(), before, buf[:n])
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var _ = fmt.Sprintf
