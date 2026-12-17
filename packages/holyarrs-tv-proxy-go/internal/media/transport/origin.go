package transport

import (
	"bufio"
	"context"
	"crypto/tls"
	"net"
	"net/netip"
	"strings"
	"time"
)

// HLSOriginConfig wires an HLSOrigin.
type HLSOriginConfig struct {
	// BaseURL is the operator-configured HolyArrs origin: http or https, no userinfo, query or
	// fragment, printable ASCII. Its path (trailing slashes removed) prefixes every request path.
	BaseURL string
	// Key is read on every Open. An empty key is ErrNoKey before any dial.
	Key func() string
	// Dial opens the TCP connection to host:port (the configured host, which may be a name;
	// the origin is trusted configuration and is not address-filtered).
	Dial func(ctx context.Context, network, hostport string) (net.Conn, error)
	// TLS carries trust settings only (RootCAs, Time, ...). ServerName, NextProtos, MinVersion
	// and verification are always overridden.
	TLS *tls.Config
	// Setup bounds connect, handshake, request and header read. Zero means SetupTimeout.
	Setup time.Duration
}

// HLSOrigin opens HolyArrs HLS segment paths on one configured base URL: Python HlsRelay.open.
// Paths are confined, exactly five request headers are sent, a redirect is never followed (a 3xx
// is returned as the answer) and the origin is not address-filtered. Safe for concurrent use.
type HLSOrigin struct{ state func() *originState }

// originMarker is all that printing, logging or encoding an HLSOrigin ever shows.
const originMarker = "transport.HLSOrigin{[redacted]}"

// String returns a fixed marker.
func (HLSOrigin) String() string { return originMarker }

// GoString returns a fixed marker.
func (HLSOrigin) GoString() string { return originMarker }

// MarshalJSON encodes a fixed marker.
func (HLSOrigin) MarshalJSON() ([]byte, error) { return []byte(`"[redacted]"`), nil }

// MarshalText encodes a fixed marker (slog's text handler uses it).
func (HLSOrigin) MarshalText() ([]byte, error) { return []byte("[redacted]"), nil }

// originState is reached only through a closure: fmt prints a func as an address under every
// verb, whereas a pointer field is dereferenced by the verbs that bypass String.
type originState struct {
	secure   bool
	host     string // lowercased name or IP literal without brackets
	hostport string // what Dial is given
	hostHdr  string // the Host header value
	base     string // the base path without trailing slashes ("" for none)
	key      func() string
	dial     func(ctx context.Context, network, hostport string) (net.Conn, error)
	tls      *tls.Config
	setup    time.Duration
}

// ErrNoKey reports that the key reader returned nothing: no connection was made.
var ErrNoKey = &Error{reason: "no key"}

// maxOriginPath bounds a base path and a request path.
const maxOriginPath = 2048

// NewHLSOrigin validates cfg. An unusable BaseURL is ErrDestination; the URL is never echoed.
func NewHLSOrigin(cfg HLSOriginConfig) (*HLSOrigin, error) {
	if cfg.Key == nil || cfg.Dial == nil {
		return nil, &Error{reason: "config"}
	}
	s, ok := parseBase(cfg.BaseURL)
	if !ok {
		return nil, ErrDestination
	}
	s.key, s.dial, s.tls, s.setup = cfg.Key, cfg.Dial, cfg.TLS, cfg.Setup
	if s.setup <= 0 {
		s.setup = SetupTimeout
	}
	return &HLSOrigin{state: func() *originState { return s }}, nil
}

func parseBase(raw string) (*originState, bool) {
	if !printable(raw) {
		return nil, false
	}
	s := &originState{}
	var rest string
	switch {
	case hasPrefixFold(raw, "http://"):
		rest = raw[len("http://"):]
	case hasPrefixFold(raw, "https://"):
		rest, s.secure = raw[len("https://"):], true
	default:
		return nil, false
	}
	if strings.ContainsAny(rest, "?#@") {
		return nil, false
	}
	authority, path := rest, ""
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		authority, path = rest[:i], rest[i:]
	}
	host, port, ok := splitAuthority(authority)
	if !ok {
		return nil, false
	}
	defPort := 80
	if s.secure {
		defPort = 443
	}
	if port == 0 {
		port = defPort
	}
	s.host = host
	bracketed := host
	if strings.IndexByte(host, ':') >= 0 {
		bracketed = "[" + host + "]"
	}
	s.hostport = bracketed + ":" + itoa(port)
	s.hostHdr = bracketed
	if port != defPort {
		s.hostHdr = s.hostport
	}
	s.base = strings.TrimRight(path, "/")
	if len(s.base) > maxOriginPath || s.base != "" && !confined(s.base) {
		return nil, false
	}
	return s, true
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// splitAuthority parses host[:port]. port 0 means absent.
func splitAuthority(a string) (string, int, bool) {
	host, portText := a, ""
	if strings.HasPrefix(a, "[") {
		end := strings.IndexByte(a, ']')
		if end < 0 {
			return "", 0, false
		}
		host, portText = a[1:end], a[end+1:]
		addr, err := netip.ParseAddr(host)
		if err != nil || !addr.Is6() || addr.Zone() != "" {
			return "", 0, false
		}
		host = addr.String()
	} else {
		if i := strings.IndexByte(a, ':'); i >= 0 {
			host, portText = a[:i], a[i:]
		}
		if !hostName(host) {
			return "", 0, false
		}
		host = strings.ToLower(host)
	}
	if portText == "" {
		return host, 0, true
	}
	if portText[0] != ':' {
		return "", 0, false
	}
	port, ok := parsePort(portText[1:])
	return host, port, ok
}

