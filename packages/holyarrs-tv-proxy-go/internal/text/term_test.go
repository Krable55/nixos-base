package text

import (
	"errors"
	"strings"
	"testing"
)

func TestDecodeTermNormalizes(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"ab", "ab"},
		{"The%20Matrix", "The Matrix"},
		{"a%20%20%20b", "a b"},
		{"%20%20ab%20%20", "ab"},
		{"caf%C3%A9", "café"},
		{"cafe%CC%81", "café"}, // NFD input composes to NFC
		{"a%00b", "a b"},       // control becomes a space
		{"a%09b%0Ac", "a b c"},
		{"a%E2%80%8Bb", "a b"}, // U+200B ZERO WIDTH SPACE is Cf: becomes a space
		{"a%EF%BB%BFb", "a b"}, // U+FEFF
		{"a%C2%ADb", "a b"},    // U+00AD SOFT HYPHEN is Cf
		{"a%E2%80%AEb", "a b"}, // U+202E right-to-left override is Cf
		{"a%C2%A0b", "a b"},    // NBSP is whitespace
		{"a%E3%80%80b", "a b"}, // ideographic space
		{"%E2%98%83%E2%98%83", "☃☃"},
		{"%F0%9F%98%80", "\U0001F600"}, // 2 units
		{"a.b!c~d*e'f(g)h-i_j", "a.b!c~d*e'f(g)h-i_j"},
		{"%41%42", "AB"},
		{"%e2%98%83a", "☃a"},
	}
	for _, c := range cases {
		got, err := DecodeTerm(c.raw)
		if err != nil || got != c.want {
			t.Errorf("DecodeTerm(%q) = %q, %v; want %q", c.raw, got, err, c.want)
		}
	}
}

func TestDecodeTermRejects(t *testing.T) {
	cases := []string{
		"a",                                // 1 unit
		"%20a%20",                          // 1 unit after trimming
		"%00%00",                           // only controls
		"%E2%80%8B%E2%80%8B",               // only format characters
		"%FF%FE",                           // invalid UTF-8
		"%C3",                              // truncated sequence
		"%ED%A0%80ab",                      // encoded lone surrogate (CESU): invalid in strict UTF-8
		"%C0%AF",                           // overlong
		"%F4%90%80%80",                     // above U+10FFFF
		"a%2",                              // bad escape
		"a%zz",                             // bad escape
		"a%",                               // dangling percent
		strings.Repeat("a", 65),            // 65 units
		strings.Repeat("%F0%9F%98%80", 33), // 66 units: pairs count twice
	}
	for _, raw := range cases {
		if got, err := DecodeTerm(raw); !errors.Is(err, ErrBadTerm) {
			t.Errorf("DecodeTerm(%q) = %q, %v; want ErrBadTerm", raw, got, err)
		}
	}
}

func TestDecodeTermUnitBounds(t *testing.T) {
	if got, err := DecodeTerm(strings.Repeat("a", 64)); err != nil || len(got) != 64 {
		t.Errorf("64 units should pass: %q %v", got, err)
	}
	if got, err := DecodeTerm(strings.Repeat("%F0%9F%98%80", 32)); err != nil || Units(got) != 64 {
		t.Errorf("64 units of pairs should pass: %q %v", got, err)
	}
	if _, err := DecodeTerm("a%F0%9F%98%80"); err != nil {
		t.Errorf("3 units should pass: %v", err)
	}
	// Normalization can shorten: 66 raw units of NFD compose to 33.
	if got, err := DecodeTerm(strings.Repeat("e%CC%81", 33)); err != nil || Units(got) != 33 {
		t.Errorf("NFD run: %q %v", got, err)
	}
	// The bound is on the normalized term, so a decomposed run that composes past 64 is rejected on the result only.
	if _, err := DecodeTerm(strings.Repeat("e%CC%81", 65)); err == nil {
		t.Errorf("65 composed units should fail")
	}
}

func TestNormalizeTermIsExactForPlainText(t *testing.T) {
	got, err := NormalizeTerm("  Tom ​\t Hanks ")
	if err != nil || got != "Tom Hanks" {
		t.Errorf("NormalizeTerm = %q, %v", got, err)
	}
	if _, err := NormalizeTerm("a\xed\xa0\x80"); !errors.Is(err, ErrBadTerm) {
		t.Errorf("invalid UTF-8 must be rejected, not repaired: %v", err)
	}
}
