package hls

import (
	"strings"
	"testing"
)

const goldenMaster = `#EXTM3U
#EXT-X-VERSION:3
#EXT-X-INDEPENDENT-SEGMENTS
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="a",NAME="Audio",DEFAULT=YES,AUTOSELECT=YES,URI="a.m3u8"
#EXT-X-STREAM-INF:BANDWIDTH=1169762,RESOLUTION=1280x720,CODECS="avc1.4D401F,mp4a.40.2",AUDIO="a"
v.m3u8
`

func variant(codecs, resolution, bandwidth, uri, extra string) string {
	return "#EXT-X-STREAM-INF:BANDWIDTH=" + bandwidth + ",CODECS=\"" + codecs + "\",RESOLUTION=" + resolution + extra + "\n" + uri + "\n"
}

func v(opts ...string) string { // codecs, resolution, bandwidth, uri, extra
	d := []string{"avc1.4D401F,mp4a.40.2", "1280x720", "1000000", "seg/1", `,AUDIO="g"`}
	copy(d, opts)
	return variant(d[0], d[1], d[2], d[3], d[4])
}

func rendition(uri, group, flags string) string {
	return `#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="` + group + `",NAME="n",URI="` + uri + `"` + flags + "\n"
}

func rend(uri string) string { return rendition(uri, "g", ",DEFAULT=YES,AUTOSELECT=YES") }

func spoken(uri, name, language, flags string) string {
	extra := ""
	if language != "" {
		extra = `,LANGUAGE="` + language + `"`
	}
	return `#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="g",NAME="` + name + `",URI="` + uri + `"` + extra + flags + "\n"
}

func pl(parts ...string) []byte { return []byte("#EXTM3U\n" + strings.Join(parts, "")) }

func chosen(parts ...string) string {
	c, ok := Select(pl(append([]string{rend("seg/9")}, parts...)...))
	if !ok {
		return ""
	}
	return c.Video
}

func sound(renditions ...string) string {
	c, ok := Select(pl(append(renditions, v())...))
	if !ok {
		return "<none>"
	}
	return c.AudioURI
}

func TestH1GoldenMasterFromFixtures(t *testing.T) {
	c, ok := Select(fixture(t, "master"))
	if !ok || c.Video != "seg/48" || c.AudioURI != "seg/43" || c.Width != 1280 || c.Height != 720 || !c.SeparateAudio {
		t.Fatalf("choice = %s", describe(c))
	}
	got, err := Master(c)
	if err != nil || got != goldenMaster {
		t.Fatalf("master = %q, %v", got, err)
	}
}

func TestOriginalAudioOfChosenGroupBeatsDub(t *testing.T) {
	c, ok := Select(fixture(t, "master-dubbed"))
	if !ok || c.Video != "seg/6" || c.AudioURI != "seg/4" {
		t.Fatalf("choice = %s", describe(c))
	}
	if got, _ := Master(c); got != goldenMaster {
		t.Fatalf("master = %q", got)
	}
}

func TestH2WithoutAVCNoChoice(t *testing.T) {
	if chosen(v("vp09.00.31.08,mp4a.40.2"), v("av01.0.05M.08,mp4a.40.2")) != "" {
		t.Error("non-avc chosen")
	}
	for _, codecs := range []string{"avc1.4D401F,vp09.00.31.08,mp4a.40.2", "avc1.4D401F,hvc1.1.6.L93", "avc1.4D40,mp4a.40.2",
		"avc1.4D401F,ac-3", "avc1.4D401F,mp4a.40.34", "mp4a.40.2", "avc1.4d401f,mp4a.40.2 ", " avc1.4D401F,mp4a.40.2"} {
		if got := chosen(v(codecs)); got != "" {
			t.Errorf("%q chose %q", codecs, got)
		}
	}
	for _, codecs := range []string{"avc1.4D401F,mp4a.40.2", "avc1.4d401f,mp4a.40.5", "avc1.4D401F,mp4a.40.29", "mp4a.40.2,avc1.4D401F"} {
		if chosen(v(codecs)) != "seg/1" {
			t.Errorf("%q not chosen", codecs)
		}
	}
}

