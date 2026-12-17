package transport

import (
	"io"
	"net"
	"os"
	"sync"
	"time"
)

// memPipe is a net.Conn pair over unbounded in-memory buffers: writes never block (unlike net.Pipe,
// which deadlocks a TLS alert against a server mid-flight) and no operating-system socket is involved.
func memPipe() (net.Conn, net.Conn) {
	a, b := newQueue(), newQueue()
	return &memConn{r: a, w: b}, &memConn{r: b, w: a}
}

type queue struct {
	mu     sync.Mutex
	buf    []byte
	eof    bool // the writer hung up: drain, then io.EOF
	closed bool // the reader hung up: writes fail
	wake   chan struct{}
}

func newQueue() *queue { return &queue{wake: make(chan struct{})} }

func (q *queue) signal() { close(q.wake); q.wake = make(chan struct{}) }

type memConn struct {
	r, w *queue
	mu   sync.Mutex
	rdl  time.Time
	once sync.Once
}

type memAddr struct{}

func (memAddr) Network() string { return "mem" }
func (memAddr) String() string  { return "mem" }

func (c *memConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		c.mu.Lock()
		dl := c.rdl
		c.mu.Unlock()
		c.r.mu.Lock()
		switch {
		case c.r.closed:
			c.r.mu.Unlock()
			return 0, io.ErrClosedPipe
		case len(c.r.buf) > 0:
			n := copy(p, c.r.buf)
			c.r.buf = c.r.buf[n:]
			c.r.mu.Unlock()
			return n, nil
		case c.r.eof:
			c.r.mu.Unlock()
			return 0, io.EOF
		}
		wake := c.r.wake
		c.r.mu.Unlock()
		var expire <-chan time.Time
		if !dl.IsZero() {
			d := time.Until(dl)
			if d <= 0 {
				return 0, os.ErrDeadlineExceeded
			}
			t := time.NewTimer(d)
			expire = t.C
			defer t.Stop()
		}
		select {
		case <-wake:
		case <-expire:
			return 0, os.ErrDeadlineExceeded
		}
	}
}

func (c *memConn) Write(p []byte) (int, error) {
	c.r.mu.Lock()
	selfClosed := c.r.closed
	c.r.mu.Unlock()
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	if c.w.closed || c.w.eof || selfClosed {
		return 0, io.ErrClosedPipe
	}
	c.w.buf = append(c.w.buf, p...)
	c.w.signal()
	return len(p), nil
}

func (c *memConn) Close() error {
	c.once.Do(func() {
		c.r.mu.Lock()
		c.r.closed = true
		c.r.signal()
		c.r.mu.Unlock()
		c.w.mu.Lock()
		c.w.eof = true
		c.w.signal()
		c.w.mu.Unlock()
	})
	return nil
}

func (c *memConn) LocalAddr() net.Addr  { return memAddr{} }
func (c *memConn) RemoteAddr() net.Addr { return memAddr{} }

func (c *memConn) SetDeadline(t time.Time) error { return c.SetReadDeadline(t) }
func (c *memConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.rdl = t
	c.mu.Unlock()
	c.r.mu.Lock()
	c.r.signal() // wake a blocked Read so it sees the new deadline
	c.r.mu.Unlock()
	return nil
}
func (c *memConn) SetWriteDeadline(time.Time) error { return nil }
