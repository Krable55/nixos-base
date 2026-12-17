package transport

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	hostA  = "rr3---sn-ab5l6n7s.googlevideo.com"
	hostB  = "b.googlevideo.com"
	hostC  = "c.googlevideo.com"
	okayIP = "142.250.1.1"
)

func ip(s string) netip.Addr { return netip.MustParseAddr(s) }

// pki is a throwaway CA that mints a leaf for whatever name a client asks for.
type pki struct {
	ca    *x509.Certificate
	key   *ecdsa.PrivateKey
	pool  *x509.CertPool
	mu    sync.Mutex
	n     int64
	cache map[string]tls.Certificate
}

func newPKI(t testing.TB) *pki {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test ca"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true,
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	return &pki{ca: ca, key: key, pool: pool, n: 1, cache: map[string]tls.Certificate{}}
}

func (p *pki) leaf(t testing.TB, names ...string) tls.Certificate {
	t.Helper()
	cacheKey := strings.Join(names, ",")
	p.mu.Lock()
	if c, ok := p.cache[cacheKey]; ok {
		p.mu.Unlock()
		return c
	}
	p.mu.Unlock()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	p.n++
	serial := p.n
	p.mu.Unlock()
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "leaf"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), DNSNames: names,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.ca, &key.PublicKey, p.key)
	if err != nil {
		t.Fatal(err)
	}
	c := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	p.mu.Lock()
	p.cache[cacheKey] = c
	p.mu.Unlock()
	return c
}

// Session is what a fake origin sees and may answer.
type Session struct {
	IP      netip.Addr
	SNI     string
	Request string // raw request head as received
	W       io.ReadWriter
	Raw     net.Conn
	Done    chan struct{} // closed by Hold once the client has hung up
}

// Origin answers one session. Returning closes the connection.
type Origin func(s *Session)

// Reply writes raw and returns.
func Reply(raw string) Origin {
	return func(s *Session) { io.WriteString(s.W, raw) }
}

// Hold writes raw, then waits for the client to hang up.
func Hold(raw string) Origin {
	return func(s *Session) {
		io.WriteString(s.W, raw)
		io.Copy(io.Discard, s.W)
		close(s.Done)
	}
}

// head builds a response head.
func head(status int, headers ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "HTTP/1.1 %d X\r\n", status)
	for _, h := range headers {
		b.WriteString(h + "\r\n")
	}
	return b.String() + "\r\n"
}

func redirectTo(location string, status ...int) string {
	code := 302
	if len(status) > 0 {
		code = status[0]
	}
	if location == "\x00" {
		return head(code, "Content-Length: 0")
	}
	return head(code, "Location: "+location, "Content-Length: 0")
}

// world is the fake network: resolver, dialer, and one TLS origin per IP.
type world struct {
	t                    testing.TB
	pki                  *pki
	mu                   sync.Mutex
	dns                  map[string][]netip.Addr
	dnsFunc              func(ctx context.Context, host string) ([]netip.Addr, error)
	origins              map[netip.Addr]Origin
	certFor              map[netip.Addr]string // serve a certificate for this name regardless of SNI
	dialErr              error
	hangupAfterHandshake bool
	silent               bool   // origins accept the connection but never speak TLS
	maxTLS               uint16 // when set, the origins speak no newer protocol
	// recorded
	Resolved []string
	Dialed   []string
	Network  []string
	Sessions []*Session
	wg       sync.WaitGroup
	conns    []net.Conn
}

func newWorld(t testing.TB) *world {
	w := &world{t: t, pki: newPKI(t), dns: map[string][]netip.Addr{}, origins: map[netip.Addr]Origin{},
		certFor: map[netip.Addr]string{}}
	t.Cleanup(w.shutdown)
	return w
}

func (w *world) shutdown() {
	w.mu.Lock()
	conns := append([]net.Conn(nil), w.conns...)
	w.mu.Unlock()
	for _, c := range conns {
		c.Close()
	}
	done := make(chan struct{})
	go func() { w.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		w.t.Error("fake origin goroutines did not finish")
	}
}

