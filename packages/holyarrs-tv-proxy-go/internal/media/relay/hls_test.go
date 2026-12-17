package relay

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/media/source"
	"holyarrs-tv-proxy-go/internal/media/transport"
)

// hlsToken offers a title with HLS and returns its token.
func (f *fixture) hlsToken(r *Relay) string {
	f.t.Helper()
	got, err := offerV2(f.t, r, "movie:1", hlsFields(nil))
	if err != nil || len(got.Sources) == 0 || got.Sources[0].Type != "hls" {
		f.t.Fatal(got, err)
	}
	return strings.TrimSuffix(strings.TrimPrefix(got.Sources[0].URL, HLSPrefix), "/m.m3u8")
}

func playlistOf(t testing.TB, r *Relay, tok, name string) string {
	t.Helper()
	a, err := r.HLS(context.Background(), tok, name, nil)
	if err != nil || a.Media != nil || a.Playlist == nil {
		t.Fatalf("not a playlist: %+v %v", a, err)
	}
	return string(a.Playlist)
}

func TestHLSMasterAndPlaylists(t *testing.T) {
	f := newFixture(t)
	r := f.relay()
	tok := f.hlsToken(r)
	master := playlistOf(t, r, tok, "m.m3u8")
	if !strings.HasPrefix(master, "#EXTM3U") || strings.Contains(master, streamToken) || !strings.Contains(master, "v.m3u8") {
		t.Fatalf("master %q", master)
	}
	v := playlistOf(t, r, tok, "v.m3u8")
	if strings.Contains(v, streamToken) || !strings.Contains(v, "v/0") || !strings.Contains(v, "#EXT-X-ENDLIST") {
		t.Fatalf("video playlist %q", v)
	}
	again := playlistOf(t, r, tok, "v.m3u8")
	a := playlistOf(t, r, tok, "a.m3u8")
	if again != v || f.lists.count(root+"seg/48") != 1 || f.lists.count(root+"seg/43") != 1 || !strings.Contains(a, "a/0") {
		t.Fatal("each playlist is read once")
	}
	if r.manifestSlots.InUse() != 0 {
		t.Fatal("manifest slots released")
	}
}

func TestHLSNotFound(t *testing.T) {
	f := newFixture(t)
	r := f.relay()
	tok := f.hlsToken(r)
	for _, name := range []string{"v/0", "a/i", "x.m3u8", "v/01", "../m.m3u8", "", "v/10000", "m.m3u8?x", "V.m3u8"} {
		if _, err := r.HLS(context.Background(), tok, name, nil); err == nil || statusOf(t, err) != 404 {
			t.Errorf("%q: %v", name, err)
		}
	}
	if _, err := r.HLS(context.Background(), strings.Repeat("B", 32), "m.m3u8", nil); err == nil || statusOf(t, err) != 404 {
		t.Error("unknown token")
	}
	playlistOf(t, r, tok, "v.m3u8")
	if _, err := r.HLS(context.Background(), tok, "v/24", nil); err == nil || statusOf(t, err) != 404 {
		t.Error("past the end")
	}
	// A v1 token has no HLS at all.
	f2 := newFixture(t)
	r2 := f2.relay()
	if _, err := r2.HLS(context.Background(), f2.issued(r2), "m.m3u8", nil); err == nil || statusOf(t, err) != 404 {
		t.Error("v1 token")
	}
	// A silent master has no audio track.
	f3 := newFixture(t)
	f3.lists.files[masterPath] = []byte("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=900000,CODECS=\"avc1.4D401F,mp4a.40.2\",RESOLUTION=1280x720\nseg/9\n")
	r3 := f3.relay()
	if _, err := r3.HLS(context.Background(), f3.hlsToken(r3), "a.m3u8", nil); err == nil || statusOf(t, err) != 404 {
		t.Error("silent master audio")
	}
	if len(f3.lists.reads) != 1 {
		t.Error("no playlist read for a missing track")
	}
}