// hostName is a dotted name or IPv4 literal: labels of [A-Za-z0-9_-], not starting or ending
// with '-', at most 253 bytes.
func hostName(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				return false
			}
		}
	}
	return true
}

func parsePort(p string) (int, bool) {
	if p == "" {
		return 0, false
	}
	n := 0
	for i := 0; i < len(p); i++ {
		if p[i] < '0' || p[i] > '9' {
			return 0, false
		}
		if n = n*10 + int(p[i]-'0'); n > 65535 {
			return 0, false
		}
	}
	return n, n != 0
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for ; n > 0; n /= 10 {
		i--
		b[i] = byte('0' + n%10)
	}
	return string(b[i:])
}

// confined reports that p is "/" followed by non-empty segments of [A-Za-z0-9._~-], none of
// them "." or "..": the alphabet hls.Resolve produces, with no escape, query or empty segment.
func confined(p string) bool {
	if len(p) < 2 || p[0] != '/' {
		return false
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		for i := 0; i < len(seg); i++ {
			c := seg[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '~' || c == '-') {
				return false
			}
		}
	}
	return true
}

// keyOK is a non-empty header value of '!'..'~' bytes, at most 256 long.
func keyOK(k string) bool {
	if len(k) > 256 {
		return false
	}
	for i := 0; i < len(k); i++ {
		if k[i] < '!' || k[i] > '~' {
			return false
		}
	}
	return true
}

// request is the exact request Python's HlsRelay.open sends: five headers at most, in order.
func (s *originState) request(path, key, rng string) []byte {
	b := make([]byte, 0, 256+len(path))
	b = append(b, "GET "...)
	b = append(b, s.base...)
	b = append(b, path...)
	b = append(b, " HTTP/1.1\r\nHost: "...)
	b = append(b, s.hostHdr...)
	b = append(b, "\r\nX-Api-Key: "...)
	b = append(b, key...)
	b = append(b, "\r\n"...)
	if rng != "" {
		b = append(b, "Range: "...)
		b = append(b, rng...)
		b = append(b, "\r\n"...)
	}
	b = append(b, "Accept-Encoding: identity\r\nUser-Agent: holyarrs-tv-proxy/1\r\n\r\n"...)
	return b
}

// Open GETs the base path plus path, with rangeValue as the Range header when not empty. path
// must be a confined stream path (see confined). The answer is returned whatever its status;
// a 3xx is not followed. Every error is a fixed-reason *Error.
func (o *HLSOrigin) Open(ctx context.Context, path, rangeValue string) (*Response, error) {
	if o == nil || o.state == nil {
		return nil, &Error{reason: "config"} // not made by NewHLSOrigin
	}
	s := o.state()
	if len(path) > maxOriginPath || !confined(path) || !rangeOK(rangeValue) {
		return nil, ErrRequest
	}
	key := s.key()
	if key == "" {
		return nil, ErrNoKey
	}
	if !keyOK(key) {
		return nil, ErrRequest
	}
	setup, cancel := context.WithTimeout(ctx, s.setup)
	defer cancel()
	raw, err := call(setup, func() (net.Conn, error) { return s.dial(setup, "tcp", s.hostport) },
		func(late net.Conn) {
			if late != nil {
				late.Close()
			}
		})
	if err != nil || raw == nil {
		return nil, originFailure(setup, ctx, ErrDial)
	}
	stop := context.AfterFunc(setup, func() { raw.Close() })
	conn, p, err := s.exchange(setup, raw, path, key, rangeValue)
	if err != nil {
		stop()
		raw.Close()
		return nil, originFailure(setup, ctx, err.(*Error))
	}
	if !stop() { // the deadline or the caller fired while the head was arriving
		raw.Close()
		return nil, originFailure(setup, ctx, ErrTimeout)
	}
	return newResponse(ctx, conn, p, 0), nil
}

// originFailure is failure, except that a caller deadline that has passed is the caller's end
// even if the socket deadline (the same instant) fired before the caller's context timer did.
func originFailure(setup, parent context.Context, reason *Error) error {
	if dl, ok := parent.Deadline(); ok && parent.Err() == nil && !time.Now().Before(dl) {
		return &Error{reason: ErrCanceled.reason, cause: context.DeadlineExceeded}
	}
	return failure(setup, parent, reason)
}

// exchange runs TLS (for https), writes the request and reads the head, all under the setup
// deadline. The caller owns closing raw on error.
func (s *originState) exchange(ctx context.Context, raw net.Conn, path, key, rng string) (net.Conn, *parsed, error) {
	if dl, ok := ctx.Deadline(); ok {
		raw.SetDeadline(dl)
	}
	conn := raw
	if s.secure {
		// The same trust overrides as Client: ServerName is the configured host, http/1.1 only,
		// TLS 1.2 at least, verification always on.
		tc := tls.Client(raw, (&Client{tls: s.tls}).tlsConfig(s.host))
		if err := tc.HandshakeContext(ctx); err != nil {
			return nil, nil, ErrTLS
		}
		conn = tc
	}
	if _, err := conn.Write(s.request(path, key, rng)); err != nil {
		return nil, nil, ErrRequest
	}
	br := bufio.NewReaderSize(conn, maxHead) // a line may be as long as the whole block
	head, err := readHead(br)
	if err != nil {
		return nil, nil, err
	}
	if !strings.HasPrefix(string(head), "HTTP/1.") {
		return nil, nil, ErrResponse // Python's http.client refuses any other version; net/http would not
	}
	p, err := parseHead(head, br)
	if err != nil {
		return nil, nil, err
	}
	raw.SetDeadline(time.Time{})
	return conn, p, nil
}
