// Package source is the pure half of the trailer relay: it reads a hostile HolyArrs preview
// answer, reads a hostile HLS master and media playlists into private immutable state, renders
// the local playlists the TV sees, and resolves a local segment name to the private upstream
// request it stands for. It does no DNS, opens no socket, serves no HTTP, touches no token
// table and copies no stream. Upstream URLs and stream tokens live only in private memory and
// never appear in an error, a format verb or an encoding.
package source

import (
	"bytes"
	"encoding/json"
	"math/big"
	"regexp"
	"time"
	"unicode/utf8"

	"holyarrs-tv-proxy-go/internal/media/token"
	"holyarrs-tv-proxy-go/internal/ssrf"
)

// Limits. Every one is a refusal, never a truncation.
const (
	// MaxBody is the largest preview answer, in bytes, that is read.
	MaxBody = 64 * 1024
	// MaxURL is the longest upstream MP4 URL kept.
	MaxURL = 8192
	// MaxDepth is the deepest JSON nesting read; a real answer is flat.
	MaxDepth = 32
)

// unavailable is the one refusal a bad answer gets. It carries nothing from upstream.
func unavailable() error { return &token.Error{Status: 503} }

type preview struct {
	mp4     string
	expires time.Time
	audio   bool
	master  string
	narrow  bool
}

// Preview is what one upstream TrailerStream answer says: an optional MP4 URL, the upstream
// expiry, whether the MP4 has sound, an optional HLS master path and whether the picture is
// narrower than landscape. It is an opaque, immutable handle; the zero Preview is empty.
type Preview struct {
	redacted
	open func() *preview
}

var emptyPreview = &preview{}

func (p Preview) p() *preview {
	if p.open == nil {
		return emptyPreview
	}
	return p.open()
}

// MP4URL is the private upstream MP4 URL, empty when the answer has none a relay may follow.
func (p Preview) MP4URL() string { return p.p().mp4 }

// Expires is the upstream expiry, whole seconds, UTC.
func (p Preview) Expires() time.Time { return p.p().expires }

// Audio reports whether the MP4 has sound.
func (p Preview) Audio() bool { return p.p().audio }

// Master is the private upstream path of the HLS master playlist, if the answer names a usable one.
func (p Preview) Master() (string, bool) { return p.p().master, p.p().master != "" }

// Narrow reports that both dimensions were declared as integers and are narrower than 3:2
// landscape: such a title is never previewed.
func (p Preview) Narrow() bool { return p.p().narrow }

var masterPattern = regexp.MustCompile(`\A/api/v1/trailer/stream/([A-Za-z0-9_-]{1,128})/manifest\.m3u8\z`)

var intPattern = regexp.MustCompile(`\A(?:0|[1-9][0-9]*)\z`)

// scan validates the nesting depth and rewrites the bare NaN, Infinity and -Infinity that Python's
// json accepts as values into null, so the same documents parse. Strings are left alone. It
// returns nil for nesting past MaxDepth or an unterminated string; json.Unmarshal rejects nil.
func scan(b []byte) []byte {
	out := make([]byte, 0, len(b))
	depth := 0
	for i := 0; i < len(b); i++ {
		switch c := b[i]; {
		case c == '"':
			j := i + 1
			for j < len(b) && b[j] != '"' {
				if b[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(b) {
				return nil
			}
			out = append(out, b[i:j+1]...)
			i = j
		case c == '[' || c == '{':
			if depth++; depth > MaxDepth {
				return nil
			}
			out = append(out, c)
		case c == ']' || c == '}':
			depth--
			out = append(out, c)
		case bytes.HasPrefix(b[i:], []byte("NaN")):
			out, i = append(out, "null"...), i+2
		case bytes.HasPrefix(b[i:], []byte("Infinity")):
			out, i = append(out, "null"...), i+7
		case bytes.HasPrefix(b[i:], []byte("-Infinity")):
			out, i = append(out, "null"...), i+8
		default:
			out = append(out, c)
		}
	}
	return out
}

// str is the JSON string raw holds, or "" for anything else (which no caller accepts).
func str(raw json.RawMessage) string {
	var s string
	if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

func positive(raw json.RawMessage) (*big.Int, bool) {
	if !intPattern.Match(raw) {
		return nil, false
	}
	n, _ := new(big.Int).SetString(string(raw), 10)
	return n, n.Sign() > 0
}

// narrower is true when both sides are declared positive integers and width/height < 3/2.
func narrower(width, height json.RawMessage) bool {
	w, ok1 := positive(width)
	h, ok2 := positive(height)
	if !ok1 || !ok2 {
		return false
	}
	return w.Lsh(w, 1).Cmp(h.Mul(h, big.NewInt(3))) < 0
}

// ParsePreview reads an upstream TrailerStream body. Any answer it cannot use is a *token.Error
// with status 503. An MP4 URL that fails validation or a master that is not the one followable
// shape is dropped without error: the answer may still offer the other source.
func ParsePreview(body []byte) (Preview, error) {
	if len(body) > MaxBody || !utf8.Valid(body) {
		return Preview{}, unavailable()
	}
	// A top-level null, which Unmarshal accepts into a nil map, has no "type" and fails below.
	var value map[string]json.RawMessage
	if json.Unmarshal(scan(body), &value) != nil {
		return Preview{}, unavailable()
	}
	kind := str(value["type"])
	expires, ok := parseStamp(str(value["expires_at"]))
	if !ok || (kind != "mp4" && kind != "hls") {
		return Preview{}, unavailable()
	}
	urlField, audioField := "url", "audio"
	if kind == "hls" {
		urlField, audioField = "mp4_url", "mp4_audio"
	}
	p := &preview{expires: expires, narrow: narrower(value["width"], value["height"])}
	switch raw := string(value[audioField]); raw {
	case "", "false":
	case "true":
		p.audio = true
	default:
		return Preview{}, unavailable()
	}
	if u := str(value[urlField]); len(u) <= MaxURL {
		if _, ok := ssrf.ParseVideoURL(u); ok {
			p.mp4 = u
		}
	}
	if m := str(value["proxy_url"]); kind == "hls" && masterPattern.MatchString(m) {
		p.master = m
	}
	return Preview{open: func() *preview { return p }}, nil
}
