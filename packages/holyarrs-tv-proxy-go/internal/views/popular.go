package views

import (
	"fmt"
	"html"
	"maps"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"holyarrs-tv-proxy-go/internal/text"
)

// The New & Popular view reads text more strictly than the other views, as newpop.py does: markup
// (also as entities, up to three levels deep) is removed, whitespace is folded, and text that may
// be a private address or a credential is omitted whole.

var popularMarkup = regexp.MustCompile(`<[^<>]*>`)

// popularCharref is Python's html.unescape reference pattern.
var popularCharref = regexp.MustCompile(`&(#[0-9]+;?|#[xX][0-9a-fA-F]+;?|[^\t\n\f <&#;]{1,32};?)`)

// popularInvalidRefs are the numeric references Python maps to other characters (the HTML5 table).
var popularInvalidRefs = map[uint64]string{0x00: "�", 0x0d: "\r", 0x80: "€", 0x81: "\u0081", 0x82: "‚",
	0x83: "ƒ", 0x84: "„", 0x85: "…", 0x86: "†", 0x87: "‡", 0x88: "ˆ", 0x89: "‰",
	0x8a: "Š", 0x8b: "‹", 0x8c: "Œ", 0x8d: "\u008d", 0x8e: "Ž", 0x8f: "\u008f", 0x90: "\u0090",
	0x91: "‘", 0x92: "’", 0x93: "“", 0x94: "”", 0x95: "•", 0x96: "–", 0x97: "—",
	0x98: "˜", 0x99: "™", 0x9a: "š", 0x9b: "›", 0x9c: "œ", 0x9d: "\u009d", 0x9e: "ž",
	0x9f: "Ÿ"}

// popularTwoPoint are the named references of two code points that the standard library's table
// lacks and Python's has.
var popularTwoPoint = map[string]string{"&nGt;": "\u226b\u20d2", "&nLt;": "\u226a\u20d2"}

// popularInvalidPoint is Python's _invalid_codepoints: references to these vanish.
func popularInvalidPoint(n uint64) bool {
	switch {
	case n >= 0x1 && n <= 0x8, n == 0xb, n >= 0xe && n <= 0x1f, n >= 0x7f && n <= 0x9f, n >= 0xfdd0 && n <= 0xfdef:
		return true
	}
	return n&0xfffe == 0xfffe && n <= 0x10ffff
}

// popularUnescape is Python's html.unescape. Numeric references are decoded here, as Python
// does; named ones use the HTML5 table of the standard library, with Python's longest-prefix
// rule for names without a semicolon.
func popularUnescape(s string) string {
	if !strings.Contains(s, "&") {
		return s
	}
	return popularCharref.ReplaceAllStringFunc(s, func(m string) string {
		ref := m[1:]
		if ref[0] != '#' {
			if out, ok := popularTwoPoint[m]; ok {
				return out
			}
			if out := html.UnescapeString(m); out != m {
				return out
			}
			return m
		}
		digits, base := strings.TrimSuffix(ref[1:], ";"), 10
		if digits[0] == 'x' || digits[0] == 'X' {
			digits, base = digits[1:], 16
		}
		n, err := strconv.ParseUint(digits, base, 64)
		switch {
		case err != nil:
			return "�" // past any code point
		case popularInvalidRefs[n] != "":
			return popularInvalidRefs[n]
		case n >= 0xd800 && n <= 0xdfff || n > 0x10ffff:
			return "�"
		case popularInvalidPoint(n):
			return ""
		}
		return string(rune(n))
	})
}

// popularSpace is Python's str.isspace after controls are gone: Go's unicode.IsSpace plus the
// four separators U+001C to U+001F.
func popularSpace(r rune) bool { return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f }

var popularAngles = strings.NewReplacer("<", " ", ">", " ")

// popularPlain is newpop.NewPopular.plain: v as plain text of at most limit UTF-16 units, "" for
// a non-string or for text that may be private.
func popularPlain(v any, limit int) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return text.Public(popularFold(s), limit)
}

// popularFold is s with markup removed (also as entities, up to three levels deep) and whitespace
// folded to single spaces, before the private-text check and the cut.
func popularFold(s string) string {
	clean := text.PlainText(s, text.JSONUnits)
	for range 3 {
		clean = popularMarkup.ReplaceAllLiteralString(popularUnescape(clean), " ")
	}
	return strings.Join(strings.FieldsFunc(popularAngles.Replace(clean), popularSpace), " ")
}

// popularTitle is ParseTitle of an ItemView whose text fields are plain and public: nil without a
// usable name. The upstream map is not changed.
func popularTitle(raw map[string]any) (Entry, bool) {
	item := maps.Clone(raw)
	item["name"] = popularPlain(raw["name"], 200)
	item["overview"] = popularPlain(raw["overview"], text.JSONUnits)
	genres := []any{}
	if list, ok := raw["genres"].([]any); ok {
		for _, g := range list {
			genres = append(genres, popularPlain(g, 24))
		}
	}
	item["genres"] = genres
	if fresh, ok := raw["fresh"].(map[string]any); ok {
		cleaned := maps.Clone(fresh)
		cleaned["text"] = popularPlain(fresh["text"], 24)
		item["fresh"] = cleaned
	}
	return ParseTitle(item)
}

func popularEntries(v any) []Entry {
	var out []Entry
	for _, raw := range objects(v) {
		if e, ok := popularTitle(raw); ok {
			out = append(out, e)
		}
	}
	return out
}

// BadgeCap is the most UTF-16 units of a hero badge.
const BadgeCap = 24

// popularBadge is HolyArrs' heroWhy: the one reason shown under a hero title, or "". raw is the
// upstream ItemView. Not an upstream field.
func popularBadge(raw map[string]any, e Entry) string {
	kind := ""
	if e.Extra.Fresh != nil {
		kind = e.Extra.Fresh.Kind
	}
	if e.Title.Kind == "show" && kind == "new_season" {
		return "New season"
	}
	if streaming, ok := raw["streaming"].(map[string]any); ok {
		if rank, ok := asInt(streaming["rank"]); ok && rank >= 1 && rank <= RankedCap {
			lead := fmt.Sprintf("#%d on ", rank)
			if name := popularPlain(streaming["name"], BadgeCap-len(lead)); name != "" {
				return lead + name
			}
		}
	}
	if e.Extra.Fresh != nil && kind != "coming" {
		return "New this week"
	}
	return ""
}
