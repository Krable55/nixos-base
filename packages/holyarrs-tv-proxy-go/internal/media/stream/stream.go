package stream

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"holyarrs-tv-proxy-go/internal/media/token"
	"holyarrs-tv-proxy-go/internal/media/transport"
)

const (
	// Chunk is the most one read asks for and one write sends (Python CHUNK).
	Chunk = 64 << 10
	// Idle bounds each upstream read and each write to the TV (Python IDLE_TIMEOUT).
	Idle = 20 * time.Second
	// stalls is how many empty, error-free reads in a row count as a broken body.
	stalls = 100
)

// Endings found while reading or writing. Prepare returns them with the Status shown (no head
// sent yet); Copy returns every error with Status 0: the head is gone and the server must abort
// the connection instead of ending the response cleanly.
var (
	ErrUpstream  = &Error{reason: "upstream", status: 502}  // an upstream read failed
	ErrTruncated = &Error{reason: "truncated", status: 0}   // a known length ended short
	ErrSpent     = &Error{reason: "spent", status: 0}       // the token's allowance ran out mid-body
	ErrSetup     = &Error{reason: "setup", status: 502}     // no body byte within Config.Setup
	ErrIdle      = &Error{reason: "idle", status: 502}      // a read or write outlasted Config.Idle
	ErrTotal     = &Error{reason: "total", status: 502}     // the stream outlasted Config.Total
	ErrRevoked   = &Error{reason: "revoked", status: 0}     // the token died between chunks
	ErrCanceled  = &Error{reason: "canceled", status: 0}    // the caller's context ended: the TV left
	ErrWrite     = &Error{reason: "write", status: 0}       // a write to the TV failed
	ErrState     = &Error{reason: "state", status: 0}       // Copy after Copy or Close
	ErrConfig    = &Error{reason: "config", status: 502}    // Prepare was called without its dependencies
	ErrGone      = &Error{reason: "gone", status: 404}      // the token died before the head was sent
	ErrBudget    = &Error{reason: "allowance", status: 429} // the token's allowance cannot cover the answer
)

// Config injects what a relay would otherwise take from the process.
type Config struct {
	Now  func() time.Time       // wall clock for read and write deadlines
	Live func(token.Entry) bool // token.Table.Live: asked before and after every chunk
	// Setup bounds each read until the first body byte arrives; zero means Idle (Python reads
	// the first byte under its idle timeout once the head has arrived).
	Setup time.Duration
	// Idle bounds every later read and every write to the TV; zero means the package Idle.
	Idle time.Duration
	// Total bounds the whole stream from Prepare on; zero means no bound (Python has none:
	// the token's expiry, seen through Live, ends a stream).
	Total time.Duration
}

// Result is what a Copy delivered.
type Result struct {
	Written int64 // body bytes written to the TV
	// Capped: an unannounced length reached its cap and the copy stopped there, as Python does.
	// The plan is CloseDelimited, so closing the connection ends the body.
	Capped bool
}

// Stream is one checked answer, ready to copy. It owns the answer's body.
type Stream struct {
	cfg     Config
	ctx     context.Context
	entry   token.Entry
	allow   *token.Allowance
	body    transport.Body
	plan    Plan
	soft    bool // io.ErrUnexpectedEOF ends a Content-Length body; it breaks any other (check makes chunked lengths -1)
	eof     bool
	started bool // a body byte has arrived
	end     time.Time
	limit   *Error // which limit set the read deadline in force
	left    int64
	first   []byte
	buf     []byte

	stop    chan struct{}
	watched chan struct{}

	mu     sync.Mutex
	used   bool
	closed bool
}

