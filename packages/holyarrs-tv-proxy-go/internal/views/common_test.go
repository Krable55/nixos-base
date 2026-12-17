package views

import (
	"encoding/json"
	"strings"
	"testing"
)

func mustDecode(t testing.TB, s string) any {
	t.Helper()
	v, err := Decode([]byte(s))
	if err != nil {
		t.Fatalf("Decode(%q): %v", s, err)
	}
	return v
}

func TestDecodeKeepsNumbersExactAndRejectsTrailingData(t *testing.T) {
	v := mustDecode(t, `{"a":12345678901234567890,"b":1.0}`).(map[string]any)
	if v["a"] != json.Number("12345678901234567890") || v["b"] != json.Number("1.0") {
		t.Fatalf("numbers not kept as json.Number: %#v", v)
	}
	for _, bad := range []string{``, `{"a":1} x`, `{"a":1}{"b":2}`, `{`, `[1,]`, `NaN`} {
		if _, err := Decode([]byte(bad)); err == nil {
			t.Errorf("Decode(%q) succeeded", bad)
		}
	}
}

func TestAsIntIsPythonInt(t *testing.T) {
	ok := map[string]int64{"0": 0, "-0": 0, "7": 7, "-7": -7, "2020": 2020, "9223372036854775807": 1<<63 - 1}
	for in, want := range ok {
		got, isInt := asInt(json.Number(in))
		if !isInt || got != want {
			t.Errorf("asInt(%s) = %d, %v", in, got, isInt)
		}
	}
	// Python reads these as float, bool or non-numbers: never an int.
	for _, in := range []any{json.Number("1.0"), json.Number("1e2"), json.Number("1E2"), json.Number("-1.5"), true, false,
		"7", nil, float64(7), []any{}, map[string]any{}, json.Number(""), json.Number("01"), json.Number("+1")} {
		if _, isInt := asInt(in); isInt {
			t.Errorf("asInt(%#v) is an int", in)
		}
	}
	// Past int64 the value saturates: sign and magnitude order are all callers use.
	if got, isInt := asInt(json.Number("99999999999999999999999")); !isInt || got != 1<<63-1 {
		t.Errorf("big positive = %d, %v", got, isInt)
	}
	if got, isInt := asInt(json.Number("-99999999999999999999999")); !isInt || got != -1<<63 {
		t.Errorf("big negative = %d, %v", got, isInt)
	}
}

func TestArtworkMatchesTheUpstreamAllowlistOnly(t *testing.T) {
	cases := map[string]string{
		"https://image.tmdb.org/t/p/w342/AbC_-9.jpg":           "/img/t/w342/AbC_-9.jpg",
		"https://image.tmdb.org/t/p/original/x.webp":           "/img/t/original/x.webp",
		"https://image.tmdb.org/t/p/h632/x.png":                "/img/t/h632/x.png",
		"/api/v1/artwork/tmdb/w780/card.jpg":                   "/img/t/w780/card.jpg",
		"/api/v1/artwork/poster.1.2.jpeg":                      "/img/c/poster.1.2.jpeg",
		"/api/v1/artwork/a.jpg":                                "/img/c/a.jpg",
		"https://image.tmdb.org/t/p/w342/x.gif":                "",
		"https://image.tmdb.org/t/p/w343/x.jpg":                "",
		"http://image.tmdb.org/t/p/w342/x.jpg":                 "",
		"https://image.tmdb.org/t/p/w342/x.jpg?k=1":            "",
		"https://image.tmdb.org/t/p/w342/x.jpg\n":              "",
		"https://evil.example/t/p/w342/x.jpg":                  "",
		"/api/v1/artwork/tmdb/w780/../x.jpg":                   "",
		"/api/v1/artwork/a.b.c.d.e.jpg":                        "",
		"/api/v1/artwork/" + strings.Repeat("a", 101) + ".jpg": "",
		"": "",
	}
	for in, want := range cases {
		if got := artwork(in); got != want {
			t.Errorf("artwork(%q) = %q, want %q", in, got, want)
		}
	}
	for _, in := range []any{nil, 5, json.Number("1"), []any{"x"}, map[string]any{}} {
		if got := artwork(in); got != "" {
			t.Errorf("artwork(%#v) = %q", in, got)
		}
	}
}

