package source

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParsePreviewMP4(t *testing.T) {
	p, err := ParsePreview(body(t, mp4Fields(nil)))
	if err != nil {
		t.Fatal(err)
	}
	if p.MP4URL() != videoURL || !p.Audio() || p.Expires().Unix() != goodUnix || p.Narrow() {
		t.Fatalf("got url=%q audio=%v expires=%v narrow=%v", p.MP4URL(), p.Audio(), p.Expires(), p.Narrow())
	}
	if m, ok := p.Master(); ok || m != "" {
		t.Fatalf("an mp4 answer has no master, got %q", m)
	}
	// audio is optional for mp4 as well: HolyArrs omits a false one
	p, err = ParsePreview(body(t, mp4Fields(map[string]any{"audio": nil})))
	if err != nil || p.Audio() || p.MP4URL() != videoURL {
		t.Fatalf("omitted audio: %v %v", p.Audio(), err)
	}
	p, _ = ParsePreview(body(t, mp4Fields(map[string]any{"audio": false})))
	if p.Audio() {
		t.Fatal("audio false")
	}
}

func TestParsePreviewMP4IgnoresHLSFields(t *testing.T) {
	p, err := ParsePreview(body(t, mp4Fields(map[string]any{"mp4_url": mp4URL, "mp4_audio": "yes", "proxy_url": masterURL})))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.Master(); ok {
		t.Fatal("an mp4 answer never carries a master, whatever proxy_url says")
	}
	if p.MP4URL() != videoURL {
		t.Fatal("mp4 reads url, not mp4_url")
	}
}

func TestParsePreviewHLS(t *testing.T) {
	p, err := ParsePreview(body(t, hlsFields(nil)))
	if err != nil {
		t.Fatal(err)
	}
	m, ok := p.Master()
	if !ok || m != masterURL || p.MP4URL() != mp4URL || !p.Audio() || p.Narrow() {
		t.Fatalf("got master=%q url=%q audio=%v narrow=%v", m, p.MP4URL(), p.Audio(), p.Narrow())
	}
	// hls reads mp4_url and mp4_audio, never url and audio
	p, err = ParsePreview(body(t, hlsFields(map[string]any{"url": videoURL, "audio": true, "mp4_url": nil, "mp4_audio": nil})))
	if err != nil || p.MP4URL() != "" || p.Audio() {
		t.Fatalf("hls without mp4: url=%q audio=%v err=%v", p.MP4URL(), p.Audio(), err)
	}
	if m, ok := p.Master(); !ok || m != masterURL {
		t.Fatal("master lost")
	}
}

func TestParsePreviewDropsUnusableSourcesWithoutError(t *testing.T) {
	for name, fields := range map[string]map[string]any{
		"url not video host":    mp4Fields(map[string]any{"url": "https://evil.test/x"}),
		"url http":              mp4Fields(map[string]any{"url": "http://rr3.googlevideo.com/x"}),
		"url not a string":      mp4Fields(map[string]any{"url": 5}),
		"url null":              mp4Fields(map[string]any{"url": nil}),
		"url with space":        mp4Fields(map[string]any{"url": "https://rr3.googlevideo.com/a b"}),
		"url with backslash":    mp4Fields(map[string]any{"url": "https://rr3.googlevideo.com\\@evil.test/"}),
		"url with userinfo":     mp4Fields(map[string]any{"url": "https://u@rr3.googlevideo.com/x"}),
		"url too long":          mp4Fields(map[string]any{"url": "https://rr3.googlevideo.com/" + strings.Repeat("a", MaxURL)}),
		"hls mp4_url not video": hlsFields(map[string]any{"mp4_url": "https://evil.test/x"}),
	} {
		p, err := ParsePreview(body(t, fields))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if p.MP4URL() != "" {
			t.Errorf("%s: kept %q", name, p.MP4URL())
		}
	}
	for name, fields := range map[string]map[string]any{
		"master off origin":   hlsFields(map[string]any{"proxy_url": "https://evil.test/api/v1/trailer/stream/x/manifest.m3u8"}),
		"master wrong name":   hlsFields(map[string]any{"proxy_url": "/api/v1/trailer/stream/abc/other.m3u8"}),
		"master with query":   hlsFields(map[string]any{"proxy_url": masterURL + "?x=1"}),
		"master bad token":    hlsFields(map[string]any{"proxy_url": "/api/v1/trailer/stream/a.b/manifest.m3u8"}),
		"master empty token":  hlsFields(map[string]any{"proxy_url": "/api/v1/trailer/stream//manifest.m3u8"}),
		"master long token":   hlsFields(map[string]any{"proxy_url": "/api/v1/trailer/stream/" + strings.Repeat("a", 129) + "/manifest.m3u8"}),
		"master newline":      hlsFields(map[string]any{"proxy_url": masterURL + "\n"}),
		"master not a string": hlsFields(map[string]any{"proxy_url": []string{masterURL}}),
		"master absent":       hlsFields(map[string]any{"proxy_url": nil}),
	} {
		p, err := ParsePreview(body(t, fields))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if m, ok := p.Master(); ok {
			t.Errorf("%s: kept master %q", name, m)
		}
	}
	long := strings.Repeat("a", 128)
	p, err := ParsePreview(body(t, hlsFields(map[string]any{"proxy_url": "/api/v1/trailer/stream/" + long + "/manifest.m3u8"})))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.Master(); !ok {
		t.Fatal("128-character token is allowed")
	}
}