func TestHLSPlaylistFailures(t *testing.T) {
	f := newFixture(t)
	r := f.relay()
	tok := f.hlsToken(r)
	delete(f.lists.files, root+"seg/48")
	if _, err := r.HLS(context.Background(), tok, "v.m3u8", nil); err == nil || statusOf(t, err) != 502 {
		t.Fatalf("missing: %v", err)
	}
	f.lists.files[root+"seg/48"] = []byte("#EXTM3U\n#EXT-X-PLAYLIST-TYPE:EVENT\n#EXTINF:4,\n../../../escape\n")
	if _, err := r.HLS(context.Background(), tok, "v.m3u8", nil); err == nil || statusOf(t, err) != 502 {
		t.Fatalf("refused: %v", err)
	}
	f.lists.files[root+"seg/48"] = fixtureFile(t, "video")
	playlistOf(t, r, tok, "v.m3u8")
	if f.lists.count(root+"seg/48") != 3 {
		t.Fatal("a failed read is not kept")
	}
}

func TestHLSPlaylistCallerLeavesWhileLoading(t *testing.T) {
	f := newFixture(t)
	r := f.relay()
	tok := f.hlsToken(r)
	ctx, cancel := context.WithCancel(context.Background())
	f.lists.hook = func(context.Context, string) error { cancel(); return errors.New("canceled") }
	if _, err := r.HLS(ctx, tok, "v.m3u8", nil); err == nil || statusOf(t, err) != 0 {
		t.Fatalf("got %v", err)
	}
}

func TestHLSPlaylistRevokedWhileLoading(t *testing.T) {
	f := newFixture(t)
	r := f.relay()
	tok := f.hlsToken(r)
	f.lists.hook = func(context.Context, string) error { f.table.Revoke(tok); return nil }
	if _, err := r.HLS(context.Background(), tok, "v.m3u8", nil); err == nil || statusOf(t, err) != 404 {
		t.Fatalf("got %v", err)
	}
}

func TestHLSPlaylistConcurrency(t *testing.T) {
	f := newFixture(t)
	r := f.relay()
	tok := f.hlsToken(r)
	release := make(chan struct{})
	entered := make(chan struct{}, 8)
	f.lists.hook = func(ctx context.Context, path string) error {
		entered <- struct{}{}
		<-release
		return nil
	}
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := r.HLS(context.Background(), tok, "v.m3u8", nil)
			results <- err
		}()
	}
	recv(t, entered)
	waitFor(t, func() bool { return r.manifestSlots.InUse() == 2 })
	if _, err := r.HLS(context.Background(), tok, "a.m3u8", nil); err == nil || statusOf(t, err) != 429 {
		t.Fatalf("third playlist request: %v", err)
	}
	close(release)
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	if f.lists.count(root+"seg/48") != 1 {
		t.Fatal("the waiter used the first read")
	}
}

