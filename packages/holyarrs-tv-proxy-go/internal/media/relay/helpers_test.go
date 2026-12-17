package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/media/token"
	"holyarrs-tv-proxy-go/internal/media/transport"
)

const (
	videoURL    = "https://rr3---sn-ab5l6n7s.googlevideo.com/videoplayback?sig=SENTINELSIG&ip=203.0.113.7"
	streamToken = "u0pstreamttttttttttttttttttttttt"
	masterPath  = "/api/v1/trailer/stream/" + streamToken + "/manifest.m3u8"
	root        = "/api/v1/trailer/stream/" + streamToken + "/"
	startUnix   = 1_800_000_000
)

// fakeClock is the injected wall and monotonic time; nothing here reads the real clock.
type fakeClock struct {
	mu   sync.Mutex
	mono time.Duration
	wall time.Time
}

func (c *fakeClock) Mono() time.Duration { c.mu.Lock(); defer c.mu.Unlock(); return c.mono }
func (c *fakeClock) Wall() time.Time     { c.mu.Lock(); defer c.mu.Unlock(); return c.wall }
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mono += d
	c.wall = c.wall.Add(d)
}

// counterReader is deterministic entropy: each read fills with an increasing counter.
type counterReader struct {
	mu sync.Mutex
	n  byte
}

func (c *counterReader) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	for i := range p {
		p[i] = c.n
	}
	return len(p), nil
}

// body is a fake upstream body: data, then EOF, unless block is set (then it waits for Close).
type body struct {
	mu      sync.Mutex
	r       *bytes.Reader
	block   chan struct{}
	blocked chan struct{}
	closed  bool
	closes  int
	readErr error
}

func newBody(b []byte) *body { return &body{r: bytes.NewReader(b)} }

func (b *body) Read(p []byte) (int, error) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return 0, transport.ErrRead
	}
	if b.r.Len() > 0 {
		n, _ := b.r.Read(p)
		b.mu.Unlock()
		return n, nil
	}
	if b.readErr != nil {
		err := b.readErr
		b.mu.Unlock()
		return 0, err
	}
	if b.block != nil {
		block := b.block
		if b.blocked != nil {
			close(b.blocked)
			b.blocked = nil
		}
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

// response builds a final answer with the given status, headers and body.
func response(status int, header map[string]string, b *body) *transport.Response {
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

func mp4Answer(payload string) (*transport.Response, *body) {
	b := newBody([]byte(payload))
	return response(200, map[string]string{"Content-Type": "video/mp4",
		"Content-Length": strconv.Itoa(len(payload)), "Accept-Ranges": "bytes"}, b), b
}

// call is one recorded upstream open.
type call struct{ target, rng string }

// opener records every open and answers with respond.
type opener struct {
	mu      sync.Mutex
	calls   []call
	respond func(ctx context.Context, target, rng string) (*transport.Response, error)
}

func (o *opener) record(ctx context.Context, target, rng string) (*transport.Response, error) {
	o.mu.Lock()
	o.calls = append(o.calls, call{target, rng})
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

func (o *opener) count() int { o.mu.Lock(); defer o.mu.Unlock(); return len(o.calls) }

func (o *opener) last() call {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.calls) == 0 {
		return call{}
	}
	return o.calls[len(o.calls)-1]
}

// lists serves playlists by upstream path and counts reads.
type lists struct {
	mu    sync.Mutex
	files map[string][]byte
	reads map[string]int
	hook  func(ctx context.Context, path string) error
}

func (l *lists) load(ctx context.Context, path string) ([]byte, error) {
	l.mu.Lock()
	l.reads[path]++
	hook := l.hook
	b, ok := l.files[path]
	l.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, path); err != nil {
			return nil, err
		}
	}
	if !ok {
		return nil, transport.ErrResponse
	}
	return b, nil
}

func (l *lists) count(path string) int { l.mu.Lock(); defer l.mu.Unlock(); return l.reads[path] }

type fixture struct {
	t     testing.TB
	clock *fakeClock
	table *token.Table
	mp4   *opener
	segs  *opener
	lists *lists
}

func fixtureFile(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("../source/testdata/" + name + ".m3u8")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func newFixture(t testing.TB) *fixture {
	t.Helper()
	c := &fakeClock{mono: time.Hour, wall: time.Unix(startUnix, 0)}
	table, err := token.New(token.Config{Wall: c.Wall, Mono: c.Mono, Rand: &counterReader{}})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, clock: c, table: table, mp4: &opener{}, segs: &opener{},
		lists: &lists{files: map[string][]byte{}, reads: map[string]int{}}}
	f.lists.files[masterPath] = fixtureFile(t, "master")
	f.lists.files[root+"seg/48"] = fixtureFile(t, "video")
	f.lists.files[root+"seg/43"] = fixtureFile(t, "audio")
	return f
}

func (f *fixture) config() Config {
	return Config{Tokens: f.table, MP4: f.mp4, Segments: f.segs.segment, Playlist: f.lists.load,
		Now: f.clock.Wall}
}

func (f *fixture) relay() *Relay {
	f.t.Helper()
	r, err := New(f.config())
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

// stamp is an RFC 3339 expiry d after the fixture's start.
func stamp(d time.Duration) string {
	return time.Unix(startUnix, 0).Add(d).UTC().Format(time.RFC3339)
}

// previewBody is an upstream TrailerStream answer; nil values delete a field.
func previewBody(t testing.TB, fields map[string]any) []byte {
	t.Helper()
	out := map[string]any{}
	for k, v := range fields {
		if v != nil {
			out[k] = v
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mp4Fields(changes map[string]any) map[string]any {
	f := map[string]any{"type": "mp4", "url": videoURL, "expires_at": stamp(time.Hour), "audio": true}
	for k, v := range changes {
		f[k] = v
	}
	return f
}

func hlsFields(changes map[string]any) map[string]any {
	f := map[string]any{"type": "hls", "proxy_url": masterPath, "mp4_url": videoURL, "mp4_audio": true,
		"expires_at": stamp(time.Hour), "width": 1280, "height": 720}
	for k, v := range changes {
		f[k] = v
	}
	return f
}

func loader(b []byte, err error) Loader {
	return func(context.Context) ([]byte, error) { return b, err }
}
