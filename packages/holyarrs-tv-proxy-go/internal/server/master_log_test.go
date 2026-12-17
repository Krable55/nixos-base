package server

import (
	"strings"
	"testing"
)

// Python's media.offer_hls logs the master it reads while offering a v2 preview:
// "INFO hls: master …" on a choice, "WARNING hls: no usable variant", or
// "WARNING hls: master refused: <reason>". The Go lines carry fixed words only: no URL, token,
// dimensions, codec string or upstream text.
func TestHLSMasterLogClasses(t *testing.T) {
	master := string(readFixture(t, "master"))
	cases := []struct {
		name   string
		master string
		status int
		want   []string
	}{
		{"selected", master, 200, []string{"INFO hls: master selected audio"}},
		{"no usable variant", "#EXTM3U\n", 404,
			[]string{"WARNING hls: no usable variant", "WARNING upstream preview: not_found"}},
		{"refused", strings.ReplaceAll(master, "seg/", "../x/"), 404,
			[]string{"WARNING hls: master refused: reference", "WARNING upstream preview: not_found"}},
	}
	for _, c := range cases {
		r := newRig(t)
		// The MP4 is absent, so an unusable master leaves nothing to offer (404), as in the corpus.
		r.up.set("/api/v1/trailer/movie/1", answer{status: 200, body: strings.Replace(hlsTrailer(t), `"mp4_url"`, `"x_mp4_url"`, 1)})
		r.up.set(masterPath, answer{status: 200, body: c.master, ctype: playlistType})
		got := r.get("/tv/v2/preview/movie:1")
		if got.status != c.status {
			t.Errorf("%s: status %d %q", c.name, got.status, got.body)
			continue
		}
		lines := r.log.all()
		if strings.Join(lines, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("%s: logs %q, want %q", c.name, lines, c.want)
		}
		checkLogs(t, lines, "1280", "720", "avc1", "../x/", "seg/")
	}
}

// The master line is logged once per master read, not again for held HLS.
func TestHLSMasterLoggedOncePerRead(t *testing.T) {
	r := newRig(t)
	r.hlsToken()
	r.get("/tv/v2/preview/movie:1")
	n := 0
	for _, l := range r.log.all() {
		if strings.HasPrefix(l, "INFO hls: master") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("master lines %d: %q", n, r.log.all())
	}
	checkLogs(t, r.log.all())
}
