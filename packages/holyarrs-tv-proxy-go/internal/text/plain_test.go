package text

import "testing"

func TestUnitsCountsUTF16(t *testing.T) {
	cases := map[string]int{"": 0, "abc": 3, "é": 1, "☃": 1, "😀": 2, "a😀b": 4}
	for in, want := range cases {
		if got := Units(in); got != want {
			t.Errorf("Units(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestPlainTextLimitsWithoutSplittingPairs(t *testing.T) {
	cases := []struct {
		in    string
		limit int
		want  string
	}{
		{"hello", 5, "hello"},
		{"hello", 3, "hel"},
		{"hello", 0, ""},
		{"a😀b", 1, "a"},
		{"a😀b", 2, "a"}, // the pair would end at unit 3: dropped whole
		{"a😀b", 3, "a😀"},
		{"a😀b", 4, "a😀b"},
		{"😀", 1, ""},
		{"ab  cd", 3, "ab"}, // trailing space after the cut is trimmed
		{"ab cd", 4, "ab c"},
	}
	for _, c := range cases {
		if got := PlainText(c.in, c.limit); got != c.want {
			t.Errorf("PlainText(%q, %d) = %q, want %q", c.in, c.limit, got, c.want)
		}
	}
}

func TestPlainTextControlsBecomeSpacesAndEdgesAreTrimmed(t *testing.T) {
	cases := []struct{ in, want string }{
		{"a\x00b", "a b"},
		{"a\tb\nc", "a b c"},
		{"\x1b[31mred", "[31mred"},
		{"  padded  ", "padded"},
		{"\u0085x\u0085", "x"},
		{"a​b", "a​b"}, // PlainText keeps format characters; see NormalizeTerm
		{"a\x7fb", "a b"},
		{"a\u0080b", "a b"},
	}
	for _, c := range cases {
		if got := PlainText(c.in, 100); got != c.want {
			t.Errorf("PlainText(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestPlainTextDropsInvalidUTF8LikeSurrogates(t *testing.T) {
	// Python drops category Cs (lone surrogates). Go strings hold them as invalid
	// UTF-8 (including CESU-style ED A0 80); those bytes are dropped too, never repaired.
	cases := []struct{ in, want string }{
		{"a\xedb", "ab"},
		{"a\xed\xa0\x80b", "ab"},
		{"a\xff\xfeb", "ab"},
		{"a�b", "a�b"}, // a real U+FFFD is valid text
	}
	for _, c := range cases {
		if got := PlainText(c.in, 100); got != c.want {
			t.Errorf("PlainText(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
