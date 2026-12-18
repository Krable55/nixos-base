// Package contract builds the TV API's public JSON: error shapes, compact
// semantic encoding, actual encoded-size gates and ordered arrays. It is pure.
package contract

import (
	"bytes"
	"encoding/json"
)

// SchemaVersion is the error body's schema version.
const SchemaVersion = 1

// Error is one public error: a code, a safe message and whether a retry may help.
type Error struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

// Table maps an HTTP status to its public error.
type Table map[int]Error

type errorBody struct {
	SchemaVersion int   `json:"schema_version"`
	Error         Error `json:"error"`
}

// Body is the encoded error answer for status, or false if the table has none.
func (t Table) Body(status int) ([]byte, bool) {
	e, ok := t[status]
	if !ok {
		return nil, false
	}
	body, err := Encode(errorBody{SchemaVersion, e})
	if err != nil {
		return nil, false
	}
	return body, true
}

// With returns a copy of t with the given statuses replaced.
func (t Table) With(replace Table) Table {
	out := make(Table, len(t)+len(replace))
	for status, e := range t {
		out[status] = e
	}
	for status, e := range replace {
		out[status] = e
	}
	return out
}

// General is the table of every route that has no contract of its own.
var General = Table{
	400: {"bad_request", "The request is not allowed.", false},
	403: {"forbidden", "The request is not allowed.", false},
	404: {"not_found", "Not found.", false},
	405: {"method_not_allowed", "Only GET is allowed.", false},
	416: {"bad_range", "The range is not allowed.", false},
	429: {"rate_limited", "The preview limit is reached.", true},
	500: {"internal", "The proxy failed.", false},
	502: {"bad_gateway", "The video is not available.", true},
	503: {"upstream_unavailable", "Titles are temporarily unavailable.", true},
}

// Search words its own limit.
var Search = General.With(Table{429: {"rate_limited", "Too many searches. Try again shortly.", true}})

// Title words its own limit.
var Title = General.With(Table{429: {"rate_limited", "Too many titles. Try again shortly.", true}})

// Preview has its own codes for the two statuses it answers.
var Preview = Table{
	404: {"not_found", "No preview is available.", false},
	503: {"unavailable", "The preview cannot be resolved.", true},
}

// Library is library.v2's whole error set. It is not built on General: 403 is the media server's
// refusal (not_allowed, where General's is a rejected Host or Origin), and 410 is a movie it no
// longer has.
var Library = Table{
	400: {"bad_request", "The request is not allowed.", false},
	403: {"not_allowed", "The media server refused the request.", false},
	404: {"not_found", "Not found.", false},
	405: {"method_not_allowed", "Only GET is allowed.", false},
	410: {"gone", "This title is no longer in the library.", false},
	429: {"rate_limited", "Too many titles. Try again shortly.", true},
	500: {"internal", "The proxy failed.", false},
	503: {"upstream_unavailable", "The library is temporarily unavailable.", true},
}

// Encode is the compact JSON of v, with no HTML escaping and no trailing newline.
// Maps encode with sorted keys and slices keep their order, so the same value always
// gives the same bytes.
func Encode(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}
