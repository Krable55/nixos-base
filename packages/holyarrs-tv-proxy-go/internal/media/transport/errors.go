package transport

// Error is the only error type Open and Body.Read return. Its text is one
// fixed word and never holds a URL, host, address, token, header or any text
// from a dependency. The only thing it can unwrap to is a context error.
type Error struct {
	reason string
	cause  error
}

func (e *Error) Error() string { return e.reason }

// Unwrap exposes context.Canceled or context.DeadlineExceeded (or
// os.ErrDeadlineExceeded for an idle read deadline), nothing else.
func (e *Error) Unwrap() error { return e.cause }

// Is matches another *Error with the same reason, so errors.Is(err, ErrDial) works.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.reason == e.reason
}

// Fixed reasons. The first four and the last two are Python's "destination",
// "redirects", "address", "no address", "timeout".
var (
	ErrDestination = &Error{reason: "destination"} // URL or Location that may not be used
	ErrRedirects   = &Error{reason: "redirects"}   // more than ssrf.MostRedirects redirects
	ErrAddress     = &Error{reason: "address"}     // an answer is not a public address
	ErrNoAddress   = &Error{reason: "no address"}  // no usable answer of the wanted family
	ErrResolve     = &Error{reason: "resolve"}     // the lookup failed
	ErrDial        = &Error{reason: "dial"}        // the TCP connection failed
	ErrTLS         = &Error{reason: "tls"}         // handshake or certificate failure
	ErrRequest     = &Error{reason: "request"}     // the request could not be written or is not allowed
	ErrResponse    = &Error{reason: "response"}    // the answer is not well-formed HTTP/1.x
	ErrRead        = &Error{reason: "read"}        // a body read failed
	ErrTimeout     = &Error{reason: "timeout"}     // the setup deadline passed
	ErrCanceled    = &Error{reason: "canceled"}    // the caller's context ended
)