// Prepare is Python's check plus answer() up to the head: it validates the final answer, asks
// Live, refuses an announced length the allowance cannot cover and, for a segment, reads and
// pays for the first chunk to choose the type sent. Prepare owns resp.Body from the start: it
// closes it on any error, and Stream.Close closes it otherwise. From Prepare until Close, the
// end of ctx or the token's revocation closes the body at once, ending any blocked read.
func Prepare(ctx context.Context, cfg Config, kind Kind, resp *transport.Response, entry token.Entry) (*Stream, error) {
	fail := func(err error) (*Stream, error) {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		return nil, err
	}
	if ctx == nil || cfg.Now == nil || cfg.Live == nil || kind < MP4 || kind > Audio || entry.Allowance() == nil ||
		cfg.Setup < 0 || cfg.Idle < 0 || cfg.Total < 0 {
		return fail(ErrConfig)
	}
	if cfg.Idle == 0 {
		cfg.Idle = Idle
	}
	if cfg.Setup == 0 {
		cfg.Setup = cfg.Idle
	}
	h, err := check(kind, resp)
	if err != nil {
		return fail(err)
	}
	if ctx.Err() != nil {
		return fail(ErrCanceled)
	}
	s := &Stream{cfg: cfg, ctx: ctx, entry: entry, allow: entry.Allowance(), body: resp.Body,
		soft: h.length >= 0, buf: make([]byte, Chunk),
		stop: make(chan struct{}), watched: make(chan struct{})}
	if cfg.Total > 0 {
		s.end = cfg.Now().Add(cfg.Total)
	}
	go s.watch(entry.Revoked())
	if err := s.answer(kind, h); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Stream) answer(kind Kind, h head) error {
	if !s.cfg.Live(s.entry) {
		return ErrGone
	}
	// Python's "response.length and ..." guard: a zero or unknown length never exceeds what is left.
	if h.length > s.allow.Left() {
		return ErrBudget
	}
	s.left = kind.cap()
	if h.length >= 0 {
		s.left = h.length
	}
	if kind == MP4 {
		s.plan = newPlan(h, "video/mp4")
		return nil
	}
	n, _, err := s.take(min(Chunk, s.left))
	switch {
	case errors.Is(err, ErrRevoked):
		return ErrGone
	case err != nil:
		return err
	case s.ctx.Err() != nil:
		return ErrCanceled
	case !s.cfg.Live(s.entry):
		return ErrGone
	}
	ctype, ok := segmentType(kind, h, s.buf[:n])
	if !ok {
		return ErrType
	}
	s.first, s.left = s.buf[:n], s.left-int64(n)
	s.plan = newPlan(h, ctype)
	return nil
}

// watch closes the body when the caller's context ends or the token is revoked, so a blocked
// read returns at once. It exits on either, or when Close stops it.
func (s *Stream) watch(revoked <-chan struct{}) {
	defer close(s.watched)
	select {
	case <-s.ctx.Done():
	case <-revoked:
	case <-s.stop:
		return
	}
	s.body.Close()
}

// Plan is the response head to send before Copy.
func (s *Stream) Plan() Plan { return s.plan }

// Copy is Python's send() after the head: the first chunk already paid for, then up to the
// rest of the length (or the cap) in chunks of at most Chunk bytes, each taken from the
// allowance before it is read and refunded by whatever it did not receive. Live is asked
// before each chunk and again after it is read. Copy returns nil only when the body ended as
// framed; any other ending is an *Error whose Status is 0, and the server must then abort the
// connection rather than end the response cleanly. Copy runs once.
func (s *Stream) Copy(w io.Writer) (Result, error) {
	s.mu.Lock()
	if s.used || s.closed {
		s.mu.Unlock()
		return Result{}, ErrState
	}
	s.used = true
	s.mu.Unlock()
	var res Result
	defer clearDeadline(w)
	if len(s.first) > 0 {
		if err := s.write(w, s.first); err != nil {
			return res, err
		}
		res.Written += int64(len(s.first))
	}
	for s.left > 0 {
		if !s.end.IsZero() && !s.cfg.Now().Before(s.end) {
			return res, afterHead(ErrTotal)
		}
		if !s.cfg.Live(s.entry) {
			return res, afterHead(ErrRevoked)
		}
		n, granted, err := s.take(min(Chunk, s.left))
		switch {
		case err != nil:
			return res, afterHead(err)
		case s.ctx.Err() != nil:
			return res, afterHead(ErrCanceled)
		case n == 0 && !s.eof && granted == 0:
			return res, afterHead(ErrSpent)
		case n == 0 && s.plan.Mode == Known:
			return res, afterHead(ErrTruncated)
		case n == 0:
			return res, nil
		case !s.cfg.Live(s.entry):
			return res, afterHead(ErrRevoked)
		}
		if err := s.write(w, s.buf[:n]); err != nil {
			return res, err
		}
		res.Written += int64(n)
		s.left -= int64(n)
	}
	res.Capped = s.plan.Mode == CloseDelimited
	return res, nil
}

