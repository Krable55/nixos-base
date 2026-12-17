package server

import (
	"io"
	"net"
	"os"
	"sync"
	"time"
)

// An in-memory listener whose connections support half-close and read deadlines, so the
// parser fuzz can run thousands of inputs a second without the host's loopback limits
// (a plain net/http server on macOS loopback starts dropping SYNs after ~800 rapid
// connections; see the T6a2 report).

type halfPipe struct {
	mu       sync.Mutex
	cond     *sync.Cond
	buf      []byte
	eof      bool // writer closed: reads drain buf then see io.EOF
	closed   bool // reader closed
	deadline time.Time
}

func newHalfPipe() *halfPipe {
	h := &halfPipe{}
	h.cond = sync.NewCond(&h.mu)
	return h
}

func (h *halfPipe) read(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for {
		switch {
		case h.closed:
			return 0, net.ErrClosed
		case len(h.buf) > 0:
			n := copy(p, h.buf)
			h.buf = h.buf[n:]
			return n, nil
		case h.eof:
			return 0, io.EOF
		case !h.deadline.IsZero() && !time.Now().Before(h.deadline):
			return 0, os.ErrDeadlineExceeded
		}
		h.cond.Wait()
	}
}

func (h *halfPipe) write(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.eof {
		return 0, net.ErrClosed
	}
	h.buf = append(h.buf, p...)
	h.cond.Broadcast()
	return len(p), nil
}

func (h *halfPipe) setDeadline(t time.Time) {
	h.mu.Lock()
	h.deadline = t
	h.cond.Broadcast()
	h.mu.Unlock()
	if !t.IsZero() {
		time.AfterFunc(time.Until(t)+time.Millisecond, func() {
			h.mu.Lock()
			h.cond.Broadcast()
			h.mu.Unlock()
		})
	}
}

func (h *halfPipe) closeWrite() { h.mu.Lock(); h.eof = true; h.cond.Broadcast(); h.mu.Unlock() }
func (h *halfPipe) closeRead()  { h.mu.Lock(); h.closed = true; h.cond.Broadcast(); h.mu.Unlock() }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "tcp" }
func (pipeAddr) String() string  { return "127.0.0.1:1" }

type pipeConn struct{ in, out *halfPipe }

func (c *pipeConn) Read(p []byte) (int, error)  { return c.in.read(p) }
func (c *pipeConn) Write(p []byte) (int, error) { return c.out.write(p) }
func (c *pipeConn) Close() error                { c.in.closeRead(); c.out.closeWrite(); return nil }
func (c *pipeConn) CloseWrite() error           { c.out.closeWrite(); return nil }
func (c *pipeConn) LocalAddr() net.Addr         { return pipeAddr{} }
func (c *pipeConn) RemoteAddr() net.Addr        { return pipeAddr{} }
func (c *pipeConn) SetDeadline(t time.Time) error {
	c.in.setDeadline(t)
	return nil
}
func (c *pipeConn) SetReadDeadline(t time.Time) error { c.in.setDeadline(t); return nil }
func (c *pipeConn) SetWriteDeadline(time.Time) error  { return nil }

type pipeListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{conns: make(chan net.Conn), done: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *pipeListener) Addr() net.Addr { return pipeAddr{} }

// dial returns the client end of a new connection.
func (l *pipeListener) dial() (*pipeConn, error) {
	a, b := newHalfPipe(), newHalfPipe()
	select {
	case l.conns <- &pipeConn{in: a, out: b}:
		return &pipeConn{in: b, out: a}, nil
	case <-l.done:
		return nil, net.ErrClosed
	case <-time.After(5 * time.Second):
		return nil, os.ErrDeadlineExceeded
	}
}