func TestResizeReplacesTheTMDBSizeOnly(t *testing.T) {
	if got := resize("/img/t/w342/a.jpg", "w780"); got != "/img/t/w780/a.jpg" {
		t.Errorf("resize = %q", got)
	}
	if got := resize("/img/c/a.jpg", "w780"); got != "/img/c/a.jpg" {
		t.Errorf("cache art resized: %q", got)
	}
}

func TestTokenAndMark(t *testing.T) {
	for in, want := range map[any]string{"new_season": "new_season", "a": "a", "": "", "UPPER": "", "has space": "",
		strings.Repeat("a", 32): strings.Repeat("a", 32), strings.Repeat("a", 33): "", 5: "", nil: "", "a-b": ""} {
		if got := token(in); got != want {
			t.Errorf("token(%#v) = %q, want %q", in, got, want)
		}
	}
	marks := []struct {
		raw  string
		want string
	}{
		{`{"in_library":true}`, "available"},
		{`{"owned_on":["plex"]}`, "available"},
		{`{"owned_on":[]}`, ""},
		{`{"owned_on":"plex"}`, ""},
		{`{"in_library":"true"}`, ""},
		{`{"in_library":1}`, ""},
		{`{"ask":{"state":"asked"}}`, "requested"},
		{`{"ask":{"state":"approved"}}`, "requested"},
		{`{"ask":{"state":"turned_down"}}`, "declined"},
		{`{"ask":{"state":"available"}}`, "available"},
		{`{"ask":{"state":"other"}}`, ""},
		{`{"ask":{"state":5}}`, ""},
		{`{"ask":"asked"}`, ""},
		{`{"ask":null}`, ""},
		{`{"in_library":false,"ask":{"state":"asked"}}`, "requested"},
		{`{"in_library":true,"ask":{"state":"turned_down"}}`, "available"},
	}
	for _, c := range marks {
		if got := mark(mustDecode(t, c.raw).(map[string]any)); got != c.want {
			t.Errorf("mark(%s) = %q, want %q", c.raw, got, c.want)
		}
	}
}

func TestObjectsKeepsOnlyJSONObjects(t *testing.T) {
	got := objects(mustDecode(t, `[{"a":1},1,"x",null,[],{"b":2}]`))
	if len(got) != 2 || got[0]["a"] != json.Number("1") || got[1]["b"] != json.Number("2") {
		t.Errorf("objects = %#v", got)
	}
	for _, in := range []any{nil, "x", map[string]any{"a": 1}, json.Number("1")} {
		if got := objects(in); len(got) != 0 {
			t.Errorf("objects(%#v) = %#v", in, got)
		}
	}
}

func TestSummaryCutsBetweenWords(t *testing.T) {
	long := strings.Repeat("word ", 100)
	// 319 units end exactly after the 64th word, so nothing more is dropped.
	if got := summary(long); got != strings.TrimSpace(strings.Repeat("word ", 64))+"\u2026" {
		t.Errorf("summary(long) = %q (%d)", got, len(got))
	}
	// The cut falls inside a word: that word is dropped whole.
	mid := strings.Repeat("word ", 63) + "wordy more"
	if got := summary(mid); got != strings.TrimSpace(strings.Repeat("word ", 63))+"\u2026" {
		t.Errorf("summary(mid) = %q (%d)", got, len(got))
	}
	short := "A short plot."
	if got := summary(short); got != short {
		t.Errorf("short = %q", got)
	}
	exact := strings.Repeat("a", 320)
	if got := summary(exact); got != exact {
		t.Errorf("exactly 320 units changed: %d", len(got))
	}
	over := strings.Repeat("a", 321)
	if got := summary(over); got != strings.Repeat("a", 319)+"…" {
		t.Errorf("unbroken 321 = %d units", len(got))
	}
	// The cut falls on a space: nothing more is dropped.
	spaced := strings.Repeat("a", 319) + " tail words"
	if got := summary(spaced); got != strings.Repeat("a", 319)+"…" {
		t.Errorf("space at cut = %q", got)
	}
	// Astral characters count two units and are never split.
	astral := strings.Repeat("\U0001F600", 200)
	if got := summary(astral); got != strings.Repeat("\U0001F600", 159)+"…" {
		t.Errorf("astral cut = %d runes", len([]rune(got)))
	}
	for _, in := range []any{nil, 5, []any{"x"}} {
		if got := summary(in); got != "" {
			t.Errorf("summary(%#v) = %q", in, got)
		}
	}
	if got := summary("a\x00b\u0085c"); got != "a b c" {
		t.Errorf("controls = %q", got)
	}
}

