package relay

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/media/stream"
	"holyarrs-tv-proxy-go/internal/media/token"
	"holyarrs-tv-proxy-go/internal/media/transport"
)

// issued resolves a v1 MP4 token in the fixture.
func (f *fixture) issued(r *Relay) string {
	f.t.Helper()
	v1, err := r.ResolveV1(context.Background(), "movie:1", loader(previewBody(f.t, mp4Fields(nil)), nil))
	if err != nil {
		f.t.Fatal(err)
	}
	return strings.TrimPrefix(v1.URL, MediaPrefix)
}

func TestMP4Relays(t *testing.T) {
	f := newFixture(t)
	r := f.relay()
	tok := f.issued(r)
	var b *body
	f.mp4.respond = func(ctx context.Context, target, rng string) (*transport.Response, error) {
		resp, bb := mp4Answer("MOVIEBYTES")
		b = bb
		return resp, nil
	}
	m, err := r.MP4(context.Background(), tok, []string{"bytes=0-"})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.mp4.last(); got.target != videoURL || got.rng != "bytes=0-" {
		t.Fatalf("opened %+v", got)
	}
	p := m.Plan()
	if p.Status != 200 || p.ContentType != "video/mp4" || p.Length != 10 || p.AcceptRanges != "bytes" || p.Mode != stream.Known {
		t.Fatalf("plan %+v", p)
	}
	if r.mp4Slots.InUse() != 1 {
		t.Fatal("the answer holds a slot")
	}
	var out bytes.Buffer
	res, err := m.Copy(&out)
	if err != nil || out.String() != "MOVIEBYTES" || res.Written != 10 {
		t.Fatalf("copy %q %+v %v", out.String(), res, err)
	}
	m.Close()
	m.Close()
	if !b.isClosed() || r.mp4Slots.InUse() != 0 {
		t.Fatal("Close releases the body and the slot, once")
	}
}

func TestMP4AdmissionOrder(t *testing.T) {
	f := newFixture(t)
	r := f.relay()
	tok := f.issued(r)
	f.mp4.respond = func(context.Context, string, string) (*transport.Response, error) {
		resp, _ := mp4Answer("x")
		return resp, nil
	}
	cases := []struct {
		name   string
		tok    string
		ranges []string
		status int
	}{
		{"unknown token", strings.Repeat("A", 32), nil, 404},
		{"empty token", "", nil, 404},
		{"bad token beats bad range", strings.Repeat("A", 32), []string{"bytes=9-1"}, 404},
		{"reversed range", tok, []string{"bytes=9-1"}, 416},
		{"two ranges", tok, []string{"bytes=0-", "bytes=1-"}, 416},
		{"multi range", tok, []string{"bytes=0-1,3-4"}, 416},
		{"suffix range", tok, []string{"bytes=-5"}, 416},
	}
	for _, c := range cases {
		_, err := r.MP4(context.Background(), c.tok, c.ranges)
		if err == nil || statusOf(t, err) != c.status {
			t.Errorf("%s: %v, want %d", c.name, err, c.status)
		}
	}
	if f.mp4.count() != 0 {
		t.Fatal("no refusal reaches upstream")
	}
	// Two answers fill the MP4 slots; the third is busy until one closes.
	a, err1 := r.MP4(context.Background(), tok, nil)
	b, err2 := r.MP4(context.Background(), tok, nil)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	if _, err := r.MP4(context.Background(), tok, nil); err == nil || statusOf(t, err) != 429 {
		t.Fatalf("third: %v", err)
	}
	a.Close()
	c, err := r.MP4(context.Background(), tok, nil)
	if err != nil {
		t.Fatal(err)
	}
	b.Close()
	c.Close()
	// A spent allowance is refused before a slot or upstream is touched.
	e, _ := f.table.Get(tok)
	e.Allowance().Take(token.AllowanceCap)
	before := f.mp4.count()
	if _, err := r.MP4(context.Background(), tok, nil); err == nil || statusOf(t, err) != 429 || f.mp4.count() != before {
		t.Fatalf("spent: %v", err)
	}
}

func TestMP4HLSOnlyTokenHasNoMP4(t *testing.T) {
	f := newFixture(t)
	r := f.relay()
	got, err := offerV2(t, r, "movie:1", hlsFields(map[string]any{"mp4_url": nil}))
	if err != nil || len(got.Sources) != 1 {
		t.Fatal(got, err)
	}
	tok := strings.TrimSuffix(strings.TrimPrefix(got.Sources[0].URL, HLSPrefix), "/m.m3u8")
	if _, err := r.MP4(context.Background(), tok, nil); err == nil || statusOf(t, err) != 404 || f.mp4.count() != 0 {
		t.Fatalf("got %v", err)
	}
}

