package source

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

// canaries are the private strings that must never come out of formatting, logging or encoding.
var canaries = []string{"SENTINELSIG", "SENTINELMP4", "googlevideo", "SENTINELSTREAMTOKEN", streamToken, "api/v1/trailer", "seg/48", "seg/60"}

func leaks(t *testing.T, what, out string) {
	t.Helper()
	for _, c := range canaries {
		if strings.Contains(out, c) {
			t.Errorf("%s leaks %q: %s", what, c, out)
		}
	}
}

func values(t *testing.T) map[string]any {
	p, err := ParsePreview(body(t, hlsFields(map[string]any{"url": videoURL})))
	if err != nil {
		t.Fatal(err)
	}
	s, _ := fixtureState(t).WithPlaylist("v", fixture(t, "video"))
	act, err := s.Route("v/0")
	if err != nil {
		t.Fatal(err)
	}
	load, _ := fixtureState(t).Route("v.m3u8")
	return map[string]any{
		"Preview": p, "*State": s, "State": *s, "Request": act.Fetch, "Action": act, "Load": load,
		"&Preview": &p, "&Request": &act.Fetch, "[]State": []*State{s}, "map": map[string]any{"s": s, "r": act.Fetch},
		"struct": struct {
			P Preview
			S *State
			R Request
		}{p, s, act.Fetch},
	}
}

func TestFormattingNeverShowsPrivateState(t *testing.T) {
	for name, v := range values(t) {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%10.3v", "%-20s"} {
			leaks(t, name+" "+verb, fmt.Sprintf(verb, v))
		}
		leaks(t, name+" Sprint", fmt.Sprint(v))
		leaks(t, name+" Sprintln", fmt.Sprintln(v))
		b, err := json.Marshal(v)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		leaks(t, name+" json", string(b))
		var buf bytes.Buffer
		slog.New(slog.NewJSONHandler(&buf, nil)).Info("m", "v", v, slog.Any("w", v))
		slog.New(slog.NewTextHandler(&buf, nil)).Info("m", "v", v)
		leaks(t, name+" slog", buf.String())
	}
	for _, name := range []string{"Preview", "*State", "Request"} {
		if got := fmt.Sprintf("%v", values(t)[name]); got != "source.[redacted]" {
			t.Errorf("%s prints %q", name, got)
		}
	}
	if fmt.Sprintf("%#v", values(t)["Preview"]) != "source.[redacted]" || fmt.Sprint(values(t)["*State"]) != "source.[redacted]" {
		t.Error("GoString/String")
	}
	b, _ := json.Marshal(values(t)["Request"])
	if string(b) != `"[redacted]"` {
		t.Errorf("json %s", b)
	}
	txt, err := values(t)["Preview"].(Preview).MarshalText()
	if err != nil || string(txt) != "[redacted]" {
		t.Errorf("MarshalText %q %v", txt, err)
	}
	if got := values(t)["Request"].(Request).LogValue().String(); got != "[redacted]" {
		t.Errorf("LogValue %q", got)
	}
}

func TestErrorsNeverCarryUpstreamText(t *testing.T) {
	var errs []error
	for _, in := range [][]byte{
		body(t, mp4Fields(map[string]any{"expires_at": "SENTINELDATE" + videoURL})),
		body(t, mp4Fields(map[string]any{"type": "SENTINELSIG"})),
		body(t, mp4Fields(map[string]any{"audio": "SENTINELSIG"})),
		[]byte("{SENTINELSIG"), []byte("SENTINELMP4\xff"),
	} {
		_, err := ParsePreview(in)
		errs = append(errs, err)
	}
	for _, master := range []string{
		"SENTINELSIG", strings.Replace(silentMaster, "seg/9", "seg/9 SENTINELSIG", 1),
		strings.Replace(silentMaster, "seg/9", "../../../SENTINELSIG", 1),
		strings.Replace(silentMaster, "seg/9", "https://SENTINELMP4.googlevideo.com/x", 1),
	} {
		_, err := OfferHLS(masterPath, []byte(master))
		errs = append(errs, err)
	}
	_, err := OfferHLS("/api/v1/trailer/stream/SENTINELSTREAMTOKEN/other.m3u8", fixture(t, "master"))
	errs = append(errs, err)
	s := fixtureState(t)
	for _, pl := range []string{
		"SENTINELSIG", "#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXTINF:5.0,\n../../SENTINELSIG\n#EXT-X-ENDLIST\n",
		"#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXT-X-KEY:METHOD=AES-128,URI=\"SENTINELSIG\"\n#EXTINF:5.0,\nseg/1\n#EXT-X-ENDLIST\n",
		"#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXTINF:5.0 SENTINELSIG,\nseg/1\n#EXT-X-ENDLIST\n",
	} {
		_, err := s.WithPlaylist("v", []byte(pl))
		errs = append(errs, err)
	}
	_, err = s.WithPlaylist("SENTINELSIG", nil)
	errs = append(errs, err)
	_, err = s.Route("SENTINELSIG")
	errs = append(errs, err)
	for i, err := range errs {
		if err == nil {
			t.Errorf("case %d accepted", i)
			continue
		}
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q"} {
			leaks(t, fmt.Sprintf("error %d %s", i, verb), fmt.Sprintf(verb, err))
		}
		if strings.Contains(err.Error(), "SENTINEL") || strings.Contains(err.Error(), "googlevideo") {
			t.Errorf("error %d: %v", i, err)
		}
	}
}

func TestPlaylistsNeverCarryUpstreamText(t *testing.T) {
	// upstream comments, titles and unknown tags are dropped, never copied
	hostile := "#EXTM3U\n#EXT-X-VERSION:3\n## SENTINELSIG comment\n#EXT-X-SENTINELSIG:1\n#EXT-X-TARGETDURATION:6\n" +
		"#EXTINF:5.0,SENTINELMP4 title\nseg/1\n#EXT-X-ENDLIST\n"
	s, err := fixtureState(t).WithPlaylist("v", []byte(hostile))
	if err != nil {
		t.Fatal(err)
	}
	r, _ := s.Route("v.m3u8")
	leaks(t, "playlist", string(r.Body))
	if strings.Contains(string(r.Body), "title") || strings.Contains(string(r.Body), "comment") {
		t.Fatalf("copied upstream text:\n%s", r.Body)
	}
	if string(r.Body) != "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:6\n#EXTINF:5.0,\nv/0\n#EXT-X-ENDLIST\n" {
		t.Fatalf("playlist:\n%s", r.Body)
	}
}
