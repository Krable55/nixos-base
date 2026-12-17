package source

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"holyarrs-tv-proxy-go/internal/hls"
)

// The limits are written out here as numbers so that a changed constant is seen.
func TestLimitsAreExactly(t *testing.T) {
	if MaxBody != 65536 || MaxURL != 8192 || MaxDepth != 32 {
		t.Fatalf("MaxBody=%d MaxURL=%d MaxDepth=%d", MaxBody, MaxURL, MaxDepth)
	}
	good := body(t, mp4Fields(nil))
	pad := func(n int) []byte { return append(append([]byte{}, good...), strings.Repeat(" ", n-len(good))...) }
	if _, err := ParsePreview(pad(65536)); err != nil {
		t.Fatalf("65536 bytes: %v", err)
	}
	if _, err := ParsePreview(pad(65537)); err == nil {
		t.Fatal("65537 bytes accepted")
	}
	prefix := "https://rr3.googlevideo.com/"
	for n, keep := range map[int]bool{8192: true, 8193: false, 8191: true} {
		u := prefix + strings.Repeat("a", n-len(prefix))
		p, err := ParsePreview(body(t, mp4Fields(map[string]any{"url": u})))
		if err != nil || (p.MP4URL() == u) != keep {
			t.Errorf("url of %d bytes: kept=%v err=%v", n, p.MP4URL() == u, err)
		}
	}
	nest := func(n int) []byte {
		return []byte(`{"type":"mp4","expires_at":"` + goodStamp + `","x":` + strings.Repeat("[", n-1) + strings.Repeat("]", n-1) + `}`)
	}
	if _, err := ParsePreview(nest(32)); err != nil {
		t.Fatalf("depth 32: %v", err)
	}
	if _, err := ParsePreview(nest(33)); err == nil {
		t.Fatal("depth 33 accepted")
	}
	// depth counts nesting, not brackets: many siblings, and brackets inside strings, are free
	flat := `{"type":"mp4","expires_at":"` + goodStamp + `","x":[` + strings.Repeat("[],", 100) + `[]],"y":"` + strings.Repeat("[", 100) + `"}`
	if _, err := ParsePreview([]byte(flat)); err != nil {
		t.Fatalf("siblings: %v", err)
	}
	escaped := `{"type":"mp4","expires_at":"` + goodStamp + `","x":"\"` + strings.Repeat("[", 100) + `\\","y":"\\"}`
	if _, err := ParsePreview([]byte(escaped)); err != nil {
		t.Fatalf("escaped quote ends the string early: %v", err)
	}
	if _, err := ParsePreview([]byte(`{"type":"mp4","expires_at":"` + goodStamp + `","x":"abc`)); err == nil {
		t.Fatal("unterminated string")
	}
}

func TestMasterNameIsExact(t *testing.T) {
	p, err := ParsePreview(body(t, hlsFields(map[string]any{"proxy_url": "/api/v1/trailer/stream/abc/manifestXm3u8"})))
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := p.Master(); ok {
		t.Fatalf("kept %q", m)
	}
	if _, err := OfferHLS("/api/v1/trailer/stream/abc/manifestXm3u8", []byte(silentMaster)); err == nil {
		t.Fatal("OfferHLS took a path ParsePreview drops")
	}
}

