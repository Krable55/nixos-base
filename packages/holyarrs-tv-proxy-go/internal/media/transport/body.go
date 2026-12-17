package transport

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"sync/atomic"
	"time"
)

type body struct {
	r      io.Reader
	conn   net.Conn
	ctx    context.Context
	unhook func() bool
	closed atomic.Bool
}

func newResponse(parent context.Context, conn net.Conn, p *parsed, redirects int) *Response {
	b := &body{r: p.body, conn: conn, ctx: parent}
	b.unhook = context.AfterFunc(parent, func() { conn.Close() })
	return &Response{Status: p.status, Header: p.header, ContentLength: p.contentLength, Chunked: p.chunked,
		Body: b, Redirects: redirects}
}

// Read maps every failure to a fixed *Error: dependency error text can hold
// addresses, so none of it is passed on. io.EOF and io.ErrUnexpectedEOF stay
// as they are, for the caller's framing logic.
func (b *body) Read(p []byte) (int, error) {
	if b.closed.Load() {
		return 0, ErrRead
	}
	n, err := b.r.Read(p)
	if err == nil || err == io.EOF || err == io.ErrUnexpectedEOF {
		return n, err
	}
	switch {
	case b.ctx.Err() != nil:
		return n, &Error{reason: ErrCanceled.reason, cause: b.ctx.Err()}
	case errors.Is(err, os.ErrDeadlineExceeded):
		return n, &Error{reason: ErrTimeout.reason, cause: os.ErrDeadlineExceeded}
	}
	return n, ErrRead
}

func (b *body) SetReadDeadline(t time.Time) error { return b.conn.SetReadDeadline(t) }

// Close ends the connection at once. It does not drain: a half-read stream
// must not cost the rest of its bytes.
func (b *body) Close() error {
	b.closed.Store(true)
	b.unhook()
	b.conn.Close()
	return nil
}