func TestHLSLockWaiterLeaves(t *testing.T) {
	f := newFixture(t)
	r := f.relay()
	tok := f.hlsToken(r)
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	f.lists.hook = func(context.Context, string) error { entered <- struct{}{}; <-release; return nil }
	done := make(chan error, 1)
	go func() { _, err := r.HLS(context.Background(), tok, "v.m3u8", nil); done <- err }()
	recv(t, entered)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { waitFor(t, func() bool { return r.manifestSlots.InUse() == 2 }); cancel() }()
	if _, err := r.HLS(ctx, tok, "v.m3u8", nil); err == nil || statusOf(t, err) != 0 {
		t.Fatalf("waiter: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if r.manifestSlots.InUse() != 0 {
		t.Fatal("slots released")
	}
}

func waitFor(t testing.TB, cond func() bool) {
	t.Helper()
	for i := 0; i < 5000; i++ {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("condition never held")
}

func TestHLSSegments(t *testing.T) {
	f := newFixture(t)
	r := f.relay()
	tok := f.hlsToken(r)
	playlistOf(t, r, tok, "v.m3u8")
	playlistOf(t, r, tok, "a.m3u8")
	e, _ := f.table.Get(tok)
	want, err := hlsOf(e).current().Route("v/3")
	if err != nil || want.Kind != source.Segment {
		t.Fatal(want, err)
	}
	var b *body
	f.segs.respond = func(_ context.Context, path, rng string) (*transport.Response, error) {
		payload := "G" + strings.Repeat("\x00", 187)
		if strings.Contains(path, "/seg/43") || f.segs.count()%2 == 0 {
			payload = "ID3" + strings.Repeat("\x00", 10)
		}
		b = newBody([]byte(payload))
		return response(200, map[string]string{"Content-Type": "application/octet-stream"}, b), nil
	}
	m, err := r.HLS(context.Background(), tok, "v/3", []string{"bytes=0-"})
	if err != nil || m.Media == nil || m.Playlist != nil {
		t.Fatal(m, err)
	}
	if got := f.segs.last(); got.target != want.Fetch.Path() || got.rng != "bytes=0-" || !strings.HasPrefix(got.target, root) {
		t.Fatalf("opened %+v", got)
	}
	if p := m.Media.Plan(); p.ContentType != "video/mp2t" || p.Status != 200 {
		t.Fatalf("plan %+v", p)
	}
	var out bytes.Buffer
	if _, err := m.Media.Copy(&out); err != nil || out.Len() != 188 {
		t.Fatal(out.Len(), err)
	}
	m.Media.Close()
	if !b.isClosed() || r.segSlots.InUse() != 0 {
		t.Fatal("closed")
	}
	a, err := r.HLS(context.Background(), tok, "a/0", nil)
	if err != nil || a.Media.Plan().ContentType != "audio/aac" {
		t.Fatalf("audio %v", err)
	}
	a.Media.Close()
	if _, err := r.HLS(context.Background(), tok, "v/0", []string{"bytes=5-1"}); err == nil || statusOf(t, err) != 416 {
		t.Fatalf("range: %v", err)
	}
	if _, err := r.HLS(context.Background(), tok, "v/99", []string{"bytes=5-1"}); err == nil || statusOf(t, err) != 404 {
		t.Fatalf("404 beats 416: %v", err)
	}
	// A redirect is an answer, refused by the check, never followed.
	f.segs.respond = func(context.Context, string, string) (*transport.Response, error) {
		b = newBody(nil)
		return response(302, map[string]string{"Location": "https://evil.example/", "Content-Type": "video/mp2t"}, b), nil
	}
	if _, err := r.HLS(context.Background(), tok, "v/1", nil); err == nil || statusOf(t, err) != 502 || !b.isClosed() {
		t.Fatalf("redirect: %v", err)
	}
	// Four segment slots.
	f.segs.respond = func(context.Context, string, string) (*transport.Response, error) {
		return response(200, map[string]string{"Content-Type": "video/mp2t"}, newBody([]byte("G"))), nil
	}
	var held []*Media
	for i := range 4 {
		a, err := r.HLS(context.Background(), tok, "v/"+string(rune('0'+i)), nil)
		if err != nil {
			t.Fatal(i, err)
		}
		held = append(held, a.Media)
	}
	if _, err := r.HLS(context.Background(), tok, "v/5", nil); err == nil || statusOf(t, err) != 429 {
		t.Fatalf("fifth: %v", err)
	}
	for _, m := range held {
		m.Close()
	}
	if r.segSlots.InUse() != 0 || r.mp4Slots.InUse() != 0 {
		t.Fatal("slots")
	}
	if errors.Is(err, ErrNotFound) {
		t.Fatal("unreachable")
	}
}

// recv waits for one value, failing instead of hanging.
func recv(t testing.TB, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("never signalled")
	}
}

// Video and audio playlists read side by side must both be kept: neither publication may
// overwrite the other's.
func TestHLSParallelTracksBothKept(t *testing.T) {
	for range 20 {
		f := newFixture(t)
		r := f.relay()
		tok := f.hlsToken(r)
		var arrived sync.WaitGroup
		arrived.Add(2)
		f.lists.hook = func(context.Context, string) error { arrived.Done(); arrived.Wait(); return nil }
		var wg sync.WaitGroup
		for _, name := range []string{"v.m3u8", "a.m3u8"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := r.HLS(context.Background(), tok, name, nil); err != nil {
					t.Error(name, err)
				}
			}()
		}
		wg.Wait()
		f.lists.hook = nil
		e, _ := f.table.Get(tok)
		st := hlsOf(e).current()
		if st.SegmentKeys("v") == nil || st.SegmentKeys("a") == nil {
			t.Fatalf("lost a track: v=%d a=%d", len(st.SegmentKeys("v")), len(st.SegmentKeys("a")))
		}
	}
}