func TestZeroValuesAreEmpty(t *testing.T) {
	var r Request
	if r.Path() != "" || r.Track() != "" || r.Init() || r.Index() != -1 || r.Key() != "" {
		t.Fatalf("zero Request: %q %q %v %d %q", r.Path(), r.Track(), r.Init(), r.Index(), r.Key())
	}
	var s State // not nil, but never built
	if _, err := s.Route("m.m3u8"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if s.Width() != 0 || s.Audio() || s.SeparateAudio() {
		t.Fatal("zero State")
	}
	if (Action{}).Kind == Master || (Action{}).Kind == Playlist || (Action{}).Kind == LoadPlaylist || (Action{}).Kind == Segment {
		t.Fatal("the zero Action looks like a result")
	}
	seen := map[Kind]bool{}
	for _, k := range []Kind{Master, Playlist, LoadPlaylist, Segment} {
		if k == 0 || seen[k] {
			t.Fatalf("kind %d", k)
		}
		seen[k] = true
	}
}

func TestRequestFieldsOfEachKind(t *testing.T) {
	s := fixtureState(t)
	load, _ := s.Route("a.m3u8")
	if f := load.Fetch; f.Key() != "a.m3u8" || f.Index() != -1 || f.Init() || f.Track() != "a" || f.Path() != root+"seg/43" {
		t.Fatalf("playlist request: %q %d %v %q %q", f.Key(), f.Index(), f.Init(), f.Track(), f.Path())
	}
	loaded, err := s.WithPlaylist("a", []byte(initPlaylist))
	if err != nil {
		t.Fatal(err)
	}
	init, _ := loaded.Route("a/i")
	if f := init.Fetch; f.Key() != "a/i" || f.Index() != -1 || !f.Init() || f.Track() != "a" {
		t.Fatalf("init request: %q %d %v", f.Key(), f.Index(), f.Init())
	}
	seg, _ := loaded.Route("a/1")
	if f := seg.Fetch; f.Key() != "a/1" || f.Index() != 1 || f.Init() || f.Track() != "a" {
		t.Fatalf("segment request: %q %d %v", f.Key(), f.Index(), f.Init())
	}
	if (State{}).String() != "source.[redacted]" {
		t.Fatal("String")
	}
}

func TestRedactionMethodsCalledDirectly(t *testing.T) {
	var r redacted
	if r.String() != "source.[redacted]" || r.GoString() != "source.[redacted]" {
		t.Fatalf("%q %q", r.String(), r.GoString())
	}
	p, _ := ParsePreview(body(t, mp4Fields(nil)))
	if p.String() != "source.[redacted]" || p.GoString() != "source.[redacted]" {
		t.Fatal("Preview methods")
	}
	for _, v := range []fmt.Stringer{Request{}, p, fixtureState(t)} {
		if v.String() != "source.[redacted]" {
			t.Fatalf("%T", v)
		}
	}
}

func TestReasonOf(t *testing.T) {
	if got := reasonOf(&hls.Refused{Reason: "duration"}).(*Refused).Reason; got != "duration" {
		t.Fatalf("hls reason lost: %q", got)
	}
	if got := reasonOf(errors.New("SENTINELSIG")).(*Refused).Reason; got != "playlist" {
		t.Fatalf("a foreign error leaked or changed: %q", got)
	}
}

func TestStampLongInputIsRefusedQuickly(t *testing.T) {
	if _, ok := parseStamp("2027-01-15T08:00:00Z" + strings.Repeat("0", 1<<20)); ok {
		t.Fatal("accepted")
	}
	// offsets and Z at the edges of the date range keep their sign
	if got, ok := parseStamp("0001-01-01T00:00:00+00:01"); !ok || got.Unix() != -62135596800-60 {
		t.Fatalf("%v %v", got, ok)
	}
	if got, ok := parseStamp("9999-12-31T23:59:59-00:01"); !ok || got.Unix() != 253402300799+60 {
		t.Fatalf("%v %v", got, ok)
	}
	// each field alone: a date that reads back unchanged, and one that the calendar bends
	for _, bad := range []string{"2027-02-30T00:00:00Z", "2027-12-32T00:00:00Z", "2027-01-15T24:00:00Z", "2027-01-15T23:60:00Z",
		"2027-01-15T23:59:60Z", "2027-04-31T00:00:00Z", "2027-06-31T00:00:00Z", "2027-09-31T00:00:00Z", "2027-11-31T00:00:00Z"} {
		if got, ok := parseStamp(bad); ok {
			t.Errorf("%s accepted as %v", bad, got)
		}
	}
	if _, ok := parseStamp("2027-12-31T23:59:59Z"); !ok {
		t.Fatal("last second of the year")
	}
}

func TestSegmentKeysOfAnUnknownTrack(t *testing.T) {
	s, err := fixtureState(t).WithPlaylist("v", fixture(t, "video"))
	if err != nil {
		t.Fatal(err)
	}
	for _, track := range []string{"x", "", "vv", "V", "a"} {
		if got := s.SegmentKeys(track); got != nil {
			t.Errorf("%q: %v", track, got)
		}
	}
	if len(s.SegmentKeys("v")) != 24 {
		t.Fatal("video keys")
	}
}