func TestH3OnlyLandscapeOf360LinesChosen(t *testing.T) {
	mk := func(size, uri string) string { return v("avc1.4D401F,mp4a.40.2", size, "1000000", uri, `,AUDIO="g"`) }
	small, tall, wide := mk("426x240", "seg/small"), mk("360x640", "seg/tall"), mk("640x360", "seg/wide")
	if got := chosen(small, tall, wide); got != "seg/wide" {
		t.Errorf("got %q", got)
	}
	if got := chosen(small, tall); got != "" {
		t.Errorf("got %q", got)
	}
}

func res(size string) string {
	return v("avc1.4D401F,mp4a.40.2", size, "1000000", "seg/1", `,AUDIO="g"`)
}

func TestAspectBoundaries(t *testing.T) {
	for _, s := range []string{"640x360", "854x480", "1280x720", "540x360", "720x480", "1080x720"} {
		if chosen(res(s)) != "seg/1" {
			t.Errorf("%s refused", s)
		}
	}
	for _, s := range []string{"640x480", "960x720", "360x340", "360x360", "360x640", "718x480", "1920x1080", "5000x720", "4097x720",
		"0x720", "01280x720", "1280X720", "640x359", "1280x720x1"} {
		if got := chosen(res(s)); got != "" {
			t.Errorf("%s chose %q", s, got)
		}
	}
	if chosen(res("4096x720")) != "seg/1" { // the width limit is inclusive
		t.Error("4096x720 refused")
	}
}

func TestOrderIsAspectThenHeightThenBandwidth(t *testing.T) {
	mk := func(size, bw, uri string) string { return v("avc1.4D401F,mp4a.40.2", size, bw, uri, `,AUDIO="g"`) }
	if got := chosen(mk("720x480", "1000000", "seg/32"), mk("640x360", "1000000", "seg/169")); got != "seg/169" {
		t.Errorf("aspect: %q", got)
	}
	if got := chosen(mk("640x360", "1000000", "seg/360"), mk("854x480", "1000000", "seg/480")); got != "seg/480" {
		t.Errorf("height: %q", got)
	}
	if got := chosen(mk("1280x720", "900000", "seg/more"), mk("1280x720", "800000", "seg/less")); got != "seg/less" {
		t.Errorf("bandwidth: %q", got)
	}
	if got := chosen(mk("1280x720", "800000", "seg/first"), mk("1280x720", "800000", "seg/second")); got != "seg/first" {
		t.Errorf("tie keeps first: %q", got)
	}
}

func TestLimits(t *testing.T) {
	mk := func(size, bw, extra string) string { return v("avc1.4D401F,mp4a.40.2", size, bw, "seg/1", extra) }
	for _, bad := range []string{mk("1920x1080", "1000000", `,AUDIO="g"`), mk("1280x720", "4000001", `,AUDIO="g"`),
		mk("5000x720", "1000000", `,AUDIO="g"`), mk("1280x720", "1000000", `,AUDIO="g",FRAME-RATE=60.5`),
		mk("1280x720", "1000000", `,AUDIO="g",FRAME-RATE=1e1`), mk("1280x720", "1000000", `,AUDIO="g",FRAME-RATE=999`),
		mk("1280x720", "1000000", `,AUDIO="g",FRAME-RATE=24.`), mk("1280x720", "1000000", `,AUDIO="g",FRAME-RATE=24.1234567`)} {
		if chosen(bad) != "" {
			t.Errorf("accepted %q", bad)
		}
	}
	if chosen(mk("1280x720", "4000000", `,AUDIO="g",FRAME-RATE=60`)) != "seg/1" {
		t.Error("limits are inclusive")
	}
}

