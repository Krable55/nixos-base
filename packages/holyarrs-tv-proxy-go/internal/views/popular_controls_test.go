package views

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
)

// T6g: newpop.plain folds whitespace before plain_text turns each control character into a space,
// so a numeric reference that decodes to a C1 control (&#x81; &#x8d; &#x8f; &#x90; &#x9d;, which
// Python's html.unescape keeps) leaves a run of spaces in the answer. Go keeps that Python
// behaviour byte for byte. The rows were produced by the unchanged Python modules (pinned 3.14.6,
// -I -B); see .swarm/evidence/T6g.
func TestPopularPlainControlReferencesMatchPython(t *testing.T) {
	for _, c := range []struct {
		in    string
		limit int
		want  string
	}{
		{"0&#X81 0", 9, "0  0"},
		{"0&#x81;0", 9, "0 0"},
		{"a &#x8d; b", 9, "a   b"},
		{"a &#x8f; b", 9, "a   b"},
		{"a &#x90; b", 9, "a   b"},
		{"a &#x9d; b", 9, "a   b"},
		{"a &#x81;&#x8d; b", 9, "a    b"},
		{"a &#x80; b", 9, "a \u20ac b"},
		{"a &#x85; b", 9, "a \u2026 b"},
		{"a &#13; b", 9, "a b"},
		{"a &#0; b", 9, "a \ufffd b"},
		{"a &#1; b", 9, "a b"},
		{"a &#x7f; b", 9, "a b"},
		{"a &#x9f; b", 9, "a \u0178 b"},
		{"a &#x82; b", 9, "a \u201a b"},
		{"a\u0081 b", 9, "a b"},
		{"a \u0001 b", 9, "a b"},
		{"a\u007f b", 9, "a b"},
		{"a\u0085b", 9, "a b"},
		{"a&Tab;b", 9, "a b"},
		{"a &#x81;", 9, "a"},
		{"&#x81; a", 9, "a"},
		{"&#x81;", 9, ""},
		{"a &amp;#x81; b", 9, "a   b"},
		{"a &amp;amp;#x81; b", 9, "a   b"},
		{"a &lt;b&gt;&#x81;&lt;/b&gt; b", 9, "a   b"},
		{"a\u001cb", 9, "a b"},
		{"a &#x1c; b", 9, "a b"},
		{"a \u0000 b", 9, "a b"},
		{"0&#X81 0", 3, "0"},
		{"0&#x81;0", 3, "0 0"},
		{"a &#x81;&#x8d; b", 3, "a"},
		{"a &#x81;", 3, "a"},
		{"&#x81; a", 3, "a"},
		{"&#x81;", 3, ""},
		{"a &amp;#x81; b", 3, "a"},
		{"a &amp;amp;#x81; b", 3, "a"},
		{"a &lt;b&gt;&#x81;&lt;/b&gt; b", 3, "a"},
	} {
		if got := popularPlain(c.in, c.limit); got != c.want {
			t.Errorf("popularPlain(%q, %d) = %q, python %q", c.in, c.limit, got, c.want)
		}
	}
}

// The fuzz engine's T6d crasher stays in the seed corpus and replays as a normal case.
func TestPopularPlainT6dCorpusEntryIsKept(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("testdata", "fuzz", "FuzzBnewPopularPlain", "eda1660dae78302c"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "go test fuzz v1\nstring(\"0&#X81 0\")\nint(-9)\n"; string(body) != want {
		t.Fatalf("corpus entry changed: %q", body)
	}
	if got := popularPlain("0&#X81 0", 9); got != "0  0" {
		t.Fatalf("popularPlain = %q, python \"0  0\"", got)
	}
}

// popularControlSpaced is whether a run of spaces in popularPlain's answer is Python's: only a
// control character left in the folded text can put two spaces side by side.
func popularControlSpaced(s string) bool {
	return strings.ContainsFunc(popularFold(s), func(r rune) bool { return unicode.Is(unicode.Cc, r) })
}

func TestPopularControlSpaced(t *testing.T) {
	for in, want := range map[string]bool{"0&#X81 0": true, "a &amp;#x8d; b": true, "a  b": false, "a\x81 b": false, "a &#x85; b": false, "a &#13; b": false} {
		if got := popularControlSpaced(in); got != want {
			t.Errorf("popularControlSpaced(%q) = %v", in, got)
		}
	}
}
