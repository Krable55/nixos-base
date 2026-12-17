package hls

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

var head = []string{"#EXTM3U", "#EXT-X-TARGETDURATION:8"}

func vod(lines ...string) []byte { return vodWith(head, []string{"#EXT-X-ENDLIST"}, lines...) }

func vodWith(h, end []string, lines ...string) []byte {
	all := append(append(append([]string{}, h...), lines...), end...)
	return []byte(strings.Join(all, "\n") + "\n")
}

func parse(body []byte, track string) (Playlist, error) {
	return Media(body, root+"seg/48", tok, track)
}

func repeat(n int, lines ...string) []string {
	var out []string
	for i := 0; i < n; i++ {
		out = append(out, lines...)
	}
	return out
}

func TestH6FixturesRewrittenToLocalIndicesOnly(t *testing.T) {
	for _, c := range []struct {
		name, track, base string
		first             int
	}{{"video", "v", "seg/48", 60}, {"audio", "a", "seg/43", 84}} {
		body := fixture(t, c.name)
		got, err := Media(body, root+c.base, tok, c.track)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Segments) != 24 || got.HasInit || got.Init != "" {
			t.Fatalf("%s: %d segments init=%q", c.name, len(got.Segments), got.Init)
		}
		for i, s := range got.Segments {
			if s != fmt.Sprintf("%sseg/%d", root, c.first+i) {
				t.Errorf("segment %d = %q", i, s)
			}
		}
		expected := strings.Split(string(body), "\n")
		index := 0
		for i, line := range expected {
			if line != "" && !strings.HasPrefix(line, "#") {
				expected[i] = fmt.Sprintf("%s/%d", c.track, index)
				index++
			}
		}
		if got.Text != strings.Join(expected, "\n") {
			t.Errorf("%s: text\n%s", c.name, got.Text)
		}
	}
}

func TestH6UnknownTagsCommentsAndTitlesAreDropped(t *testing.T) {
	body := vodWith([]string{"#EXTM3U", "#EXT-X-VERSION:6", "#EXT-X-TARGETDURATION:8", "#EXT-X-MEDIA-SEQUENCE:0",
		"#EXT-X-PLAYLIST-TYPE:VOD", "#EXT-X-INDEPENDENT-SEGMENTS", "#EXT-X-KEY:METHOD=NONE", "#SECRET"}, []string{"#EXT-X-ENDLIST"},
		`#EXT-X-MAP:URI="init"`, "# seg secret", `#EXT-X-DATERANGE:ID="seg"`, "#EXTINF:4.5,SECRET TITLE", "#EXT-X-DISCONTINUITY", "7")
	got, err := parse(body, "v")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"#EXTM3U", "#EXT-X-VERSION:6", "#EXT-X-TARGETDURATION:8", "#EXT-X-MEDIA-SEQUENCE:0", "#EXT-X-PLAYLIST-TYPE:VOD",
		"#EXT-X-INDEPENDENT-SEGMENTS", `#EXT-X-MAP:URI="v/i"`, "#EXTINF:4.5,", "#EXT-X-DISCONTINUITY", "v/0", "#EXT-X-ENDLIST", ""}
	if got.Text != strings.Join(want, "\n") {
		t.Errorf("text = %q", got.Text)
	}
	if !got.HasInit || got.Init != root+"seg/init" || len(got.Segments) != 1 || got.Segments[0] != root+"seg/7" {
		t.Errorf("init=%q/%v segments=%v", got.Init, got.HasInit, got.Segments)
	}
	for _, leak := range []string{"SECRET", "secret", "DATERANGE", "seg secret"} {
		if strings.Contains(got.Text, leak) {
			t.Errorf("leaked %q", leak)
		}
	}
}