func TestDefaultThenAutoselectThenFirst(t *testing.T) {
	plain := rendition("seg/p", "g", "")
	auto := rendition("seg/a", "g", ",AUTOSELECT=YES")
	def := rendition("seg/d", "g", ",DEFAULT=YES")
	if got := sound(plain, auto, def); got != "seg/d" {
		t.Errorf("default: %q", got)
	}
	if got := sound(plain, auto); got != "seg/a" {
		t.Errorf("autoselect: %q", got)
	}
	if got := sound(plain, rendition("seg/q", "g", "")); got != "seg/p" {
		t.Errorf("first: %q", got)
	}
}

func TestOriginalMarkerBeatsEnglishDefaultAndAutoselect(t *testing.T) {
	dub := spoken("seg/en", "English - dubbed-auto", "en-US", ",DEFAULT=YES,AUTOSELECT=YES")
	// A combining mark is not a word character in Python's \w, so it ends the word.
	for _, name := range []string{"Japanese - original", "original", "Japanese (Original)", "ORIGINAL audio", "original\u0301"} {
		if got := sound(dub, spoken("seg/ja", name, "ja", "")); got != "seg/ja" {
			t.Errorf("%q: %q", name, got)
		}
	}
}

func TestOriginalInsideALongerWordIsNoMarker(t *testing.T) {
	for _, name := range []string{"Originals", "unoriginal", "Originalton", "originally dubbed", "non-original", "original_dub", "origin",
		"orİginal", "éoriginal", "original2"} {
		if got := sound(spoken("seg/first", "n", "", ""), spoken("seg/no", name, "", "")); got != "seg/first" {
			t.Errorf("%q: %q", name, got)
		}
	}
}

func TestEnglishBeatsDefaultAndAutoselect(t *testing.T) {
	dub := spoken("seg/de", "German - dubbed-auto", "de-DE", ",DEFAULT=YES,AUTOSELECT=YES")
	for _, l := range []string{"en", "en-US", "en-GB", "EN-us"} {
		if got := sound(dub, spoken("seg/en", "n", l, "")); got != "seg/en" {
			t.Errorf("%q: %q", l, got)
		}
	}
	for _, l := range []string{"eng", "en_US", "fr-en", "enm", ""} {
		if got := sound(dub, spoken("seg/no", "n", l, "")); got != "seg/de" {
			t.Errorf("%q: %q", l, got)
		}
	}
}

func TestOtherGroupAndMalformedRenditionsIgnored(t *testing.T) {
	other := `#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="h",NAME="English - original",URI="seg/other",LANGUAGE="en",DEFAULT=YES` + "\n"
	if got := sound(other, spoken("seg/de", "n", "de", "")); got != "seg/de" {
		t.Errorf("other group: %q", got)
	}
	marked := strings.TrimSuffix(spoken("seg/bad", "English - original", "en", ""), "\n")
	for _, bad := range []string{marked + " junk\n", marked + ",NAME=\"again\"\n", marked + ",X=\"open\n"} {
		if got := sound(bad, spoken("seg/de", "n", "de", "")); got != "seg/de" {
			t.Errorf("%q: %q", bad, got)
		}
	}
}

func TestVariantWithoutUsableAudioSkipped(t *testing.T) {
	if chosen(v("avc1.4D401F,mp4a.40.2", "1280x720", "1000000", "seg/1", `,AUDIO="missing"`)) != "" {
		t.Error("missing group chosen")
	}
	if chosen(v("avc1.4D401F")) != "" || chosen(v("avc1.4D401F", "1280x720", "1000000", "seg/1", "")) != "" {
		t.Error("video-only chosen")
	}
}

func TestMuxedVariantHasNoAudioPlaylist(t *testing.T) {
	c, ok := Select(pl(v("avc1.4D401F,mp4a.40.2", "1280x720", "1000000", "seg/1", "")))
	if !ok || c.SeparateAudio || c.AudioURI != "" {
		t.Fatalf("choice = %s", describe(c))
	}
	text, _ := Master(c)
	if strings.Contains(text, "EXT-X-MEDIA") || strings.Contains(text, "AUDIO") {
		t.Errorf("muxed master mentions audio: %q", text)
	}
}

