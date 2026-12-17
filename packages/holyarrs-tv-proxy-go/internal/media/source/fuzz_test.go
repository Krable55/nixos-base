package source

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/hls"
	"holyarrs-tv-proxy-go/internal/media/token"
	"holyarrs-tv-proxy-go/internal/ssrf"
)

var reasons = map[string]bool{
	"master": true, "no usable variant": true, "reference": true, "state": true, "track": true, "loaded": true,
	"size": true, "encoding": true, "not a playlist": true, "after the end": true, "segments": true, "duration": true,
	"number": true, "map": true, "encrypted": true, "byte range": true, "incomplete": true, "playlist": true, "choice": true,
}

func FuzzParsePreview(f *testing.F) {
	for _, fields := range []map[string]any{mp4Fields(nil), hlsFields(nil), mp4Fields(map[string]any{"audio": nil}),
		hlsFields(map[string]any{"width": 10, "height": 20})} {
		f.Add(body(f, fields))
	}
	for _, s := range []string{`{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","x":NaN}`, `[`, `{"type":"hls"}`, "\xff", ""} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		p, err := ParsePreview(in)
		if err != nil {
			var e *token.Error
			if !errors.As(err, &e) || e.Status != 503 || strings.Contains(err.Error(), "{") {
				t.Fatalf("error %v", err)
			}
			if p.MP4URL() != "" || !p.Expires().IsZero() {
				t.Fatal("a refused answer holds data")
			}
			return
		}
		if len(in) > MaxBody {
			t.Fatal("over the cap accepted")
		}
		if e := p.Expires(); e.Nanosecond() != 0 || e.Location() != time.UTC || e.Year() < 1 {
			t.Fatalf("expires %v", e)
		}
		if u := p.MP4URL(); u != "" {
			if _, ok := ssrf.ParseVideoURL(u); !ok || len(u) > MaxURL {
				t.Fatalf("kept an unusable url %q", u)
			}
			if fmt.Sprint(p)+fmt.Sprintf("%+v%#v", p, p) != strings.Repeat("source.[redacted]", 3) {
				t.Fatal("preview formats its contents")
			}
		}
		if m, ok := p.Master(); ok != (m != "") || (ok && !masterPattern.MatchString(m)) {
			t.Fatalf("master %q", m)
		}
		src := p.Source(nil)
		if src.URL != p.MP4URL() || src.Audio != p.Audio() || !src.Expires.Equal(p.Expires()) || src.HLS != nil {
			t.Fatal("Source differs from the Preview")
		}
		v1, err := p.V1Source()
		if (err == nil) != (p.MP4URL() != "") || (err != nil && status(t, err) != 404) || (err == nil && v1.URL != p.MP4URL()) {
			t.Fatalf("V1Source %v", err)
		}
		again, err2 := ParsePreview(in)
		if err2 != nil || again.MP4URL() != p.MP4URL() || again.Narrow() != p.Narrow() || !again.Expires().Equal(p.Expires()) {
			t.Fatal("parsing is not deterministic")
		}
	})
}

var (
	localLine = regexp.MustCompile(`\A(?:#EXTM3U|#EXT-X-VERSION:[1-9][0-9]?|#EXT-X-TARGETDURATION:(?:[1-9]|[12][0-9]|30)|` +
		`#EXT-X-MEDIA-SEQUENCE:[0-9]{1,10}|#EXT-X-PLAYLIST-TYPE:VOD|#EXT-X-INDEPENDENT-SEGMENTS|#EXT-X-DISCONTINUITY|` +
		`#EXT-X-ENDLIST|#EXTINF:[0-9]{1,2}(?:\.[0-9]{1,9})?,|#EXT-X-MAP:URI="[va]/i"|[va]/(?:0|[1-9][0-9]{0,3}))\z`)
	upstreamPath = regexp.MustCompile(`\A/api/v1/trailer/stream/[A-Za-z0-9_-]{1,128}/[A-Za-z0-9._~/-]+\z`)
)

