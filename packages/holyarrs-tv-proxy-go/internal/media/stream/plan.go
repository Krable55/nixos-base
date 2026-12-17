package stream

import "strconv"

// Mode is how the TV learns where the body ends.
type Mode uint8

const (
	// Known: Content-Length is sent. A copy that ends short must abort the connection.
	Known Mode = iota + 1
	// CloseDelimited: no Content-Length and no chunked coding; the body ends when the server
	// closes the connection (what webOS plays for an unannounced length).
	CloseDelimited
)

// Plan is everything the server may send before the body: no URL, token, address, upstream
// type string or other upstream header ever reaches it. ContentRange and AcceptRanges are
// Python's PASSED headers, already checked to be 1..100 printable ASCII bytes.
type Plan struct {
	Status       int    // 200 or 206, as upstream answered
	ContentType  string // chosen here, never upstream's
	Length       int64  // the body length sent as Content-Length, or -1
	ContentRange string // "" when absent
	AcceptRanges string // "" when absent
	Mode         Mode
}

func newPlan(h head, contentType string) Plan {
	p := Plan{Status: h.status, ContentType: contentType, Length: h.length, ContentRange: h.contentRange,
		AcceptRanges: h.acceptRanges, Mode: Known}
	if h.length < 0 {
		p.Length, p.Mode = -1, CloseDelimited
	}
	return p
}

// Header is the response head in Python's order (Relay.head).
func (p Plan) Header() [][2]string {
	out := [][2]string{{"Content-Type", p.ContentType}}
	if p.Mode == Known {
		out = append(out, [2]string{"Content-Length", strconv.FormatInt(p.Length, 10)})
	}
	if p.ContentRange != "" {
		out = append(out, [2]string{"Content-Range", p.ContentRange})
	}
	if p.AcceptRanges != "" {
		out = append(out, [2]string{"Accept-Ranges", p.AcceptRanges})
	}
	return append(out, [2]string{"Cache-Control", "no-store"}, [2]string{"X-Content-Type-Options", "nosniff"})
}