func TestH7Refusals(t *testing.T) {
	one := []string{"#EXTINF:4,", "1"}
	for n, lines := range map[int][]string{1: one, 1000: repeat(1000, "#EXTINF:0.9,", "1"), 30: repeat(30, "#EXTINF:30,", "1")} {
		if got, err := parse(vod(lines...), "v"); err != nil || len(got.Segments) != n {
			t.Errorf("%d segments: %v (%d)", n, err, len(got.Segments))
		}
	}
	cat := func(parts ...[]string) []string {
		var out []string
		for _, p := range parts {
			out = append(out, p...)
		}
		return out
	}
	bad := map[string][]byte{
		"live":            vodWith(head, nil, one...),
		"encrypted":       vod(cat([]string{`#EXT-X-KEY:METHOD=AES-128,URI="k"`}, one)...),
		"unparsed key":    vod(cat([]string{"#EXT-X-KEY:junk"}, one)...),
		"byte range":      vod(cat([]string{"#EXT-X-BYTERANGE:10@0"}, one)...),
		"bare byte range": vod(cat([]string{"#EXT-X-BYTERANGE"}, one)...),
		"map byte range":  vod(cat([]string{`#EXT-X-MAP:URI="i",BYTERANGE="10@0"`}, one)...),
		"two maps":        vod(cat([]string{`#EXT-X-MAP:URI="i"`}, one, []string{`#EXT-X-MAP:URI="j"`}, one)...),
		"map without URI": vod(cat([]string{"#EXT-X-MAP:X=1"}, one)...),
		"too many":        vod(repeat(1001, "#EXTINF:0.5,", "1")...),
		"too long":        vod(cat(repeat(30, "#EXTINF:30,", "1"), []string{"#EXTINF:1,", "1"})...),
		"long segment":    vod("#EXTINF:30.1,", "1"),
		"bad duration":    vod("#EXTINF:nan,", "1"),
		"no comma":        vod("#EXTINF:4", "1"),
		"no duration":     vod("1"),
		"no URI":          vod("#EXTINF:4,"),
		"twice":           vod(cat([]string{"#EXTINF:4,"}, one)...),
		"empty":           vod(),
		"no target":       vodWith([]string{"#EXTM3U"}, []string{"#EXT-X-ENDLIST"}, one...),
		"long target":     vodWith([]string{"#EXTM3U", "#EXT-X-TARGETDURATION:31"}, []string{"#EXT-X-ENDLIST"}, one...),
		"bad version":     vod(cat([]string{"#EXT-X-VERSION:x"}, one)...),
		"bad sequence":    vod(cat([]string{"#EXT-X-MEDIA-SEQUENCE:-1"}, one)...),
		"bad URI":         vod("#EXTINF:4,", "https://h/x"),
		"after the end":   append(vod(one...), "#EXTINF:4,\n2\n"...),
		"utf-8":           append(vod(one...), 0xff),
		"nul":             append(vod(one...), 0),
		"magic":           vod(one...)[1:],
		"oversize":        append(vod(one...), []byte(strings.Repeat("#"+strings.Repeat("x", 99)+"\n", 700))...),
	}
	for name, body := range bad {
		var r *Refused
		if got, err := parse(body, "v"); !errors.As(err, &r) || got.Text != "" || got.Segments != nil || got.HasInit {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}

func TestMediaEmitsOnlyLocalNamesAndFixedTags(t *testing.T) {
	got, err := parse(vod(`#EXT-X-MAP:URI="init.mp4"`, "#EXTINF:4.5,title with https://evil.test", "../seg/x.ts"), "a")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSuffix(got.Text, "\n"), "\n") {
		ok := strings.HasPrefix(line, "#EXT") || line == "a/0"
		if !ok || strings.ContainsAny(line, "?#@ \\") && !strings.HasPrefix(line, "#EXT") {
			t.Errorf("unexpected line %q", line)
		}
	}
	if strings.Contains(got.Text, "evil") || strings.Contains(got.Text, "init.mp4") || strings.Contains(got.Text, "x.ts") {
		t.Errorf("upstream text leaked: %q", got.Text)
	}
}

func TestMediaRefusesBadTrack(t *testing.T) {
	for _, track := range []string{"", "x", "vv", "v/", "a\n", "../v"} {
		if got, err := parse(vod("#EXTINF:4,", "1"), track); err == nil {
			t.Errorf("track %q accepted: %q", track, got.Text)
		}
	}
}

func TestGoldenMedia(t *testing.T) {
	ok, refused := 0, 0
	for i, c := range loadGolden(t).Media {
		body := unhex(t, c.Hex)
		got, err := Media(body, c.Path, tok, c.Track)
		if (err == nil) != c.OK {
			t.Errorf("#%d err=%v python ok=%v (%s) body=%.200q", i, err, c.OK, c.Reason, body)
			continue
		}
		if err != nil {
			refused++
			var r *Refused
			if !errors.As(err, &r) || r.Reason != c.Reason && !(len(body) > MaxBody) {
				t.Errorf("#%d reason %v, python %q", i, err, c.Reason)
			}
			continue
		}
		ok++
		wantInit := ""
		if c.Init != nil {
			wantInit = *c.Init
		}
		if got.Text != c.Text || strings.Join(got.Segments, "|") != strings.Join(c.Segments, "|") || got.Init != wantInit || got.HasInit != (c.Init != nil) {
			t.Errorf("#%d got %+v\nwant text %q segs %d init %v", i, got, c.Text, len(c.Segments), c.Init)
		}
	}
	if ok < 400 || refused < 400 {
		t.Errorf("exercised %d accepted, %d refused", ok, refused)
	}
}