func checkAction(t *testing.T, st *State, act Action, token string) {
	t.Helper()
	root := hls.StreamRoot(token)
	switch act.Kind {
	case Master:
		if !strings.HasPrefix(string(act.Body), "#EXTM3U\n#EXT-X-VERSION:3\n") || strings.Contains(string(act.Body), token) {
			t.Fatalf("master:\n%s", act.Body)
		}
	case Playlist:
		lines := strings.Split(string(act.Body), "\n")
		if lines[len(lines)-1] != "" || len(lines) > 2*hls.MaxSegments+16 {
			t.Fatalf("playlist shape")
		}
		for _, l := range lines[:len(lines)-1] {
			if !localLine.MatchString(l) {
				t.Fatalf("local playlist line %q", l)
			}
		}
		if strings.Contains(string(act.Body), token) {
			t.Fatal("playlist leaks the stream token")
		}
	case LoadPlaylist, Segment:
		p := act.Fetch.Path()
		if !strings.HasPrefix(p, root) || !upstreamPath.MatchString(p) || strings.Contains(p, "..") || strings.Contains(p, "//") ||
			strings.HasSuffix(p, "/") || act.Fetch.Track() != act.Track {
			t.Fatalf("request %q for stream %q", p, root)
		}
		if act.Kind == Segment && st != nil {
			found := false
			for _, k := range st.SegmentKeys(act.Track) {
				found = found || k == act.Fetch.Key()
			}
			if !found {
				t.Fatalf("key %q is not in the plan %v", act.Fetch.Key(), st.SegmentKeys(act.Track))
			}
		}
		if fmt.Sprintf("%v %+v %#v %s", act.Fetch, act.Fetch, act.Fetch, act.Fetch) != strings.TrimSpace(strings.Repeat("source.[redacted] ", 4)) {
			t.Fatal("request formats its contents")
		}
	default:
		t.Fatalf("kind %d", act.Kind)
	}
}

var routeNames = []string{"m.m3u8", "v.m3u8", "a.m3u8", "v/i", "a/i", "v/0", "v/1", "v/23", "v/24", "a/0", "a/3", "v/9999", "v/10000", "x"}

func FuzzStateFlow(f *testing.F) {
	read := func(name string) []byte { b, _ := os.ReadFile("testdata/" + name + ".m3u8"); return b }
	f.Add(read("master"), read("video"), read("audio"))
	f.Add(read("master-dubbed"), []byte(initPlaylist), read("audio"))
	f.Add([]byte(silentMaster), read("video"), []byte(""))
	f.Add([]byte(strings.Replace(silentMaster, "seg/9", "../../x", 1)), read("video"), read("audio"))
	f.Fuzz(func(t *testing.T, master, videoPlaylist, audioPlaylist []byte) {
		st, err := OfferHLS(masterPath, master)
		if err != nil {
			var r *Refused
			if !errors.As(err, &r) || !reasons[r.Reason] || err.Error() != "source: refused: "+r.Reason {
				t.Fatalf("error %q", err)
			}
			return
		}
		if len(master) > hls.MaxBody {
			t.Fatal("over the cap accepted")
		}
		for _, in := range []struct {
			track string
			body  []byte
		}{{"v", videoPlaylist}, {"a", audioPlaylist}} {
			next, err := st.WithPlaylist(in.track, in.body)
			if err != nil {
				var r *Refused
				if !errors.As(err, &r) || !reasons[r.Reason] {
					t.Fatalf("error %q", err)
				}
				if next != nil {
					t.Fatal("a refusal returned a state")
				}
				continue
			}
			if next == st {
				t.Fatal("state mutated in place")
			}
			if keys := st.SegmentKeys(in.track); keys != nil {
				t.Fatalf("the earlier state grew keys %v", keys)
			}
			if len(next.SegmentKeys(in.track)) == 0 || len(next.SegmentKeys(in.track)) > hls.MaxSegments+1 {
				t.Fatalf("keys %v", next.SegmentKeys(in.track))
			}
			st = next
		}
		for _, name := range routeNames {
			act, err := st.Route(name)
			if err != nil {
				if !errors.Is(err, ErrNotFound) {
					t.Fatal(err)
				}
				continue
			}
			checkAction(t, st, act, "u0pstreamttttttttttttttttttttttt")
		}
		if _, err := st.Master(); err != nil {
			t.Fatal(err)
		}
	})
}

func FuzzRouteName(f *testing.F) {
	for _, n := range routeNames {
		f.Add(n)
	}
	f.Add("v/１")
	f.Add("v/0\x00")
	read := func(name string) []byte { b, _ := os.ReadFile("testdata/" + name + ".m3u8"); return b }
	base, err := OfferHLS(masterPath, read("master"))
	if err != nil {
		f.Fatal(err)
	}
	st, _ := base.WithPlaylist("v", read("video"))
	st, _ = st.WithPlaylist("a", []byte(initPlaylist))
	f.Fuzz(func(t *testing.T, name string) {
		act, err := st.Route(name)
		if err != nil {
			if !errors.Is(err, ErrNotFound) {
				t.Fatal(err)
			}
			return
		}
		checkAction(t, st, act, "u0pstreamttttttttttttttttttttttt")
		switch act.Kind {
		case Segment:
			if act.Fetch.Key() != name {
				t.Fatalf("name %q answered by key %q", name, act.Fetch.Key())
			}
		case Playlist:
			if name != act.Track+".m3u8" {
				t.Fatalf("name %q", name)
			}
		case Master:
			if name != "m.m3u8" {
				t.Fatalf("name %q", name)
			}
		}
	})
}
