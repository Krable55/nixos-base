package server

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// T8c (F-T8-03): one source address may hold at most perSourceConns of the global slots.
// Loopback cannot vary its source on macOS beyond 127.0.0.1 and ::1, so most tests feed
// connections with injected remote addresses through fakeAcceptor.

// addrConn is an idle connection with a chosen remote address that counts its Closes.
type addrConn struct {
	remote net.Addr
	closes atomic.Int32
}

func (c *addrConn) Read([]byte) (int, error)         { return 0, io.EOF }
func (c *addrConn) Write(p []byte) (int, error)      { return len(p), nil }
func (c *addrConn) Close() error                     { c.closes.Add(1); return nil }
func (c *addrConn) LocalAddr() net.Addr              { return &net.TCPAddr{IP: net.IPv4(10, 0, 0, 254), Port: 6263} }
func (c *addrConn) RemoteAddr() net.Addr             { return c.remote }
func (c *addrConn) SetDeadline(time.Time) error      { return nil }
func (c *addrConn) SetReadDeadline(time.Time) error  { return nil }
func (c *addrConn) SetWriteDeadline(time.Time) error { return nil }

func tcpFrom(s string) *addrConn {
	ap := netip.MustParseAddrPort(s)
	return &addrConn{remote: net.TCPAddrFromAddrPort(ap)}
}

// fakeAcceptor hands out queued connections (or errors) in order; Accept blocks when empty.
type fakeAcceptor struct {
	q    chan any // net.Conn or error
	done chan struct{}
	once sync.Once
}

func newFakeAcceptor() *fakeAcceptor {
	return &fakeAcceptor{q: make(chan any, 1024), done: make(chan struct{})}
}

func (f *fakeAcceptor) Accept() (net.Conn, error) {
	select {
	case v := <-f.q:
		if err, ok := v.(error); ok {
			return nil, err
		}
		return v.(net.Conn), nil
	case <-f.done:
		return nil, net.ErrClosed
	}
}
func (f *fakeAcceptor) Close() error   { f.once.Do(func() { close(f.done) }); return nil }
func (f *fakeAcceptor) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4zero, Port: 6263} }

// acceptLoop runs Accept until it fails, sending each accepted connection on the channel.
func acceptLoop(l net.Listener) (<-chan net.Conn, <-chan error) {
	got, end := make(chan net.Conn, 1024), make(chan error, 1)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				end <- err
				return
			}
			got <- c
		}
	}()
	return got, end
}

func take(t *testing.T, got <-chan net.Conn, n int, what string) []net.Conn {
	t.Helper()
	var out []net.Conn
	for i := 0; i < n; i++ {
		select {
		case c := <-got:
			out = append(out, c)
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: accepted %d, want %d", what, i, n)
		}
	}
	return out
}

func none(t *testing.T, got <-chan net.Conn, what string) {
	t.Helper()
	select {
	case c := <-got:
		t.Fatalf("%s: unexpected accept from %v", what, c.RemoteAddr())
	case <-time.After(100 * time.Millisecond):
	}
}

func waitRefused(t *testing.T, cs []*addrConn, what string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for _, c := range cs {
		for c.closes.Load() == 0 {
			if time.Now().After(deadline) {
				t.Fatalf("%s: over-cap connection from %v left open", what, c.remote)
			}
			time.Sleep(time.Millisecond)
		}
	}
}

