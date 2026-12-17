// Package hls is a strict, pure HLS reader and re-emitter for the one shape
// of playlist the proxy accepts: choose one H.264/AAC rendition pair from a
// master playlist, and rewrite one VOD media playlist per track to local
// paths. Nothing here does I/O. Upstream text is never copied out: every
// emitted value is parsed first, and unknown tags are dropped.
package hls

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Limits. Every one is a refusal, never a truncation.
const (
	// MaxBody is the largest playlist, in bytes, that is parsed. It is the
	// proxy's upstream body cap for a playlist.
	MaxBody = 64 * 1024
	// MaxSegments is the most segments in one media playlist.
	MaxSegments = 1000
	// MaxSeconds is the longest whole media playlist, summing EXTINF durations.
	MaxSeconds = 900
	// MaxSegmentSeconds is the longest single segment.
	MaxSegmentSeconds = 30
	// MaxReference is the longest URI reference.
	MaxReference = 512
	// Lowest, Highest and Target are heights in lines; MaxWidth is a width in pixels.
	Lowest, Highest, Target = 360, 720, 720
	MaxWidth                = 4096
	// MaxBandwidth is bits per second; MaxFrameRate frames per second.
	MaxBandwidth = 4_000_000
	MaxFrameRate = 60
)

// Refused is a playlist or URI that may not be used. Reason is fixed text,
// safe to log; it never holds playlist content.
type Refused struct{ Reason string }

func (r *Refused) Error() string { return "hls: refused: " + r.Reason }

func refuse(reason string) error { return &Refused{reason} }

// lines splits a playlist's bytes after checking that it is one.
func lines(body []byte) ([]string, error) {
	if len(body) > MaxBody {
		return nil, refuse("size")
	}
	if !utf8.Valid(body) {
		return nil, refuse("encoding")
	}
	text := string(body)
	found := strings.Split(text, "\n")
	for i, line := range found {
		found[i] = strings.TrimRight(line, "\r")
	}
	if strings.IndexByte(text, 0) >= 0 || found[0] != "#EXTM3U" {
		return nil, refuse("not a playlist")
	}
	return found, nil
}

var attributePattern = regexp.MustCompile(`^([A-Z0-9-]{1,64})=("[^"\r\n]*"|[^",\r\n]*)(?:,|$)`)

// attributes parses an attribute list (quotes removed). It reports false
// unless every character of text parses, or a name repeats.
func attributes(text string) (map[string]string, bool) {
	found := map[string]string{}
	for len(text) > 0 {
		m := attributePattern.FindStringSubmatch(text)
		if m == nil {
			return nil, false
		}
		if _, dup := found[m[1]]; dup {
			return nil, false
		}
		value := m[2]
		if strings.HasPrefix(value, `"`) {
			value = value[1 : len(value)-1]
		}
		found[m[1]] = value
		text = text[len(m[0]):]
	}
	return found, true
}

// lower is Python's str.lower for the cases that matter here: Go's simple
// mapping turns U+0130 into "i"; Python's full mapping is "i" + U+0307.
func lower(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == 0x130 {
			b.WriteString("i̇")
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

func isWordRune(r rune) bool {
	return r == '_' || r == '-' || unicode.IsLetter(r) || unicode.IsNumber(r)
}

// words are the maximal runs of letters, digits, "_" and "-": a hyphenated
// compound is one word, so "non-original" is not "original".
func words(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return !isWordRune(r) })
}