func TestMP4UpstreamFailures(t *testing.T) {
	cases := []struct {
		name    string
		respond func(*body) (*transport.Response, error)
		status  int
		reason  string
	}{
		{"dial", func(*body) (*transport.Response, error) { return nil, transport.ErrDial }, 502, "dial"},
		{"redirects", func(*body) (*transport.Response, error) { return nil, transport.ErrRedirects }, 502, "redirects"},
		{"opaque", func(*body) (*transport.Response, error) { return nil, errors.New("203.0.113.1 SECRET") }, 502, "upstream"},
		{"nil answer", func(*body) (*transport.Response, error) { return nil, nil }, 502, "upstream"},
		{"html", func(b *body) (*transport.Response, error) {
			return response(200, map[string]string{"Content-Type": "text/html"}, b), nil
		}, 502, "type"},
		{"status 403", func(b *body) (*transport.Response, error) {
			return response(403, map[string]string{"Content-Type": "video/mp4"}, b), nil
		}, 502, "status"},
		{"gzip", func(b *body) (*transport.Response, error) {
			return response(200, map[string]string{"Content-Type": "video/mp4", "Content-Encoding": "gzip"}, b), nil
		}, 502, "encoding"},
		{"answer with error", func(b *body) (*transport.Response, error) {
			resp, _ := mp4Answer("x")
			resp.Body = b
			return resp, transport.ErrRead
		}, 502, "read"},
	}
	for _, c := range cases {
		f := newFixture(t)
		r := f.relay()
		tok := f.issued(r)
		b := newBody([]byte("<html>"))
		var opened context.Context
		f.mp4.respond = func(ctx context.Context, _, _ string) (*transport.Response, error) {
			opened = ctx
			return c.respond(b)
		}
		_, err := r.MP4(context.Background(), tok, nil)
		var e *Error
		if !errors.As(err, &e) || e.Status() != c.status || e.Reason() != c.reason {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: leaks", c.name)
		}
		if c.name != "dial" && c.name != "redirects" && c.name != "opaque" && c.name != "nil answer" && !b.isClosed() {
			t.Errorf("%s: body left open", c.name)
		}
		if r.mp4Slots.InUse() != 0 {
			t.Errorf("%s: slot kept", c.name)
		}
		if opened == nil || opened.Err() == nil {
			t.Errorf("%s: the open's context outlives the refusal", c.name)
		}
	}
}

func TestMP4CallerLeavesDuringOpen(t *testing.T) {
	f := newFixture(t)
	r := f.relay()
	tok := f.issued(r)
	ctx, cancel := context.WithCancel(context.Background())
	f.mp4.respond = func(c context.Context, _, _ string) (*transport.Response, error) {
		cancel()
		<-c.Done()
		return nil, transport.ErrCanceled
	}
	_, err := r.MP4(ctx, tok, nil)
	if err == nil || statusOf(t, err) != 0 || r.mp4Slots.InUse() != 0 {
		t.Fatalf("got %v", err)
	}
}

// Revoking the token cancels the upstream open; the answer is 404, as Python's live() check gives.
func TestMP4RevokedDuringOpen(t *testing.T) {
	f := newFixture(t)
	r := f.relay()
	tok := f.issued(r)
	canceled := false
	f.mp4.respond = func(c context.Context, _, _ string) (*transport.Response, error) {
		f.table.Revoke(tok)
		select {
		case <-c.Done():
			canceled = true
			return nil, transport.ErrCanceled
		case <-time.After(5 * time.Second):
			return nil, transport.ErrTimeout
		}
	}
	_, err := r.MP4(context.Background(), tok, nil)
	var e *Error
	if !errors.As(err, &e) || e.Status() != 404 || r.mp4Slots.InUse() != 0 || !canceled {
		t.Fatalf("got %v canceled=%v", err, canceled)
	}
	// Revoked after the answer arrived but before the head: the stream refuses with 404 too.
	f2 := newFixture(t)
	r2 := f2.relay()
	tok2 := f2.issued(r2)
	var b *body
	f2.mp4.respond = func(context.Context, string, string) (*transport.Response, error) {
		resp, bb := mp4Answer("x")
		b = bb
		f2.table.Revoke(tok2)
		return resp, nil
	}
	if _, err := r2.MP4(context.Background(), tok2, nil); err == nil || statusOf(t, err) != 404 || !b.isClosed() {
		t.Fatalf("revoked before head: %v", err)
	}
}

// An answer that arrives after the TV left is closed, never leaked.
func TestMP4LateAnswerAfterCallerLeftIsClosed(t *testing.T) {
	f := newFixture(t)
	r := f.relay()
	tok := f.issued(r)
	ctx, cancel := context.WithCancel(context.Background())
	var b *body
	f.mp4.respond = func(context.Context, string, string) (*transport.Response, error) {
		cancel()
		resp, bb := mp4Answer("late")
		b = bb
		return resp, nil
	}
	if _, err := r.MP4(ctx, tok, nil); err == nil || statusOf(t, err) != 0 || !b.isClosed() || r.mp4Slots.InUse() != 0 {
		t.Fatalf("got %v closed=%v", err, b != nil && b.isClosed())
	}
}
