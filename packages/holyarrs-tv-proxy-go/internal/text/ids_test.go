package text

import (
	"regexp"
	"strings"
	"testing"
)

func TestLowerMatchesPythonCompatibleMapping(t *testing.T) {
	cases := map[string]string{
		"The Matrix": "the matrix",
		"İ":          "i̇",   // dotted capital I
		"ΑΣ":         "ας",   // final sigma
		"ΑΣ Β":       "ας β", // final sigma before a space
		"Σ":          "σ",
		"K":          "k", // Kelvin sign
		"ǅ":          "ǆ",
		"ß":          "ß",
	}
	for in, want := range cases {
		if got := Lower(in); got != want {
			t.Errorf("Lower(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTileHueMatchesOracle(t *testing.T) {
	cases := map[string]string{
		"The Matrix":       "#9f1d35",
		"":                 "#b3123e",
		"Ünïcode":          "#2c7a7b",
		"İstanbul":         "#d0202a",
		"ΑΣ":               "#3f6a8a",
		"Σ":                "#c0263f",
		"\U0001f600 smile": "#c2410c",
		"Kelvin":           "#d0202a",
		"ǅ":                "#9f1d35",
		"aaa":              "#c0263f",
		"Breaking Bad":     "#b91c1c",
		"日本語":              "#c0263f",
		"ß":                "#c0263f",
		"ﬁ":                "#d0202a",
	}
	for in, want := range cases {
		if got := TileHue(in); got != want {
			t.Errorf("TileHue(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestSlugAndRowID(t *testing.T) {
	cases := []struct{ in, row string }{
		{"trending", "trending"},
		{"np_watching", "np_watching"},
		{"Top 10!", "top-10-bfd38d038e"},
		{"  ", "row-6c179f21e6"},
		{"_x", "x-a01e47cb4c"},
		{"a--", "a-c2203cb9e7"},
		{"ÀB", "b-120ce7b164"},
		{"Ünïcode", "n-code-00b24be80c"},
		{strings.Repeat("x", 80), strings.Repeat("x", 53) + "-d929cdeea7"},
		{"a b", "a-b-c8687a08aa"},
		{"a/b:c", "a-b:c-3b07f80ca1"},
		{"日本", "row-cf2abf0c5b"},
		{"a_b:c-d", "a_b:c-d"},
		{"-a", "a-c274891790"},
		{strings.Repeat("A", 70), strings.Repeat("a", 53) + "-01d3a18763"},
	}
	valid := regexp.MustCompile(`^[a-z0-9][a-z0-9_:-]{0,63}$`)
	for _, c := range cases {
		got := RowID(c.in)
		if got != c.row {
			t.Errorf("RowID(%q) = %q, want %q", c.in, got, c.row)
		}
		if !valid.MatchString(got) {
			t.Errorf("RowID(%q) = %q is not a valid id", c.in, got)
		}
	}
	if got := Slug("Hello, World_1:2"); got != "hello-world_1:2" {
		t.Errorf("Slug = %q", got)
	}
	if got := Slug(strings.Repeat("a", 100)); len(got) != 64 {
		t.Errorf("Slug length = %d", len(got))
	}
}

func TestTileIDNumbersDuplicates(t *testing.T) {
	x64 := strings.Repeat("x", 64)
	cases := []struct {
		wanted, kind string
		taken        []string
		want         string
	}{
		{"Action", "genre", nil, "action"},
		{"Action", "genre", []string{"action"}, "action-2"},
		{"Action", "genre", []string{"action", "action-2"}, "action-3"},
		{"", "genre", nil, "genre"},
		{"!!", "mood", []string{"mood"}, "mood-2"},
		{x64, "k", []string{x64}, strings.Repeat("x", 62) + "-2"},
		{x64, "k", []string{x64, strings.Repeat("x", 62) + "-2"}, strings.Repeat("x", 62) + "-3"},
	}
	for _, c := range cases {
		taken := map[string]bool{}
		for _, id := range c.taken {
			taken[id] = true
		}
		if got := TileID(c.wanted, c.kind, taken); got != c.want {
			t.Errorf("TileID(%q, %q, %v) = %q, want %q", c.wanted, c.kind, c.taken, got, c.want)
		}
	}
}