// RED core: 64 idle sockets from one source take only perSourceConns slots; the rest are
// closed at once, a second source is served at once, and four sources fill the global cap.
func TestPerSourceCapSharesGlobalCapacity(t *testing.T) {
	f := newFakeAcceptor()
	l := newLimitListener(f, 64)
	defer l.Close()
	got, _ := acceptLoop(l)

	var flood []*addrConn
	for i := 0; i < 64; i++ {
		c := tcpFrom("192.168.50.66:" + itoa(40000+i))
		flood = append(flood, c)
		f.q <- c
	}
	held := take(t, got, 16, "one source")
	waitRefused(t, flood[16:], "one source")
	none(t, got, "one source over its cap")
	for _, c := range flood {
		if n := c.closes.Load(); n > 1 {
			t.Fatalf("connection closed %d times", n)
		}
	}
	for _, c := range flood[:16] {
		if c.closes.Load() != 0 {
			t.Fatal("an accepted connection was closed by the listener")
		}
	}

	// A different host (the TV's health check) is accepted with no wait.
	start := time.Now()
	f.q <- tcpFrom("192.168.50.20:5000")
	take(t, got, 1, "second source")
	if d := time.Since(start); d > time.Second {
		t.Fatalf("second source waited %v", d)
	}

	// Sources 2..4 fill the remaining global capacity: 16 + 16*3 = 64.
	for i := 1; i < 16; i++ {
		f.q <- tcpFrom("192.168.50.20:" + itoa(5000+i))
	}
	for _, h := range []string{"192.168.50.21", "192.168.50.22"} {
		for i := 0; i < 16; i++ {
			f.q <- tcpFrom(h + ":" + itoa(6000+i))
		}
	}
	take(t, got, 47, "sources 2-4")
	waiter := tcpFrom("192.168.50.23:7000")
	f.q <- waiter
	none(t, got, "global cap of 64")
	if waiter.closes.Load() != 0 {
		t.Fatal("a source under its cap was refused at the global cap instead of waiting")
	}
	held[0].Close()
	held[0].Close() // once only
	take(t, got, 1, "slot freed by close")
	none(t, got, "double close freed a second slot")
}

// IPv4-mapped IPv6 is the same host as IPv4; distinct IPv6 addresses are distinct hosts;
// the IPv6 zone does not split a host.
func TestPerSourceCapAddressForms(t *testing.T) {
	f := newFakeAcceptor()
	l := newLimitListener(f, 64)
	defer l.Close()
	got, _ := acceptLoop(l)

	for i := 0; i < 8; i++ {
		f.q <- tcpFrom("10.1.2.3:" + itoa(1000+i))
		f.q <- tcpFrom("[::ffff:10.1.2.3]:" + itoa(2000+i))
	}
	take(t, got, 16, "v4 and mapped")
	extra := tcpFrom("[::ffff:10.1.2.3]:3000")
	f.q <- extra
	waitRefused(t, []*addrConn{extra}, "mapped over cap")
	none(t, got, "mapped over cap")

	for i := 0; i < 8; i++ {
		f.q <- tcpFrom("[fe80::1%en0]:" + itoa(1000+i))
		f.q <- tcpFrom("[fe80::1%en1]:" + itoa(2000+i))
	}
	take(t, got, 16, "v6 zones")
	z := tcpFrom("[fe80::1%en2]:3000")
	f.q <- z
	waitRefused(t, []*addrConn{z}, "v6 zone over cap")

	for i := 0; i < 16; i++ {
		f.q <- tcpFrom("[2001:db8::1]:" + itoa(1000+i))
	}
	take(t, got, 16, "2001:db8::1")
	f.q <- tcpFrom("[2001:db8::2]:1000")
	take(t, got, 1, "2001:db8::2 is a different host")
}

// A temporary Accept error between over-cap closes gives back no slot twice and loses none.
func TestPerSourceCapAcceptErrors(t *testing.T) {
	f := newFakeAcceptor()
	l := newLimitListener(f, 2)
	defer l.Close()
	tmp := &net.OpError{Op: "accept", Err: errors.New("temporary")}
	for i := 0; i < 20; i++ {
		f.q <- tmp
	}
	for i := 0; i < 20; i++ {
		if _, err := l.Accept(); err == nil {
			t.Fatal("Accept hid an error")
		}
	}
	a, b := tcpFrom("10.0.0.1:1"), tcpFrom("10.0.0.2:1")
	f.q <- a
	f.q <- b
	got, _ := acceptLoop(l)
	take(t, got, 2, "both slots survive 20 errors")
}

