package text

import (
	"strings"
	"testing"
)

var privateCases = []struct {
	in      string
	private bool
}{
	{"A Quiet Place", false},
	{"Spider-Man: No Way Home", false},
	{"Se7en", false},
	{"Mr. Robot", false},
	{"", false},
	{"see http://x", true},
	{"https://example.com", true},
	{"ftp://x", true},
	{"WWW.example.com", true},
	{"www.", true},
	{"hak_abcdef", true},
	{"HAK_abcdef", true},
	{"xhak_abc", false},
	{"api/v1", true},
	{"a@b", true},
	{"@", true},
	{"localhost", true},
	{"LocalHost:80", true},
	{"localhosts", false},
	{"printer.local", true},
	{"nas.LAN", true},
	{"x.internal", true},
	{"x.internals", false},
	{"1.2.3.4", true},
	{"ip 192.168.50.36 here", true},
	{"1.2.3", false},
	{"1.2.3.", false},
	{"١.٢.٣.٤", true}, // Arabic-Indic digits: Python \d is Unicode
	{"a.com/path", true},
	{"a.b/", false},
	{"a.bc/", true},
	{"1.5/10", false},
	{"Bearer abc", true},
	{"bearer\tabc", true},
	{"bearer abc", true},
	{"bearer abc", true},
	{"bearer\x1cabc", true},
	{"bearers", false},
	{"key=1", true},
	{"Token: x", true},
	{"secret = x", true},
	{"password:x", true},
	{"SIG=1", true},
	{"key", false},
	{"key :", true},
	{"monkey: business", true}, // no word boundary before key
	{"sig :", true},
	{"abcdefghij0123456789abcdefghij0123456789", true},
	{"abcdefghijabcdefghijabcdefghijabcdefghij", false}, // 40 letters, no digit
	{strings.Repeat("a", 39) + "1", true},
	{strings.Repeat("a", 38) + "1", false},
	{"1" + strings.Repeat("a", 39), true},
	{strings.Repeat("a", 45) + "-" + strings.Repeat("b", 3), false},
	{strings.Repeat("-", 40) + "9", true},
	{strings.Repeat("a", 40) + "٣", true}, // lookahead digit may be non-ASCII
	{strings.Repeat("a", 39) + "٣", false},
	{strings.Repeat("a", 20) + "1" + strings.Repeat("b", 19), true},
	{strings.Repeat("a", 10) + "1" + " " + strings.Repeat("b", 40), false},
	{"KEY=1", true},               // Kelvin sign folds to k under (?i)
	{".\u0131nternal", true},      // dotless i folds to i in Python (?i)
	{".\u0130nternal", true},      // capital dotted I lowercases to i
	{"\u017f\u017fecret=1", true}, // long s folds to s
	{strings.Repeat("\u017f", 40) + "1", true},
	{"xhak_\u0130" + strings.Repeat("a", 9) + "1" + strings.Repeat("b", 30), true},
}

func TestPrivateMatchesPythonContract(t *testing.T) {
	for _, c := range privateCases {
		if got := Private(c.in); got != c.private {
			t.Errorf("Private(%q) = %v, want %v", c.in, got, c.private)
		}
	}
}

func TestPublicOmitsPrivateTextWhole(t *testing.T) {
	if got := Public("Visit www.x.com now", 100); got != "" {
		t.Errorf("Public kept private text: %q", got)
	}
	// The scan runs before the cut: private text beyond the limit still omits the whole.
	long := strings.Repeat("a ", 20) + "http://x"
	if got := Public(long, 10); got != "" {
		t.Errorf("Public cut before scanning: %q", got)
	}
	if got := Public("  Fine\x00title  ", 100); got != "Fine title" {
		t.Errorf("Public = %q", got)
	}
	if got := Public("Fine title", 4); got != "Fine" {
		t.Errorf("Public = %q", got)
	}
	// Controls cannot hide a pattern: they become spaces, never vanish.
	if got := Public("ht\x00tp://x", 100); got != "" {
		t.Errorf("control split a scheme: %q", got)
	}
}

// A cut can make clean text private (a word boundary appears at the cut). Python
// returns the cut; Go fails closed and omits the whole text instead.
func TestPublicRechecksTheCut(t *testing.T) {
	cases := []struct {
		in    string
		limit int
	}{
		{"localhostx", 9},
		{"see user.internalx", 17},
		{"a bearer x", 7}, // "a bearer" is clean; no trailing space to match
	}
	for _, c := range cases {
		if got := Public(c.in, c.limit); got != "" {
			t.Errorf("Public(%q, %d) = %q, want omitted", c.in, c.limit, got)
		}
	}
	if got := Public("localhostx", 10); got != "localhostx" {
		t.Errorf("uncut text must be kept: %q", got)
	}
}
