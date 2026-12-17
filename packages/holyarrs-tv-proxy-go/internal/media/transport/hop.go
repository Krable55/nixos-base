package transport

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"time"

	"holyarrs-tv-proxy-go/internal/ssrf"
)

// call runs f and abandons it when ctx ends, so a dependency that ignores its
// context cannot hold a request. A value that arrives late goes to discard.
func call[T any](ctx context.Context, f func() (T, error), discard func(T)) (T, error) {
	type result struct {
		v   T
		err error
	}
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, err
	}
	done := make(chan result, 1)
	go func() {
		v, err := f()
		done <- result{v, err}
	}()
	select {
	case r := <-done:
		return r.v, r.err
	case <-ctx.Done():
		go func() {
			if r := <-done; r.err == nil && discard != nil {
				discard(r.v)
			}
		}()
		var zero T
		return zero, ctx.Err()
	}
}

// failure turns whatever went wrong into the fixed Error to report. A dead
// context outranks every other cause, since it is what actually ended the work.
func failure(setup, parent context.Context, reason *Error) error {
	if parent.Err() != nil {
		return &Error{reason: ErrCanceled.reason, cause: parent.Err()}
	}
	// The socket deadline and the context timer fire together: past the
	// deadline the clock decides, not whichever fired first.
	if dl, ok := setup.Deadline(); setup.Err() != nil || ok && !time.Now().Before(dl) {
		return &Error{reason: ErrTimeout.reason, cause: context.DeadlineExceeded}
	}
	return reason
}

func (c *Client) lookup(ctx context.Context, host string) ([]string, error) {
	addrs, err := call(ctx, func() ([]netip.Addr, error) { return c.resolver.LookupNetIP(ctx, "ip", host) }, nil)
	if err != nil {
		return nil, ErrResolve
	}
	out := make([]string, len(addrs))
	for i, a := range addrs {
		out[i] = a.String()
	}
	return out, nil
}

func (c *Client) tlsConfig(host string) *tls.Config {
	cfg := &tls.Config{}
	if c.tls != nil {
		cfg = c.tls.Clone()
	}
	cfg.ServerName = host
	cfg.InsecureSkipVerify = false
	cfg.NextProtos = []string{"http/1.1"}
	if cfg.MinVersion < tls.VersionTLS12 {
		cfg.MinVersion = tls.VersionTLS12
	}
	return cfg
}

// connect dials the validated address and completes TLS for host.
func (c *Client) connect(ctx context.Context, addr netip.Addr) (net.Conn, error) {
	target := net.JoinHostPort(addr.String(), "443")
	raw, err := call(ctx, func() (net.Conn, error) { return c.dialer.DialContext(ctx, "tcp", target) },
		func(late net.Conn) { late.Close() })
	if err != nil || raw == nil {
		return nil, ErrDial
	}
	return raw, nil
}

// handshake runs TLS over raw. The caller owns closing raw on error.
func (c *Client) handshake(ctx context.Context, raw net.Conn, host string) (net.Conn, error) {
	tc := tls.Client(raw, c.tlsConfig(host))
	if err := tc.HandshakeContext(ctx); err != nil {
		return nil, ErrTLS
	}
	return tc, nil
}

// buildRequest is the exact request Python sends: four headers, no more.
func buildRequest(v ssrf.Video, rng string) []byte {
	b := make([]byte, 0, 256)
	b = append(b, "GET "...)
	b = append(b, v.Target...)
	b = append(b, " HTTP/1.1\r\nHost: "...)
	b = append(b, v.Host...)
	b = append(b, "\r\n"...)
	if rng != "" {
		b = append(b, "Range: "...)
		b = append(b, rng...)
		b = append(b, "\r\n"...)
	}
	b = append(b, "Accept-Encoding: identity\r\nUser-Agent: holyarrs-tv-proxy/1\r\n\r\n"...)
	return b
}

// hop sends one request to one validated destination and returns the parsed
// head with the live connection behind it. On error the connection is closed.
func (c *Client) hop(setup, parent context.Context, v ssrf.Video, family int, rng string) (net.Conn, *parsed, error) {
	answers, err := c.lookup(setup, v.Host)
	if err != nil {
		return nil, nil, failure(setup, parent, err.(*Error))
	}
	chosen, err := ssrf.SelectAddress(answers, family)
	if err != nil {
		if errors.Is(err, ssrf.ErrNoAddress) {
			return nil, nil, failure(setup, parent, ErrNoAddress)
		}
		return nil, nil, failure(setup, parent, ErrAddress)
	}
	raw, err := c.connect(setup, chosen)
	if err != nil {
		return nil, nil, failure(setup, parent, err.(*Error))
	}
	stop := context.AfterFunc(setup, func() { raw.Close() })
	conn, head, err := c.exchange(setup, raw, v, rng)
	if err != nil {
		stop()
		raw.Close()
		return nil, nil, failure(setup, parent, err.(*Error))
	}
	if !stop() { // the deadline fired while the head was arriving
		raw.Close()
		return nil, nil, failure(setup, parent, ErrTimeout)
	}
	return conn, head, nil
}

func (c *Client) exchange(ctx context.Context, raw net.Conn, v ssrf.Video, rng string) (net.Conn, *parsed, error) {
	if dl, ok := ctx.Deadline(); ok {
		raw.SetDeadline(dl)
	}
	conn, err := c.handshake(ctx, raw, v.Host)
	if err != nil {
		return nil, nil, err
	}
	if _, err := conn.Write(buildRequest(v, rng)); err != nil {
		return nil, nil, ErrRequest
	}
	br := bufio.NewReaderSize(conn, maxHead) // a line may be as long as the whole block
	head, err := readHead(br)
	if err != nil {
		return nil, nil, err
	}
	p, err := parseHead(head, br)
	if err != nil {
		return nil, nil, err
	}
	raw.SetDeadline(time.Time{})
	return conn, p, nil
}