// take reads up to want bytes within the allowance: it takes want, fills the buffer to it (or
// to the end of the body), and refunds only what was not received. Bytes a failed read did
// receive stay charged.
func (s *Stream) take(want int64) (int, int64, error) {
	granted := s.allow.Take(want)
	n, err := s.fill(s.buf[:granted])
	s.allow.Refund(granted - int64(n))
	return n, granted, err
}

// fill reads until p is full, the body ends or a read fails.
func (s *Stream) fill(p []byte) (int, error) {
	n, empty := 0, 0
	for n < len(p) && !s.eof {
		limit, kind := s.cfg.Idle, ErrIdle
		if !s.started {
			limit, kind = s.cfg.Setup, ErrSetup
		}
		at, kind := s.bound(limit, kind)
		s.limit = kind
		if err := s.body.SetReadDeadline(at); err != nil {
			return n, s.cause(err)
		}
		m, err := s.body.Read(p[n:])
		n += m
		if m > 0 {
			s.started = true
		}
		switch {
		case err == io.EOF, err == io.ErrUnexpectedEOF && s.soft:
			s.eof = true
		case err != nil:
			return n, s.cause(err)
		case m == 0:
			if empty++; empty >= stalls {
				return n, ErrUpstream
			}
		default:
			empty = 0
		}
	}
	return n, nil
}

// bound is now+limit, or the Total deadline when that comes first.
func (s *Stream) bound(limit time.Duration, kind *Error) (time.Time, *Error) {
	at := s.cfg.Now().Add(limit)
	if !s.end.IsZero() && !at.Before(s.end) {
		return s.end, ErrTotal
	}
	return at, kind
}

// cause names a failed read without passing on anything it carried.
func (s *Stream) cause(err error) error {
	select {
	case <-s.entry.Revoked():
		if s.ctx.Err() == nil {
			return ErrRevoked
		}
	default:
	}
	switch {
	case s.ctx.Err() != nil:
		return ErrCanceled
	case errors.Is(err, transport.ErrTimeout):
		return s.limit
	}
	return ErrUpstream
}

func (s *Stream) write(w io.Writer, p []byte) error {
	if d, ok := w.(interface{ SetWriteDeadline(time.Time) error }); ok {
		at, _ := s.bound(s.cfg.Idle, ErrIdle)
		if d.SetWriteDeadline(at) != nil {
			return s.wrote()
		}
	}
	n, err := w.Write(p)
	if err != nil || n != len(p) {
		return s.wrote()
	}
	return nil
}

func (s *Stream) wrote() error {
	if s.ctx.Err() != nil {
		return afterHead(ErrCanceled)
	}
	return ErrWrite
}

func clearDeadline(w io.Writer) {
	if d, ok := w.(interface{ SetWriteDeadline(time.Time) error }); ok {
		d.SetWriteDeadline(time.Time{})
	}
}

// afterHead is err as Copy returns it: the head has been sent, so there is no status left to send.
func afterHead(err error) error {
	var e *Error
	if errors.As(err, &e) {
		return &Error{reason: e.reason}
	}
	return &Error{reason: ErrUpstream.reason}
}

// Close stops watching and releases the body. It is idempotent and safe to call at any time
// after Prepare, also while Copy runs: the blocked read then fails and Copy returns.
func (s *Stream) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()
	close(s.stop)
	<-s.watched
	s.body.Close()
}