func TestH8InjectedOrOversizeAttributesRefuseTheVariant(t *testing.T) {
	for _, bad := range []string{
		v("avc1.64001f\\\"\nhttp://x"), v("avc1.64001f\",X=\"y"),
		v("avc1.4D401F,mp4a.40.2", "1280x720", strings.Repeat("9", 40), "seg/1", `,AUDIO="g"`),
		v("avc1.4D401F,mp4a.40.2", "1280x720", "1e6", "seg/1", `,AUDIO="g"`),
		v("avc1.4D401F,mp4a.40.2", "1280x720x1", "1000000", "seg/1", `,AUDIO="g"`),
		v("avc1.4D401F,mp4a.40.2", "1280x720", "1000000", "seg/1", `,AUDIO="g",BANDWIDTH=1`),
		v("avc1.4D401F,mp4a.40.2", "1280x720", "1000000", "seg/1", `,AUDIO="g" junk`),
		v("avc1.4D401F,mp4a.40.2", "1280x720", "1000000", "#EXT-X-ENDLIST", `,AUDIO="g"`),
	} {
		if chosen(bad) != "" {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestH7NotAPlaylistNoChoice(t *testing.T) {
	good := pl(rend("seg/9"), v())
	if _, ok := Select(good); !ok {
		t.Fatal("good master refused")
	}
	for _, bad := range [][]byte{append(append([]byte{}, good...), 0xff), append(append([]byte{}, good...), 0), good[1:], {}, []byte("<html>"),
		append([]byte("\xef\xbb\xbf"), good...), append([]byte{0xc0, 0x80}, good...)} {
		if _, ok := Select(bad); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestMasterRefusesAChoiceItDidNotParse(t *testing.T) {
	good := Choice{Width: 1280, Height: 720, Bandwidth: 1, Codecs: "avc1.4D401F,mp4a.40.2", Video: "seg/1"}
	if _, err := Master(good); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Choice{
		{Width: 1280, Height: 720, Bandwidth: 1, Codecs: "avc1.4D401F,mp4a.40.2\"\nhttp://x", Video: "seg/1"},
		{Width: 0, Height: 720, Bandwidth: 1, Codecs: good.Codecs},
		{Width: 1280, Height: -1, Bandwidth: 1, Codecs: good.Codecs},
		{Width: 1280, Height: 720, Bandwidth: 0, Codecs: good.Codecs},
		{Width: 1280, Height: 720, Bandwidth: 1, Codecs: ""},
		{},
	} {
		if text, err := Master(bad); err == nil || text != "" {
			t.Errorf("%+v -> %q, %v", bad, text, err)
		}
	}
}

func TestGoldenSelectAndMaster(t *testing.T) {
	g := loadGolden(t)
	accepted := 0
	for i, c := range g.Masters {
		body := unhex(t, c.Hex)
		got, ok := Select(body)
		if (c.Choice != nil) != ok {
			t.Errorf("#%d ok=%v python=%v body=%q", i, ok, c.Choice != nil, body)
			continue
		}
		if !ok {
			continue
		}
		accepted++
		want := c.Choice
		wantAudio := ""
		if want.AudioURI != nil {
			wantAudio = *want.AudioURI
		}
		if got.Width != want.Width || got.Height != want.Height || got.Bandwidth != want.Bandwidth || got.Codecs != want.Codecs ||
			got.Video != want.Video || got.AudioURI != wantAudio || got.SeparateAudio != (want.AudioURI != nil) {
			t.Errorf("#%d got %s want %+v body=%q", i, describe(got), *want, body)
			continue
		}
		if text, err := Master(got); err != nil || text != c.Master {
			t.Errorf("#%d master %q (%v) want %q", i, text, err, c.Master)
		}
	}
	if accepted < 500 {
		t.Errorf("only %d accepted cases exercised", accepted)
	}
}
