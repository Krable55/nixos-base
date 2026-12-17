// Package text sanitizes and bounds untrusted text. It is pure: no I/O, clock or
// environment. Anything that might be private is dropped whole (fail closed).
package text

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// JSONUnits is the limit used to strip control characters without cutting.
const JSONUnits = 1 << 22

// Units returns the length of s in UTF-16 code units.
func Units(s string) int {
	n := 0
	for _, r := range s {
		n += unitsOf(r)
	}
	return n
}

func unitsOf(r rune) int {
	if r > 0xFFFF {
		return 2
	}
	return 1
}

// PlainText returns s with controls (category Cc) as spaces, invalid UTF-8 (the
// Go form of a lone surrogate) dropped, edges trimmed, and cut to at most limit
// UTF-16 units without splitting a surrogate pair. Non-strings are the caller's
// concern: pass "" for them.
func PlainText(s string, limit int) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		switch {
		case r == utf8.RuneError && size <= 1:
			// invalid byte: dropped
		case unicode.Is(unicode.Cc, r):
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	trimmed := strings.TrimSpace(b.String())
	units := 0
	end := len(trimmed)
	for i, r := range trimmed {
		units += unitsOf(r)
		if units > limit {
			end = i
			break
		}
	}
	return strings.TrimRightFunc(trimmed[:end], unicode.IsSpace)
}
