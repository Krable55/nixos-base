package relay

import (
	"context"
	"errors"

	"holyarrs-tv-proxy-go/internal/media/stream"
	"holyarrs-tv-proxy-go/internal/media/transport"
)

// Error is the only error type the relay returns. Its text is "relay: " plus one fixed word;
// it never holds a URL, path, token, key, address, header or text from a dependency's error.
// Status is the HTTP status the server answers with when nothing has been sent yet; 0 means send
// nothing: the TV left, or a head is already out and the connection must be aborted.
type Error struct {
	status int
	reason string
}

// Fixed refusals.
var (
	ErrConfig      = &Error{status: 500, reason: "config"}      // New was given an incomplete Config
	ErrNotFound    = &Error{status: 404, reason: "not found"}   // no live token, source, track or segment
	ErrUnavailable = &Error{status: 503, reason: "unavailable"} // the preview cannot be resolved now
	ErrUpstream    = &Error{status: 502, reason: "upstream"}    // an upstream call failed
	ErrLeft        = &Error{status: 0, reason: "disconnected"}  // the caller's context ended
	ErrBusy        = &Error{status: 429, reason: "busy"}        // every slot is taken
	ErrPlaylist    = &Error{status: 502, reason: "playlist"}    // a media playlist could not be read or used
	ErrOvertaken   = &Error{status: 503, reason: "overtaken"}   // a newer preview request won
)

func (e *Error) Error() string { return "relay: " + e.reason }

// Status is the HTTP status to answer with, or 0 when nothing may be sent.
func (e *Error) Status() int { return e.status }

// Reason is the fixed word, safe to log.
func (e *Error) Reason() string { return e.reason }

// Is matches another *Error with the same reason.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.reason == e.reason
}

// transportReasons are the only transport words carried over.
var transportReasons = []*transport.Error{transport.ErrDestination, transport.ErrRedirects,
	transport.ErrAddress, transport.ErrNoAddress, transport.ErrResolve, transport.ErrDial, transport.ErrTLS,
	transport.ErrRequest, transport.ErrResponse, transport.ErrRead, transport.ErrTimeout}

// classify maps whatever a dependency returned to a relay error. A caller whose context has
// ended gets ErrLeft whatever the cause; a stream error keeps its fixed reason and status; a
// transport error keeps its fixed word as a 502; anything else is a bare ErrUpstream.
func classify(ctx context.Context, err error) *Error {
	if ctx.Err() != nil || errors.Is(err, transport.ErrCanceled) {
		return ErrLeft
	}
	var r *Error
	if errors.As(err, &r) {
		return r
	}
	var s *stream.Error
	if errors.As(err, &s) {
		return &Error{status: s.Status(), reason: s.Reason()}
	}
	for _, t := range transportReasons {
		if errors.Is(err, t) {
			return &Error{status: 502, reason: t.Error()}
		}
	}
	return ErrUpstream
}
