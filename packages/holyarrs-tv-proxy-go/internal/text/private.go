package text

import (
	"regexp"
	"strings"
	"unicode"
)

// Words that may hold an address or a credential. This is the Python PRIVATE
// pattern with Unicode-aware classes: \d is \p{Nd} and \s is the Unicode white
// space set. RE2's \b is ASCII-only, which can only add matches next to non-ASCII
// letters, never lose one, so the difference fails closed.
var privatePattern = regexp.MustCompile(`(?i)` +
	`://|www\.|\bhak_|api/|@|\blocalhost\b|\.(?:local|lan|internal)\b` +
	`|(?:\p{Nd}{1,3}\.){3}\p{Nd}{1,3}` +
	`|[a-z0-9-]\.[a-z]{2,}/` +
	`|\bbearer[\t-\r\x1c-\x1f\x85\p{Z}]` +
	`|(?:key|token|secret|password|sig)[\t-\r\x1c-\x1f\x85\p{Z}]*[=:]`)

// Python's (?i) also equates these with ASCII letters; RE2 does not.
var asciiFold = strings.NewReplacer("\u0130", "i", "\u0131", "i", "\u017f", "s", "\u212a", "k")

// Private reports whether s may hold an address or a credential.
func Private(s string) bool {
	s = asciiFold.Replace(s)
	return privatePattern.MatchString(s) || longToken(s)
}

func isTokenRune(r rune) bool {
	return r == '_' || r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
}

func isLetterRune(r rune) bool { return isTokenRune(r) && !(r >= '0' && r <= '9') }

// longToken is (?=[A-Za-z_-]*\d)[A-Za-z0-9_-]{40,}: RE2 has no lookahead. A match
// is a start with 40 token characters ahead whose first non-letter is a digit
// (any Unicode digit, as Python's \d).
//
// For a maximal token run of 40 or more, the run's first rune is such a start iff
// one is: inside the run the only non-letters are ASCII digits, so the first
// non-letter from the run start is the run's first ASCII digit, or else the rune
// just past the run. A run therefore matches iff it holds an ASCII digit or is
// followed by a Unicode digit. One pass, linear in len(s). Ranging over the string
// decodes an invalid byte to U+FFFD, as []rune does: neither token nor digit.
func longToken(s string) bool {
	n, digit := 0, false // current run length in runes; it holds an ASCII digit
	for _, r := range s {
		if isTokenRune(r) {
			n++
			digit = digit || r >= '0' && r <= '9'
			continue
		}
		if n >= 40 && (digit || unicode.IsDigit(r)) {
			return true
		}
		n, digit = 0, false
	}
	return n >= 40 && digit
}

// Public is PlainText(s, limit), or "" if the whole text may be private. The cut is
// checked again: ending a word can make clean text private ("localhostx" cut to
// "localhost"), which Python lets through and this fails closed on.
func Public(s string, limit int) string {
	if Private(PlainText(s, JSONUnits)) {
		return ""
	}
	cut := PlainText(s, limit)
	if Private(cut) {
		return ""
	}
	return cut
}
