package server

import (
	"net"
	"net/netip"
	"sync"
)

// perSourceConns is how many of the global slots one remote address may hold at once.
// A TV (or a browser, at six per host) stays well under it; with MaxConns 64, one LAN host
// that opens idle sockets can take a quarter of the slots, not all of them (F-T8-03).
const perSourceConns = 16

// limitListener accepts at most n connections at once: a slot is taken before Accept and
// given back when the accepted connection is closed (once, however often Close is called).
// Each remote IP address may also hold at most perSourceConns connections: one more from
// that address is closed as soon as it is accepted, and Accept goes on to the next, so a
// single host cannot keep every slot and hold other hosts in the backlog.
//
// Sources are keyed by IP address alone: IPv4-mapped IPv6 counts as its IPv4 address, and
// the IPv6 zone is dropped. A remote address that is not an IP (in-memory test listeners)
// is held only to the global cap. The sources map has an entry only while that address
// holds a connection, so it never has more than n entries.
type limitListener struct {
	net.Listener
	sem       chan struct{}
	done      chan struct{}
	closeOnce sync.Once
	perSource int

	mu      sync.Mutex
	sources map[netip.Addr]int
}

func newLimitListener(l net.Listener, n int) net.Listener {
	return &limitListener{Listener: l, sem: make(chan struct{}, n), done: make(chan struct{}),
		perSource: perSourceConns, sources: map[netip.Addr]int{}}
}

func (l *limitListener) Accept() (net.Conn, error) {
	select {
	case l.sem <- struct{}{}:
	case <-l.done:
		return nil, net.ErrClosed
	}
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			<-l.sem
			return nil, err
		}
		src, ok := sourceOf(c.RemoteAddr())
		if !ok {
			return &limitConn{Conn: c, release: func() { <-l.sem }}, nil
		}
		if l.admit(src) {
			return &limitConn{Conn: c, release: func() { l.leave(src); <-l.sem }}, nil
		}
		// Over its source's cap: the global slot stays with this Accept. Close of the
		// listener ends the loop through the inner Accept's error.
		_ = c.Close()
	}
}

func (l *limitListener) admit(src netip.Addr) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.sources[src] >= l.perSource {
		return false
	}
	l.sources[src]++
	return true
}

func (l *limitListener) leave(src netip.Addr) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.sources[src]--; l.sources[src] <= 0 {
		delete(l.sources, src)
	}
}

// sourceOf is the IP address that a connection's slots are counted against.
func sourceOf(a net.Addr) (netip.Addr, bool) {
	var ap netip.AddrPort
	switch t := a.(type) {
	case *net.TCPAddr:
		ap = t.AddrPort()
	case nil:
		return netip.Addr{}, false
	default:
		p, err := netip.ParseAddrPort(a.String())
		if err != nil {
			return netip.Addr{}, false
		}
		ap = p
	}
	ip := ap.Addr()
	if !ip.IsValid() {
		return netip.Addr{}, false
	}
	return ip.Unmap().WithZone(""), true
}

func (l *limitListener) Close() error {
	err := l.Listener.Close()
	l.closeOnce.Do(func() { close(l.done) })
	return err
}

type limitConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *limitConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}
