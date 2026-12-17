package relay

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func offerV2(t testing.TB, r *Relay, title string, fields map[string]any) (V2, error) {
	t.Helper()
	return r.OfferV2(context.Background(), title, loader(previewBody(t, fields), nil))
}

func TestOfferV2BothSourcesInOrder(t *testing.T) {
	f := newFixture(t)
	got, err := offerV2(t, f.relay(), "movie:1", hlsFields(nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.ExpiresIn != 1200 || len(got.Sources) != 2 {
		t.Fatalf("got %+v", got)
	}
	h, m := got.Sources[0], got.Sources[1]
	tok := strings.TrimSuffix(strings.TrimPrefix(h.URL, HLSPrefix), "/m.m3u8")
	if h.Type != "hls" || len(tok) != 32 || !h.Audio || h.Width != 1280 || h.Height != 720 {
		t.Fatalf("hls source %+v", h)
	}
	if m.Type != "mp4" || m.URL != MediaPrefix+tok || !m.Audio || m.Width != 0 || m.Height != 0 {
		t.Fatalf("mp4 source %+v", m)
	}
	if f.lists.count(masterPath) != 1 {
		t.Fatal("the master is read once")
	}
}

func TestOfferV2FallsBackToMP4(t *testing.T) {
	for name, change := range map[string]func(*fixture){
		"master fails":    func(f *fixture) { delete(f.lists.files, masterPath) },
		"master unusable": func(f *fixture) { f.lists.files[masterPath] = []byte("#EXTM3U\n") },
	} {
		f := newFixture(t)
		change(f)
		got, err := offerV2(t, f.relay(), "movie:1", hlsFields(nil))
		if err != nil || len(got.Sources) != 1 || got.Sources[0].Type != "mp4" {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
	f := newFixture(t)
	got, err := offerV2(t, f.relay(), "movie:1", hlsFields(map[string]any{"proxy_url": "/api/v1/other"}))
	if err != nil || len(got.Sources) != 1 || f.lists.count("/api/v1/other") != 0 {
		t.Fatalf("an unfollowable master is never read: %+v %v", got, err)
	}
}

func TestOfferV2Refusals(t *testing.T) {
	cases := []struct {
		name   string
		fields map[string]any
		master bool
		status int
	}{
		{"nothing", hlsFields(map[string]any{"mp4_url": nil, "proxy_url": nil}), true, 404},
		{"master fails, no mp4", hlsFields(map[string]any{"mp4_url": nil}), false, 404},
		{"narrow", hlsFields(map[string]any{"width": 720, "height": 1280}), true, 404},
		{"expires soon", hlsFields(map[string]any{"expires_at": stamp(5 * time.Minute)}), true, 404},
		{"unusable", map[string]any{"type": "hls"}, true, 503},
	}
	for _, c := range cases {
		f := newFixture(t)
		if !c.master {
			delete(f.lists.files, masterPath)
		}
		_, err := offerV2(t, f.relay(), "movie:1", c.fields)
		if err == nil || statusOf(t, err) != c.status {
			t.Errorf("%s: %v, want %d", c.name, err, c.status)
		}
	}
	f := newFixture(t)
	_, err := offerV2(t, f.relay(), "movie:1", hlsFields(map[string]any{"width": 720, "height": 1280}))
	if err == nil || f.lists.count(masterPath) != 0 {
		t.Fatal("a narrow title reads no master")
	}
}

func TestOfferV2ReusesHeldState(t *testing.T) {
	f := newFixture(t)
	r := f.relay()
	v1, err := r.ResolveV1(context.Background(), "movie:1", loader(previewBody(t, mp4Fields(nil)), nil))
	if err != nil {
		t.Fatal(err)
	}
	tok := strings.TrimPrefix(v1.URL, MediaPrefix)
	got, err := offerV2(t, r, "movie:1", hlsFields(map[string]any{"mp4_url": nil}))
	if err != nil || len(got.Sources) != 2 || got.Sources[0].URL != HLSPrefix+tok+"/m.m3u8" {
		t.Fatalf("v2 adds HLS to the v1 token: %+v %v", got, err)
	}
	again, err := offerV2(t, r, "movie:1", hlsFields(nil))
	if err != nil || len(again.Sources) != 2 || f.lists.count(masterPath) != 1 {
		t.Fatalf("held HLS is not read again: %+v %v reads=%d", again, err, f.lists.count(masterPath))
	}
	// Held from v1 with no source in the new answer: the held MP4 still answers.
	f2 := newFixture(t)
	r2 := f2.relay()
	if _, err := r2.ResolveV1(context.Background(), "movie:1", loader(previewBody(t, mp4Fields(nil)), nil)); err != nil {
		t.Fatal(err)
	}
	held, err := offerV2(t, r2, "movie:1", hlsFields(map[string]any{"mp4_url": nil, "proxy_url": nil}))
	if err != nil || len(held.Sources) != 1 || held.Sources[0].Type != "mp4" {
		t.Fatalf("held MP4: %+v %v", held, err)
	}
}

func TestOfferV2MasterTimeoutAndLeftCaller(t *testing.T) {
	f := newFixture(t)
	c := f.config()
	c.ManifestTimeout = time.Second
	r, _ := New(c)
	var deadline bool
	f.lists.hook = func(ctx context.Context, path string) error {
		_, deadline = ctx.Deadline()
		return nil
	}
	if _, err := offerV2(t, r, "movie:1", hlsFields(nil)); err != nil || !deadline {
		t.Fatalf("the master read is bounded: %v %v", err, deadline)
	}
	f0 := newFixture(t)
	r0 := f0.relay()
	deadline = true
	f0.lists.hook = func(ctx context.Context, path string) error { _, deadline = ctx.Deadline(); return ctx.Err() }
	if got, err := offerV2(t, r0, "movie:1", hlsFields(nil)); err != nil || deadline || len(got.Sources) != 2 {
		t.Fatalf("no ManifestTimeout means the caller's context only: %+v %v %v", got, err, deadline)
	}
	ctx, cancel := context.WithCancel(context.Background())
	f.lists.hook = func(context.Context, string) error { cancel(); return errors.New("gone") }
	_, err := r.OfferV2(ctx, "show:2", loader(previewBody(t, hlsFields(nil)), nil))
	if err == nil || statusOf(t, err) != 0 {
		t.Fatalf("left caller: %v", err)
	}
}
