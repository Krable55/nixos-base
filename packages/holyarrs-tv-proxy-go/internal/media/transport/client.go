// Package transport is the hardened outbound path for the media relay: it
// resolves, validates, dials, verifies and follows redirects for Googlevideo
// URLs and nothing else. It is not a general HTTP client. DNS and dialling are
// injected; the package itself never looks up a name, never reads the
// environment and never opens a socket.
//
// Policy comes from internal/ssrf (host family, special-purpose address
// table, redirect resolution). Every hop is parsed again, resolved again and
// validated again, and the connection goes to the one validated IP literal
// with the TLS server name set to the original host name.
package transport

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/netip"
	"strings"
	"time"

	"holyarrs-tv-proxy-go/internal/ssrf"
)

// SetupTimeout is how long all hops together may take to reach the first
// header block (Python's SETUP_TIMEOUT).
const SetupTimeout = 5 * time.Second

// Resolver returns every address of host. *net.Resolver satisfies it.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Dialer opens a TCP connection. It is only ever given an IP literal and
// port 443, never a host name. *net.Dialer satisfies it.
type Dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// Config wires the dependencies.
type Config struct {
	Resolver Resolver
	Dialer   Dialer
	// TLS carries trust settings only (RootCAs, Time, ...). ServerName,
	// NextProtos, MinVersion and verification are always overridden.
	TLS *tls.Config
	// Setup bounds resolution, dialling, handshake, request and header read
	// across all hops. Zero means the package default SetupTimeout.
	Setup time.Duration
}

// Client opens Googlevideo URLs. It is safe for concurrent use.
type Client struct {
	resolver Resolver
	dialer   Dialer
	tls      *tls.Config
	setup    time.Duration
}

// New validates cfg.
func New(cfg Config) (*Client, error) {
	if cfg.Resolver == nil || cfg.Dialer == nil {
		return nil, &Error{reason: "config"}
	}
	setup := cfg.Setup
	if setup <= 0 {
		setup = SetupTimeout
	}
	return &Client{resolver: cfg.Resolver, dialer: cfg.Dialer, tls: cfg.TLS, setup: setup}, nil
}

// Request is the whole of what a caller may ask for.
type Request struct {
	URL   string // the upstream https URL
	Range string // the TV's single Range value, or ""
}

// Body is a streamed response body.
type Body interface {
	io.ReadCloser
	// SetReadDeadline bounds the next reads (the relay's idle timeout).
	SetReadDeadline(t time.Time) error
}

// Response is the final answer of a redirect chain. Nothing in it identifies
// the URL that produced it.
type Response struct {
	Status int
	// Header is as received, duplicates kept, so the caller sees Content-Length,
	// Transfer-Encoding and Content-Encoding exactly as sent.
	Header map[string][]string
	// ContentLength is the declared length, or -1 when unknown or chunked.
	ContentLength int64
	// Chunked reports Transfer-Encoding: chunked framing.
	Chunked bool
	Body    Body
	// Redirects is how many redirects were followed.
	Redirects int
}

// wellFormed rejects what the policy refuses before any parsing: fragments
// and percent escapes that are not "%" plus two hex digits.
func wellFormed(s string) bool {
	if strings.IndexByte(s, '#') >= 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			continue
		}
		if i+2 >= len(s) || !isHex(s[i+1]) || !isHex(s[i+2]) {
			return false
		}
		i += 2
	}
	return true
}

// printable is "!".."~" without a backslash, as Python checks a Location.
func printable(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '!' || s[i] > '~' || s[i] == '\\' {
			return false
		}
	}
	return true
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func rangeOK(r string) bool {
	if len(r) > 100 {
		return false
	}
	for i := 0; i < len(r); i++ {
		if r[i] < ' ' || r[i] > '~' {
			return false
		}
	}
	return true
}

// Open follows req to its final answer within the setup deadline.
func (c *Client) Open(parent context.Context, req Request) (*Response, error) {
	if !rangeOK(req.Range) {
		return nil, ErrRequest
	}
	if !wellFormed(req.URL) {
		return nil, ErrDestination
	}
	video, ok := ssrf.ParseVideoURL(req.URL)
	if !ok {
		return nil, ErrDestination
	}
	setup, cancel := context.WithTimeout(parent, c.setup)
	defer cancel()
	family := video.FamilyOr(0)
	for redirects := 0; ; redirects++ {
		conn, p, err := c.hop(setup, parent, video, family, req.Range)
		if err != nil {
			return nil, err
		}
		if !redirect(p.status) {
			return newResponse(parent, conn, p, redirects), nil
		}
		conn.Close() // the redirect body is never read
		location := p.header.Get("Location")
		if redirects == ssrf.MostRedirects {
			// Python never parses the joined URL of the answer past the limit: an
			// empty or unprintable Location is "destination", anything else "redirects".
			if location == "" || !printable(location) {
				return nil, ErrDestination
			}
			return nil, ErrRedirects
		}
		if !wellFormed(location) {
			return nil, ErrDestination
		}
		next, err := video.Redirect(location)
		if err != nil {
			return nil, ErrDestination
		}
		video = next
		family = video.FamilyOr(family)
	}
}

func redirect(status int) bool {
	switch status {
	case 301, 302, 303, 307, 308:
		return true
	}
	return false
}
