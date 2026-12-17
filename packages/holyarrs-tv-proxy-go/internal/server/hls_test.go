package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"holyarrs-tv-proxy-go/internal/media/transport"
)

// Slice 7: HLS playlists and segments through the injected Segments opener (G10).

const playlistType = "application/vnd.apple.mpegurl"

// hlsToken offers a v2 preview with HLS and returns its token.
func (r *rig) hlsToken() string {
	r.t.Helper()
	r.up.set("/api/v1/trailer/movie/1", answer{status: 200, body: hlsTrailer(r.t)})
	r.up.set(masterPath, answer{status: 200, body: string(readFixture(r.t, "master")), ctype: playlistType})
	r.up.set(streamRoot+"seg/48", answer{status: 200, body: string(readFixture(r.t, "video")), ctype: playlistType})
	r.up.set(streamRoot+"seg/43", answer{status: 200, body: string(readFixture(r.t, "audio")), ctype: playlistType})
	got := r.get("/tv/v2/preview/movie:1")
	var v previewV2
	if got.status != 200 || json.Unmarshal(got.body, &v) != nil || len(v.Preview.Sources) == 0 || v.Preview.Sources[0]["type"] != "hls" {
		r.t.Fatalf("v2 %d %q", got.status, got.body)
	}
	return strings.TrimSuffix(strings.TrimPrefix(v.Preview.Sources[0]["url"].(string), "/tv/v1/hls/"), "/m.m3u8")
}

func TestHLSPlaylists(t *testing.T) {
	r := newRig(t)
	tok := r.hlsToken()
	m := r.get("/tv/v1/hls/"+tok+"/m.m3u8", "Origin: null")
	if m.status != 200 || m.header.Get("Content-Type") != playlistType || !strings.HasPrefix(string(m.body), "#EXTM3U") ||
		strings.Contains(string(m.body), streamToken) {
		t.Fatalf("master %d %q", m.status, m.body)
	}
	wantNames(t, "master", m, jsonNames+" Cache-Control")
	v := r.get("/tv/v1/hls/" + tok + "/v.m3u8")
	if v.status != 200 || !strings.Contains(string(v.body), "v/0") || strings.Contains(string(v.body), streamToken) {
		t.Fatalf("video playlist %d %q", v.status, v.body)
	}
	if r.up.count(streamRoot+"seg/48") != 1 {
		t.Fatalf("video playlist reads %d", r.up.count(streamRoot+"seg/48"))
	}
}

func TestHLSPlaylistFailure(t *testing.T) {
	r := newRig(t)
	tok := r.hlsToken()
	r.up.set(streamRoot+"seg/43", answer{status: 500})
	got := r.get("/tv/v1/hls/" + tok + "/a.m3u8")
	wantError(t, got, 502, general)
	if got.header.Get("Cache-Control") != "no-store" || !r.log.has("WARNING upstream hls playlist: unavailable") {
		t.Fatalf("%v %q", got.header, r.log.all())
	}
	wantError(t, r.get("/tv/v1/hls/"+strings.Repeat("b", 32)+"/m.m3u8"), 404, general)
	wantError(t, r.get("/tv/v1/hls/"+tok+"/v/0"), 404, general) // playlist not read yet
}

// G10: the opener gets only server-side playlist paths; Range is forwarded verbatim.
func TestHLSSegments(t *testing.T) {
	r := newRig(t)
	tok := r.hlsToken()
	r.get("/tv/v1/hls/" + tok + "/v.m3u8")
	var b *body
	r.segs.mu.Lock()
	r.segs.respond = func(_ context.Context, path, rng string) (*transport.Response, error) {
		b = newBody([]byte("G" + strings.Repeat("\x00", 187)))
		return mediaResponse(200, map[string]string{"Content-Type": "application/octet-stream"}, b), nil
	}
	r.segs.mu.Unlock()
	all := string(r.rawAll(r.request("GET", "/tv/v1/hls/"+tok+"/v/3", "Range: bytes=0-")))
	head, rest, _ := strings.Cut(all, "\r\n\r\n")
	if !strings.HasPrefix(head, "HTTP/1.1 200 ") || !strings.Contains(head, "Content-Type: video/mp2t") || len(rest) != 188 ||
		!strings.Contains(head, "Connection: close") || strings.Contains(strings.ToLower(head), "content-length") {
		t.Fatalf("segment head %q, %d bytes", head, len(rest))
	}
	calls := r.segs.list()
	if len(calls) != 1 || !strings.HasPrefix(calls[0][0], streamRoot) || calls[0][1] != "bytes=0-" {
		t.Fatalf("opened %q", calls)
	}
	waitClosed(t, b)
	waitLog(t, r, "INFO hls seg: 200")
	// Past the end: 404, no open.
	wantError(t, r.get("/tv/v1/hls/"+tok+"/v/9999"), 404, general)
	// An open failure: 502, logged with the segment label.
	r.segs.mu.Lock()
	r.segs.respond = nil
	r.segs.mu.Unlock()
	wantError(t, r.get("/tv/v1/hls/"+tok+"/v/2"), 502, general)
	waitLog(t, r, "WARNING upstream hls seg: dial")
	for _, c := range r.segs.list() {
		if !strings.HasPrefix(c[0], streamRoot) || strings.Contains(c[0], "/tv/") {
			t.Fatalf("opener got %q", c[0])
		}
	}
}
