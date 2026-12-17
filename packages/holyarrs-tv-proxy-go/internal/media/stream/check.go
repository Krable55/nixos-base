// Package stream validates a final upstream media answer and copies its body to the TV within
// a token's byte allowance, revocation, cancellation and time limits. It does no DNS, no source
// selection, no token bookkeeping and serves no route: transport opens the answer, the relay
// decides what to open, and the server owns the TV connection.
package stream

import (
	"strings"

	"holyarrs-tv-proxy-go/internal/media/transport"
)

// Kind is what an answer is for: the MP4 relay or one HLS track's segment.
type Kind uint8

const (
	MP4   Kind = iota + 1 // /tv/v1/media: any video/* type, up to ResponseCap
	Video                 // an HLS video segment or init segment, up to SegmentCap
	Audio                 // an HLS audio segment or init segment, up to SegmentCap
)

const (
	// ResponseCap bounds one MP4 answer (Python RESPONSE_CAP).
	ResponseCap int64 = 64 << 20
	// SegmentCap bounds one HLS segment answer (Python SEGMENT_CAP).
	SegmentCap int64 = 16 << 20
)

// untyped is what HolyArrs sends for a segment: the first bytes decide its type.
const untyped = "application/octet-stream"

// segmentTypes are the upstream types a segment answer may declare (Python SEGMENT_TYPES' keys).
var segmentTypes = map[string]bool{"video/mp2t": true, "video/mp4": true, "video/iso.segment": true,
	"audio/mp4": true, "audio/aac": true}

func (k Kind) cap() int64 {
	if k == MP4 {
		return ResponseCap
	}
	return SegmentCap
}

// head is a checked answer head: only what may be sent on, or decides the type sent.
type head struct {
	status       int
	ctype        string // Python's get_content_type() of the one Content-Type
	length       int64  // -1 when unknown
	contentRange string // "" when absent
	acceptRanges string // "" when absent
}

// check is Python's media.check (with HlsRelay.check's type test for segments), in its order,
// then a fail-closed check that transport framed the body as the headers say.
func check(kind Kind, r *transport.Response) (head, error) {
	if r == nil || r.Body == nil {
		return head{}, ErrFraming
	}
	if r.Status != 200 && r.Status != 206 {
		return head{}, &Error{reason: ErrStatus.reason, status: ErrStatus.status, upstream: r.Status}
	}
	types := values(r.Header, "Content-Type")
	// Python also demands a '/', but contentType already turns a value without one into
	// "text/plain", which no kind accepts.
	if len(types) != 1 {
		return head{}, ErrType
	}
	ctype := contentType(types[0])
	if kind == MP4 && !strings.HasPrefix(ctype, "video/") || kind != MP4 && ctype != untyped && !segmentTypes[ctype] {
		return head{}, ErrType
	}
	for _, coding := range values(r.Header, "Content-Encoding") {
		if lower(strip(coding)) != "identity" {
			return head{}, ErrEncoding
		}
	}
	codings := values(r.Header, "Transfer-Encoding")
	lengths := values(r.Header, "Content-Length")
	chunked := len(codings) == 1 && lower(strip(codings[0])) == "chunked"
	if len(codings) > 0 && !chunked || len(lengths)+len(codings) > 1 {
		return head{}, ErrFraming
	}
	length := int64(-1)
	if len(lengths) == 1 {
		n, ok := decimal(lengths[0])
		if !ok || n > kind.cap() {
			return head{}, ErrLength
		}
		length = n
	}
	h := head{status: r.Status, ctype: ctype, length: length}
	for i, name := range []string{"Content-Range", "Accept-Ranges"} {
		got := values(r.Header, name)
		if len(got) > 1 || len(got) == 1 && !passable(got[0]) {
			return head{}, ErrHeader
		}
		if len(got) == 1 {
			if i == 0 {
				h.contentRange = got[0]
			} else {
				h.acceptRanges = got[0]
			}
		}
	}
	if r.Chunked != chunked || r.ContentLength != length {
		return head{}, ErrFraming
	}
	return h, nil
}

// values is Python's headers.get_all(name, []): every value under any spelling of name.
func values(h map[string][]string, name string) []string {
	var out []string
	for k, v := range h {
		if equalFold(k, name) {
			out = append(out, v...)
		}
	}
	return out
}

// contentType is Python's email get_content_type() for a present header: the part before ';',
// stripped and lower-cased, or "text/plain" unless it holds exactly one '/'.
func contentType(v string) string {
	v, _, _ = strings.Cut(v, ";")
	v = lower(strip(v))
	if strings.Count(v, "/") != 1 {
		return "text/plain"
	}
	return v
}

// decimal is Python's fullmatch("[0-9]{1,12}") followed by int().
func decimal(v string) (int64, bool) {
	if len(v) < 1 || len(v) > 12 {
		return 0, false
	}
	var n int64
	for i := 0; i < len(v); i++ {
		if v[i] < '0' || v[i] > '9' {
			return 0, false
		}
		n = n*10 + int64(v[i]-'0')
	}
	return n, true
}

// passable is Python's fullmatch("[ -~]{1,100}").
func passable(v string) bool {
	if len(v) < 1 || len(v) > 100 {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < ' ' || v[i] > '~' {
			return false
		}
	}
	return true
}

// space is Python's str.isspace() over a latin-1 decoded header byte, as http.client decodes.
func space(c byte) bool {
	return c >= '\t' && c <= '\r' || c >= 0x1c && c <= ' ' || c == 0x85 || c == 0xa0
}

// strip is Python's str.strip() over latin-1.
func strip(v string) string {
	for len(v) > 0 && space(v[0]) {
		v = v[1:]
	}
	for len(v) > 0 && space(v[len(v)-1]) {
		v = v[:len(v)-1]
	}
	return v
}

// lower is Python's str.lower() as far as it matters here: no latin-1 letter lower-cases into
// ASCII or out of it, so comparing against ASCII needs only A-Z folded.
func lower(v string) string {
	b := []byte(v)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

func equalFold(a, b string) bool { return len(a) == len(b) && lower(a) == lower(b) }
