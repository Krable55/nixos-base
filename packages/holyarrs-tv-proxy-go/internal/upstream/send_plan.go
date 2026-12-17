package upstream

import (
	"encoding/json"
	"errors"
	"io"
)

// A plan reply (SendRequest.Plan) is scanned token by token as it arrives: memory holds one
// token at a time, never a file entry list, and the whole body still counts toward
// SendPlanReplyCap and must match its Content-Length. The keys kept are exactly those extras
// keeps from a buffered reply, with the same rules (last duplicate wins, null is absent, a body
// that is not exactly one JSON object keeps none).

// errUnusable is a plan body over the cap or not of its declared length: no answer.
var errUnusable = errors.New("upstream: plan reply unusable")

// planScalars are the stable keys whose (small) values extrasOf reads.
var planScalars = map[string]bool{"needs_force": true, "ready": true, "title_id": true, "joined": true,
	"already": true, "ok": true, "sending": true, "source_off": true, "following": true, "state": true,
	"action": true, "active_downloads": true}

// planPresence are the free-text keys extrasOf reads only as present or null.
var planPresence = map[string]bool{"health": true, "reason": true, "part": true, "files": true, "not_sent": true}

// capReader passes at most limit bytes on, counting them; one more is errUnusable. It keeps the
// first failure of the body itself, so a cut connection is told apart from a bad document.
type capReader struct {
	r    io.Reader
	left int64
	n    int64
	err  error
	eof  bool
}

func (c *capReader) Read(p []byte) (int, error) {
	if c.err != nil {
		return 0, c.err
	}
	if c.eof {
		return 0, io.EOF
	}
	if int64(len(p)) > c.left+1 {
		p = p[:c.left+1]
	}
	n, err := c.r.Read(p)
	c.n += int64(n)
	if int64(n) > c.left {
		c.err = errUnusable
		return 0, c.err
	}
	c.left -= int64(n)
	switch {
	case err == io.EOF:
		c.eof = true
	case err != nil:
		c.err = err
	}
	return n, err
}

// planExtras reads a plan body of declared length (-1 unknown) to its end. An error is no
// answer: errUnusable for a body over the cap or of the wrong length, anything else a failed read.
func (s *SendResult) planExtras(body io.Reader, length int64) error {
	if length > SendPlanReplyCap {
		return errUnusable
	}
	cr := &capReader{r: body, left: SendPlanReplyCap}
	obj, held, kept, ok := scanPlan(cr)
	if cr.err == nil && !cr.eof {
		_, _ = io.Copy(io.Discard, cr) // trailing bytes count toward the cap and the length too
	}
	if cr.err != nil {
		return cr.err
	}
	if length >= 0 && cr.n != length {
		return errUnusable
	}
	if ok {
		s.extrasOf(obj)
		s.HeldAny, s.KeptAny = held, kept
	}
	return nil
}

// scanPlan walks one JSON object, keeping the stable members only; ok is false unless r holds
// exactly one object.
func scanPlan(r io.Reader) (obj map[string]json.RawMessage, held, kept, ok bool) {
	dec := json.NewDecoder(r)
	dec.UseNumber() // a number is checked for syntax only, as json.RawMessage does
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, false, false, false
	}
	obj = map[string]json.RawMessage{}
	for dec.More() {
		kt, err := dec.Token()
		key, isKey := kt.(string)
		if err != nil || !isKey {
			return nil, false, false, false
		}
		switch {
		case key == "held" || key == "kept":
			nonEmpty, err := scanArray(dec)
			if err != nil {
				return nil, false, false, false
			}
			if key == "held" {
				held = nonEmpty
			} else {
				kept = nonEmpty
			}
		case planPresence[key]:
			first, err := skipValue(dec)
			if err != nil {
				return nil, false, false, false
			}
			obj[key] = json.RawMessage("null")
			if first != nil {
				obj[key] = json.RawMessage("0") // present; its text is never kept
			}
		case planScalars[key]:
			var raw json.RawMessage
			if dec.Decode(&raw) != nil {
				return nil, false, false, false
			}
			obj[key] = raw
		default:
			if _, err := skipValue(dec); err != nil {
				return nil, false, false, false
			}
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, false, false, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, false, false, false // anything after the object
	}
	return obj, held, kept, true
}

// scanArray skips one value and reports whether it was an array with at least one element.
func scanArray(dec *json.Decoder) (bool, error) {
	tok, err := dec.Token()
	if err != nil {
		return false, err
	}
	nonEmpty := tok == json.Delim('[') && dec.More()
	return nonEmpty, skipRest(dec, tok)
}

// skipValue skips one value and returns its first token (nil for null).
func skipValue(dec *json.Decoder) (json.Token, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	return tok, skipRest(dec, tok)
}

// skipRest skips the rest of the value that first opened; the decoder checks its structure.
func skipRest(dec *json.Decoder, first json.Token) error {
	if first != json.Delim('{') && first != json.Delim('[') {
		return nil
	}
	for depth := 1; depth > 0; {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			depth++
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
	}
	return nil
}
