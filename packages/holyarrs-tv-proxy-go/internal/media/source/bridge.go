package source

import "holyarrs-tv-proxy-go/internal/media/token"

// Source is what this answer contributes to a title's token record: the MP4 (if any), its sound
// flag as parsed, the upstream expiry and the HLS state (if h is not nil).
func (p Preview) Source(h *State) token.Source {
	q := p.p()
	src := token.Source{URL: q.mp4, Audio: q.audio, Expires: q.expires}
	if h != nil {
		src.HLS = h // never a typed nil: the table would take it for HLS
	}
	return src
}

// V1Source is the contract-v1 Source: MP4 only, and a *token.Error with status 404 when the
// answer has no MP4 a relay may follow.
func (p Preview) V1Source() (token.Source, error) {
	if p.p().mp4 == "" {
		return token.Source{}, &token.Error{Status: 404}
	}
	return p.Source(nil), nil
}

// ParseV1 is the contract-v1 reading of an upstream body, Python's media.stream: 503 for a body
// it cannot use, then 404 for an answer with no MP4 a relay may follow.
func ParseV1(body []byte) (token.Source, error) {
	p, err := ParsePreview(body)
	if err != nil {
		return token.Source{}, err
	}
	return p.V1Source()
}
