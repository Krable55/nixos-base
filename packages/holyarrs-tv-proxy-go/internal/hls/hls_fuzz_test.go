package hls

import (
	"regexp"
	"strings"
	"testing"
)

func seedMedia(f *testing.F) {
	g := loadGolden(f)
	for i, c := range g.Media {
		if i%11 == 0 && len(c.Hex) < 4000 {
			f.Add(unhex(f, c.Hex), c.Path, c.Track)
		}
	}
}

func FuzzSelectMaster(f *testing.F) {
	f.Add(fixture(f, "master"))
	f.Add(fixture(f, "master-dubbed"))
	g := loadGolden(f)
	for i, c := range g.Masters {
		if i%5 == 0 {
			f.Add(unhex(f, c.Hex))
		}
	}
	grammar := regexp.MustCompile(`^#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-INDEPENDENT-SEGMENTS\n(?:#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="a",NAME="Audio",DEFAULT=YES,AUTOSELECT=YES,URI="a\.m3u8"\n)?` +
		`#EXT-X-STREAM-INF:BANDWIDTH=[1-9][0-9]{0,8},RESOLUTION=[1-9][0-9]{0,3}x[1-9][0-9]{0,3},CODECS="avc1\.[0-9A-Fa-f]{6},mp4a\.40\.(?:2|5|29)"(?:,AUDIO="a")?\nv\.m3u8\n$`)
	f.Fuzz(func(t *testing.T, body []byte) {
		c, ok := Select(body)
		if !ok {
			if c != (Choice{}) {
				t.Fatalf("no choice but %+v", c)
			}
			return
		}
		if c.Height < Lowest || c.Height > Highest || c.Width > MaxWidth || !landscape(c.Width, c.Height) ||
			c.Bandwidth < 1 || c.Bandwidth > MaxBandwidth || c.Video == "" || strings.HasPrefix(c.Video, "#") {
			t.Fatalf("choice out of bounds: %s", describe(c))
		}
		if c.SeparateAudio != (c.AudioURI != "") {
			t.Fatalf("audio flag: %s", describe(c))
		}
		text, err := Master(c)
		if err != nil || !grammar.MatchString(text) {
			t.Fatalf("master %q, %v", text, err)
		}
	})
}

func FuzzMedia(f *testing.F) {
	f.Add(fixture(f, "video"), root+"seg/48", "v")
	f.Add(fixture(f, "audio"), root+"seg/43", "a")
	seedMedia(f)
	line := regexp.MustCompile(`^(?:#EXTM3U|#EXT-X-VERSION:[1-9][0-9]?|#EXT-X-TARGETDURATION:(?:[1-9]|[12][0-9]|30)|#EXT-X-MEDIA-SEQUENCE:[0-9]{1,10}|` +
		`#EXT-X-PLAYLIST-TYPE:VOD|#EXT-X-INDEPENDENT-SEGMENTS|#EXT-X-DISCONTINUITY|#EXT-X-ENDLIST|#EXTINF:[0-9]{1,2}(?:\.[0-9]{1,9})?,|` +
		`#EXT-X-MAP:URI="[va]/i"|[va]/(?:0|[1-9][0-9]{0,2}))$`)
	f.Fuzz(func(t *testing.T, body []byte, path, track string) {
		p, err := Media(body, path, tok, track)
		if err != nil {
			var r *Refused
			if !asRefused(err, &r) || r.Reason == "" || strings.ContainsAny(r.Reason, "\n\"") {
				t.Fatalf("error %v", err)
			}
			if p.Text != "" || p.Segments != nil || p.Init != "" || p.HasInit {
				t.Fatalf("refused but returned %+v", p)
			}
			return
		}
		if len(p.Segments) == 0 || len(p.Segments) > MaxSegments {
			t.Fatalf("%d segments", len(p.Segments))
		}
		for _, s := range append(append([]string{}, p.Segments...), p.Init) {
			if s == "" && !p.HasInit {
				continue
			}
			if !strings.HasPrefix(s, StreamRoot(tok)) || dotSegment(s) || strings.Contains(s, "//") || strings.ContainsAny(s, "?#%\\@ ") {
				t.Fatalf("path %q escapes", s)
			}
		}
		if !strings.HasSuffix(p.Text, "\n") {
			t.Fatalf("text %q", p.Text)
		}
		count := 0
		for _, l := range strings.Split(strings.TrimSuffix(p.Text, "\n"), "\n") {
			if !line.MatchString(l) {
				t.Fatalf("line %q is outside the emitted grammar", l)
			}
			if strings.HasPrefix(l, track+"/") && l != track+"/i" && !strings.HasPrefix(l, "#") {
				count++
			}
		}
		if count != len(p.Segments) {
			t.Fatalf("%d local names for %d segments", count, len(p.Segments))
		}
	})
}

func FuzzResolve(f *testing.F) {
	g := loadGolden(f)
	for _, c := range g.Resolve {
		f.Add(c.Base, c.Ref)
	}
	f.Fuzz(func(t *testing.T, base, ref string) {
		got, err := Resolve(base, ref, tok)
		if err != nil {
			if got != "" {
				t.Fatalf("error with %q", got)
			}
			return
		}
		if !strings.HasPrefix(got, StreamRoot(tok)) || len(got) == len(StreamRoot(tok)) || dotSegment(got) ||
			strings.Contains(got, "//") || strings.HasSuffix(got, "/") || strings.ContainsAny(got, "?#%\\@ :;") {
			t.Fatalf("%q + %q -> %q", base, ref, got)
		}
	})
}

func FuzzAttributes(f *testing.F) {
	f.Add(`TYPE=AUDIO,GROUP-ID="a",URI="seg/1"`)
	f.Add(`A="x",B=,C=1,`)
	f.Fuzz(func(t *testing.T, text string) {
		attrs, ok := attributes(text)
		if !ok && attrs != nil {
			t.Fatal("attributes on failure")
		}
		for k, v := range attrs {
			if k == "" || len(k) > 64 || strings.ContainsAny(v, "\r\n") {
				t.Fatalf("%q=%q", k, v)
			}
		}
	})
}

// dotSegment reports a "." or ".." path segment (a name that merely contains dots is fine).
func dotSegment(p string) bool {
	for _, s := range strings.Split(p, "/") {
		if s == "." || s == ".." {
			return true
		}
	}
	return false
}