func (w *world) resolve(host string, answers ...string) *world {
	var addrs []netip.Addr
	for _, a := range answers {
		addrs = append(addrs, ip(a))
	}
	w.dns[host] = addrs
	return w
}

func (w *world) serve(a string, o Origin) *world { w.origins[ip(a)] = o; return w }

func (w *world) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	w.mu.Lock()
	w.Resolved = append(w.Resolved, host)
	w.Network = append(w.Network, network)
	f := w.dnsFunc
	answers, ok := w.dns[host]
	w.mu.Unlock()
	if f != nil {
		return f(ctx, host)
	}
	if !ok {
		return nil, errors.New("SENTINELDNS lookup " + host + ": no such host")
	}
	return append([]netip.Addr(nil), answers...), nil
}

func (w *world) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	w.mu.Lock()
	w.Dialed = append(w.Dialed, network+" "+address)
	err := w.dialErr
	w.mu.Unlock()
	if err != nil {
		return nil, err
	}
	ap, perr := netip.ParseAddrPort(address)
	if perr != nil {
		return nil, fmt.Errorf("not an address literal: %w", perr)
	}
	origin := w.origins[ap.Addr()]
	if origin == nil {
		return nil, errors.New("SENTINELDIAL connect " + address + ": refused")
	}
	client, server := memPipe()
	w.mu.Lock()
	w.conns = append(w.conns, client, server)
	w.mu.Unlock()
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		w.run(ap.Addr(), origin, server)
	}()
	return client, nil
}

func (w *world) run(addr netip.Addr, origin Origin, raw net.Conn) {
	defer raw.Close()
	s := &Session{IP: addr, Raw: raw, Done: make(chan struct{})}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1"},
		GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
			s.SNI = h.ServerName
			name := h.ServerName
			w.mu.Lock()
			if o, ok := w.certFor[addr]; ok {
				name = o
			}
			w.mu.Unlock()
			c := w.pki.leaf(w.t, name)
			return &c, nil
		}}
	if w.maxTLS != 0 {
		cfg.MinVersion, cfg.MaxVersion = tls.VersionTLS10, w.maxTLS
	}
	if w.silent {
		io.Copy(io.Discard, raw)
		return
	}
	srv := tls.Server(raw, cfg)
	if err := srv.Handshake(); err != nil {
		w.mu.Lock()
		w.Sessions = append(w.Sessions, s)
		w.mu.Unlock()
		return
	}
	if w.hangupAfterHandshake {
		srv.Close()
		return
	}
	s.W = srv
	br := bufio.NewReader(srv)
	var buf bytes.Buffer
	for {
		line, err := br.ReadString('\n')
		buf.WriteString(line)
		if err != nil || line == "\r\n" {
			break
		}
	}
	s.Request = buf.String()
	w.mu.Lock()
	w.Sessions = append(w.Sessions, s)
	w.mu.Unlock()
	origin(s)
}

func (w *world) sessions() []*Session {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]*Session(nil), w.Sessions...)
}

func (w *world) cfg() Config {
	return Config{Resolver: w, Dialer: w, TLS: &tls.Config{RootCAs: w.pki.pool}}
}

func (w *world) client(t testing.TB) *Client {
	t.Helper()
	c, err := New(w.cfg())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// plain serves the usual video answer for hostA at okayIP.
func plain(t testing.TB) *world {
	w := newWorld(t)
	w.resolve(hostA, okayIP).serve(okayIP, Reply(head(200, "Content-Type: video/mp4", "Content-Length: 5")+"hello"))
	return w
}

func video(host string) string { return "https://" + host + "/videoplayback?id=1&ip=" + "1.2.3.4" }

func (w *world) dialedList() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.Dialed...)
}

func (w *world) resolvedList() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.Resolved...)
}