func TestParsePreviewRefuses503(t *testing.T) {
	good := body(t, mp4Fields(nil))
	cases := map[string][]byte{
		"empty": {}, "brace": []byte("{"), "array": []byte("[]"), "null": []byte("null"), "string": []byte(`"x"`),
		"number": []byte("5"), "bad utf8": []byte("\xff"), "bom": append([]byte("\xef\xbb\xbf"), good...),
		"deep":               []byte(strings.Repeat("[", 60000)),
		"nested ok but deep": []byte(`{"type":"mp4","expires_at":"` + goodStamp + `","x":` + strings.Repeat("[", MaxDepth+1) + strings.Repeat("]", MaxDepth+1) + `}`),
		"trailing":           append(append([]byte{}, good...), ' ', '{'),
		"two docs":           append(append([]byte{}, good...), good...),
		"no type":            body(t, mp4Fields(map[string]any{"type": nil})),
		"type webm":          body(t, mp4Fields(map[string]any{"type": "webm"})),
		"type MP4":           body(t, mp4Fields(map[string]any{"type": "MP4"})),
		"type list":          body(t, mp4Fields(map[string]any{"type": []string{"mp4"}})),
		"type num":           body(t, mp4Fields(map[string]any{"type": 1})),
		"audio str":          body(t, mp4Fields(map[string]any{"audio": "yes"})),
		"audio 1":            body(t, mp4Fields(map[string]any{"audio": 1})),
		"audio nul":          []byte(`{"type":"mp4","url":"` + videoURL + `","expires_at":"` + goodStamp + `","audio":null}`),
		"mp4_audio":          body(t, hlsFields(map[string]any{"mp4_audio": "yes"})),
		"no expiry":          body(t, mp4Fields(map[string]any{"expires_at": nil})),
		"exp num":            body(t, mp4Fields(map[string]any{"expires_at": 5})),
		"exp soon":           body(t, mp4Fields(map[string]any{"expires_at": "soon"})),
		"exp month":          body(t, mp4Fields(map[string]any{"expires_at": "2027-13-01T00:00:00Z"})),
		"exp local":          body(t, mp4Fields(map[string]any{"expires_at": "2027-01-01T00:00:00"})),
		"too big":            append(append([]byte{}, good[:len(good)-1]...), []byte(`,"pad":"`+strings.Repeat("a", MaxBody)+`"}`)...),
	}
	for name, in := range cases {
		_, err := ParsePreview(in)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if status(t, err) != 503 {
			t.Errorf("%s: status %d", name, status(t, err))
		}
	}
}

func TestParsePreviewBodyCapBoundary(t *testing.T) {
	good := body(t, mp4Fields(nil))
	pad := func(n int) []byte {
		return append(append([]byte{}, good...), []byte(strings.Repeat(" ", n-len(good)))...)
	}
	if _, err := ParsePreview(pad(MaxBody)); err != nil {
		t.Fatalf("exactly the cap: %v", err)
	}
	if _, err := ParsePreview(pad(MaxBody + 1)); err == nil || status(t, err) != 503 {
		t.Fatalf("one over the cap: %v", err)
	}
}