// Closing the listener ends an Accept that is closing over-cap connections or waiting.
func TestPerSourceCapListenerClose(t *testing.T) {
	f := newFakeAcceptor()
	l := newLimitListener(f, 64)
	got, end := acceptLoop(l)
	for i := 0; i < 16; i++ {
		f.q <- tcpFrom("10.9.9.9:" + itoa(i+1))
	}
	held := take(t, got, 16, "fill one source")
	for i := 0; i < 100; i++ {
		f.q <- tcpFrom("10.9.9.9:" + itoa(i+100))
	}
	time.Sleep(50 * time.Millisecond)
	l.Close()
	select {
	case err := <-end:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("Accept after Close: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Accept still running after Close")
	}
	for _, c := range held {
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// Raw TCP end to end: 64 idle sockets from 127.0.0.1 (dual-stack listener, so they arrive
// as ::ffff:127.0.0.1) no longer delay /healthz from ::1, and the extra 48 are closed at once.
func TestPerSourceCapRawTCPHealth(t *testing.T) {
	inner, err := net.Listen("tcp", "[::]:0")
	if err != nil {
		t.Skip("no dual-stack listener:", err)
	}
	r := newRigOn(t, inner)
	_, port, _ := net.SplitHostPort(r.addr)
	var idle []net.Conn
	for i := 0; i < 64; i++ {
		c, err := net.DialTimeout("tcp4", "127.0.0.1:"+port, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		idle = append(idle, c)
		defer c.Close()
	}
	time.Sleep(300 * time.Millisecond)
	h, err := net.DialTimeout("tcp6", "[::1]:"+port, 5*time.Second)
	if err != nil {
		t.Skip("no ::1:", err)
	}
	defer h.Close()
	start := time.Now()
	_ = h.SetDeadline(time.Now().Add(15 * time.Second))
	io.WriteString(h, "GET /healthz HTTP/1.1\r\nHost: 127.0.0.1:"+port+"\r\nConnection: close\r\n\r\n")
	line, err := bufio.NewReader(h).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "HTTP/1.1 200") {
		t.Fatalf("healthz from ::1: %q %v", line, err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("healthz from a second source waited %v behind 64 idle sockets", d)
	}
	// Count the idle sockets the server closed (EOF) without waiting for the header timeout.
	closed := 0
	for _, c := range idle {
		_ = c.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
		if _, err := c.Read(make([]byte, 1)); err != nil && !isTimeout(err) {
			closed++
		}
	}
	if closed != 48 {
		t.Fatalf("server closed %d of 64 idle sockets from one source, want 48", closed)
	}
}

// Normal keep-alive from one TV is untouched: several requests on one connection, plus a
// handful of parallel connections, all from 127.0.0.1.
func TestPerSourceCapKeepAlive(t *testing.T) {
	r := newRig(t)
	var cs []net.Conn
	for i := 0; i < 8; i++ {
		cs = append(cs, r.dial())
	}
	for round := 0; round < 3; round++ {
		for _, c := range cs {
			io.WriteString(c, "GET /healthz HTTP/1.1\r\nHost: "+r.host+"\r\n\r\n")
		}
	}
	for _, c := range cs {
		br := bufio.NewReader(c)
		for round := 0; round < 3; round++ {
			if got := readResp(t, br, "GET"); got.status != 200 {
				t.Fatalf("keep-alive round %d: %d", round, got.status)
			}
		}
	}
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// spreadListener is a real TCP listener whose connections report a new remote address each
// (10.77.x.y), so a test from 127.0.0.1 can exercise the global cap rather than one source's.
type spreadListener struct {
	net.Listener
	n atomic.Int32
}

type spreadConn struct {
	net.Conn
	remote net.Addr
}

func (c *spreadConn) RemoteAddr() net.Addr { return c.remote }

func (l *spreadListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	i := l.n.Add(1)
	return &spreadConn{Conn: c, remote: &net.TCPAddr{IP: net.IPv4(10, 77, byte(i>>8), byte(i)), Port: 50000}}, nil
}

func spreadSources(t testing.TB) net.Listener {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return &spreadListener{Listener: l}
}

// The sources map never outgrows the global cap and is empty once every connection closes,
// however many distinct addresses come and go.
func TestPerSourceCapMapBounded(t *testing.T) {
	f := newFakeAcceptor()
	l := newLimitListener(f, 8)
	defer l.Close()
	ll := l.(*limitListener)
	size := func() int { ll.mu.Lock(); defer ll.mu.Unlock(); return len(ll.sources) }
	got, _ := acceptLoop(l)
	for round := 0; round < 50; round++ {
		for i := 0; i < 8; i++ {
			f.q <- tcpFrom(netip.AddrFrom4([4]byte{10, byte(round), 0, byte(i)}).String() + ":1")
		}
		held := take(t, got, 8, "round")
		if n := size(); n > 8 {
			t.Fatalf("sources map has %d entries with a cap of 8", n)
		}
		for _, c := range held {
			c.Close()
			c.Close()
		}
	}
	if n := size(); n != 0 {
		t.Fatalf("sources map keeps %d entries after every close", n)
	}
}