func TestTileTarget(t *testing.T) {
	cases := []struct {
		home string
		raw  string
		want string // encoded Target, or "null"
	}{
		{"movies", `{"category":"cozy"}`, `{"type":"movies","cat":"cozy"}`},
		{"all", `{"category":"cozy-2","genre":5}`, `{"type":"all","cat":"cozy-2"}`},
		{"movies", `{"category":"Cozy","genre":28}`, `{"type":"movies","genre":28}`},
		{"movies", `{"category":"","genre":28}`, `{"type":"movies","genre":28}`},
		{"movies", `{"category":"` + strings.Repeat("a", 41) + `"}`, `null`},
		{"movies", `{"genre":0}`, `null`},
		{"movies", `{"genre":1000000}`, `null`},
		{"movies", `{"genre":999999}`, `{"type":"movies","genre":999999}`},
		{"movies", `{"genre":1.0}`, `null`},
		{"movies", `{"genre":true}`, `null`},
		{"movies", `{"genre":"28"}`, `null`},
		{"movies", `{"mood":"cozy","category":"cozy"}`, `null`},
		{"movies", `{"mood":"","category":"cozy"}`, `{"type":"movies","cat":"cozy"}`},
		{"all", `{"genre":28,"kind":"movie"}`, `{"type":"movies","genre":28}`},
		{"all", `{"genre":28,"kind":"show"}`, `{"type":"shows","genre":28}`},
		{"all", `{"genre":28,"kind":"show","both":true}`, `{"type":"all","genre":28}`},
		{"all", `{"genre":28,"both":true}`, `{"type":"all","genre":28}`},
		{"all", `{"genre":28,"both":"yes","kind":"x"}`, `null`},
		{"all", `{"genre":28}`, `null`},
		{"shows", `{"genre":28,"kind":"movie"}`, `{"type":"shows","genre":28}`},
		{"shows", `{}`, `null`},
	}
	for _, c := range cases {
		got := tileTarget(c.home, mustDecode(t, c.raw).(map[string]any))
		body, _ := json.Marshal(got)
		if string(body) != c.want {
			t.Errorf("tileTarget(%s, %s) = %s, want %s", c.home, c.raw, body, c.want)
		}
	}
}

func TestPictureUsesW780(t *testing.T) {
	raw := mustDecode(t, `{"backdrop":"https://image.tmdb.org/t/p/w1280/tile.jpg"}`).(map[string]any)
	if got := picture(raw); got != "/img/t/w780/tile.jpg" {
		t.Errorf("picture = %q", got)
	}
	if got := picture(map[string]any{"backdrop": "https://evil.example/x.jpg"}); got != "" {
		t.Errorf("picture(evil) = %q", got)
	}
	if got := picture(map[string]any{}); got != "" {
		t.Errorf("picture(none) = %q", got)
	}
}

func TestTileKey(t *testing.T) {
	cases := map[string]string{"Cozy Night!": "cozy-night", "  --a__b--  ": "a__b", "ÄÖ": "", "Zoë": "zo", "a/b": "a-b", "": ""}
	for in, want := range cases {
		if got := tileKey(in); got != want {
			t.Errorf("tileKey(%q) = %q, want %q", in, got, want)
		}
	}
}