func TestParsePreviewMatchesPythonJSONQuirks(t *testing.T) {
	ok := func(name, doc string) Preview {
		t.Helper()
		p, err := ParsePreview([]byte(doc))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return p
	}
	// duplicate keys: the last one wins
	p := ok("dup", `{"type":"hls","type":"mp4","url":"`+videoURL+`","expires_at":"`+goodStamp+`"}`)
	if p.MP4URL() != videoURL {
		t.Fatal("last duplicate wins")
	}
	// bare NaN / Infinity are valid to Python's json and are ignored in unread fields
	ok("nan", `{"type":"mp4","expires_at":"`+goodStamp+`","x":NaN,"y":[Infinity,-Infinity]}`)
	// ...but a string that spells them is just a string
	ok("nan in string", `{"type":"mp4","expires_at":"`+goodStamp+`","x":"NaN"}`)
	// a NaN in an audio field is not a bool
	if _, err := ParsePreview([]byte(`{"type":"mp4","expires_at":"` + goodStamp + `","audio":NaN}`)); err == nil {
		t.Fatal("audio NaN accepted")
	}
	// surrogate escapes and the like are only text
	ok("surrogate", `{"type":"mp4","expires_at":"`+goodStamp+`","x":"\ud800"}`)
	// whitespace around the document
	ok("space", " \t\r\n{\"type\":\"mp4\",\"expires_at\":\""+goodStamp+"\"}\n ")
	// keys are case sensitive
	if _, err := ParsePreview([]byte(`{"Type":"mp4","expires_at":"` + goodStamp + `"}`)); err == nil {
		t.Fatal("key case")
	}
}

func TestNarrow(t *testing.T) {
	for _, tc := range []struct {
		w, h   any
		narrow bool
	}{
		{1280, 720, false}, {1080, 1920, true}, {720, 1280, true}, {1080, 720, false}, // exactly 3:2
		{1079, 720, true}, {1, 1, true}, {5, 3, false}, {3, 2, false}, {2999, 2000, true},
		{0, 1920, false}, {-1080, 1920, false}, {1080, 0, false}, {1080, -5, false},
		{json.RawMessage("1080.0"), 1920, false}, {1080, 1920.5, false}, {"1080", 1920, false}, {nil, 1920, false}, {1080, nil, false},
		{true, 1920, false}, {1080, true, false},
		{"huge", "huge", false},
	} {
		f := hlsFields(map[string]any{"width": tc.w, "height": tc.h})
		p, err := ParsePreview(body(t, f))
		if err != nil {
			t.Fatalf("%v: %v", tc, err)
		}
		if p.Narrow() != tc.narrow {
			t.Errorf("width %v height %v: narrow=%v want %v", tc.w, tc.h, p.Narrow(), tc.narrow)
		}
	}
	// the mp4 kind carries the same flag
	if p, _ := ParsePreview(body(t, mp4Fields(map[string]any{"width": 10, "height": 20}))); !p.Narrow() {
		t.Fatal("mp4 narrow")
	}
	// integers past int64 compare exactly
	p, err := ParsePreview([]byte(`{"type":"mp4","expires_at":"` + goodStamp + `","width":100000000000000000000000,"height":10000000000000000000000}`))
	if err != nil || p.Narrow() {
		t.Fatalf("big landscape: %v %v", p.Narrow(), err)
	}
	p, _ = ParsePreview([]byte(`{"type":"mp4","expires_at":"` + goodStamp + `","width":14999999999999999999999,"height":10000000000000000000000}`))
	if !p.Narrow() {
		t.Fatal("big narrow")
	}
	// -0, 1e3 and 1.0 are not ints in Python
	for _, lit := range []string{"1e3", "1.0", "-0", "1E2"} {
		p, _ := ParsePreview([]byte(`{"type":"mp4","expires_at":"` + goodStamp + `","width":` + lit + `,"height":50000}`))
		if p.Narrow() {
			t.Errorf("width %s is not an int", lit)
		}
	}
}
