package stream

// Error is the only error type this package returns. Its text is "stream: " plus one fixed
// word; it never holds a URL, token, header value, address or text from another error. The
// upstream status it may carry is a bare number, safe to log as Python's "status %d".
type Error struct {
	reason   string
	status   int
	upstream int
}

func (e *Error) Error() string { return "stream: " + e.reason }

// Reason is the fixed word, as Python logs it after "upstream media: ".
func (e *Error) Reason() string { return e.reason }

// Status is the HTTP status to answer with when no response head has been sent yet: 404, 416,
// 429 or 502. It is 0 when nothing may be sent: the TV left, or a head has already gone out
// and the only signal left is to abort the connection.
func (e *Error) Status() int { return e.status }

// Upstream is the refused upstream status for ErrStatus, else 0.
func (e *Error) Upstream() int { return e.upstream }

// Is matches another *Error with the same reason, so errors.Is(err, ErrStatus) works.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.reason == e.reason
}

// Refusals of the upstream answer, before anything is sent (Python's check and segment_type).
var (
	ErrStatus   = &Error{reason: "status", status: 502}
	ErrType     = &Error{reason: "type", status: 502}
	ErrEncoding = &Error{reason: "encoding", status: 502}
	ErrFraming  = &Error{reason: "framing", status: 502}
	ErrLength   = &Error{reason: "length", status: 502}
	ErrHeader   = &Error{reason: "header", status: 502}
)
