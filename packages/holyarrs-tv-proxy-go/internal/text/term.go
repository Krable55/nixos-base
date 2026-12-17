package text

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Search term bounds, in UTF-16 units after normalization.
const (
	MinTermUnits = 2
	MaxTermUnits = 64
)

// ErrBadTerm means the search term is refused with 400 and never reaches upstream.
var ErrBadTerm = errors.New("text: bad search term")

// DecodeTerm percent-decodes the raw q of an already matched search target (the
// route package guarantees only unreserved characters and %XX escapes) and
// normalizes it. Decoding is strict: invalid UTF-8 is refused, never repaired.
func DecodeTerm(raw string) (string, error) {
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] != '%' {
			b.WriteByte(raw[i])
			continue
		}
		if i+2 >= len(raw) || unhex(raw[i+1]) < 0 || unhex(raw[i+2]) < 0 {
			return "", ErrBadTerm
		}
		b.WriteByte(byte(unhex(raw[i+1])<<4 | unhex(raw[i+2])))
		i += 2
	}
	return NormalizeTerm(b.String())
}

func unhex(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

// NormalizeTerm: strict UTF-8, controls (Cc) and format characters (Cf) become
// spaces, NFC, runs of white space collapse, trim, 2 to 64 UTF-16 units.
func NormalizeTerm(s string) (string, error) {
	if !utf8.ValidString(s) {
		return "", ErrBadTerm
	}
	spaced := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, s)
	term := strings.Join(strings.Fields(norm.NFC.String(spaced)), " ")
	if n := Units(term); n < MinTermUnits || n > MaxTermUnits {
		return "", ErrBadTerm
	}
	return term, nil
}
