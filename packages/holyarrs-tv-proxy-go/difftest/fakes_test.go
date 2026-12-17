package difftest

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const testKey = "hak_DIFFTESTDIFFTESTDIFFTESTDIFFTESTDIFFTESTabc" // hak_ + 43

// scripts holds every scenario's upstream answers: shared by both sides, set by "up"/"gv" steps.
type scripts struct {
	mu     sync.Mutex
	up     map[string]map[string]*Answer // scenario -> path -> answer
	gv     map[string]map[string]*Answer // scenario -> variant -> answer
	calls  map[string][]string           // scenario/side -> calls
	flying map[string]int                // scenario/side -> calls in progress
}

func newScripts() *scripts {
	return &scripts{up: map[string]map[string]*Answer{}, gv: map[string]map[string]*Answer{},
		calls: map[string][]string{}, flying: map[string]int{}}
}

func (s *scripts) set(kind, scen, path string, a *Answer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.up
	if kind == "gv" {
		m = s.gv
	}
	if m[scen] == nil {
		m[scen] = map[string]*Answer{}
	}
	m[scen][path] = a
}

func (s *scripts) begin(key, call string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls[key] = append(s.calls[key], call)
	s.flying[key]++
}

func (s *scripts) end(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flying[key]--
}

func (s *scripts) mark(key string) int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.calls[key]) }

func (s *scripts) since(key string, n int) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.calls[key][n:]...)
}

func (s *scripts) inflight(key string) int { s.mu.Lock(); defer s.mu.Unlock(); return s.flying[key] }

// describe is the side-neutral form of one upstream request.
func describe(prefix string, r *http.Request, path string) string {
	var names []string
	for n := range r.Header {
		if n != "Connection" {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	key := "none"
	if v := r.Header.Values("X-Api-Key"); len(v) == 1 && v[0] == testKey {
		key = "ok"
	} else if len(v) > 0 {
		key = "bad"
	}
	return fmt.Sprintf("%s %s %s [%s] key=%s accept=%q range=%q ae=%q ua=%q", prefix, r.Method, path,
		strings.Join(names, ","), key, r.Header.Get("Accept"), strings.Join(r.Header.Values("Range"), ";"),
		r.Header.Get("Accept-Encoding"), r.Header.Get("User-Agent"))
}

// write sends one scripted answer (Range, chunked and cut framings included).
func write(w http.ResponseWriter, r *http.Request, a *Answer, body []byte) {
	if a.DelayMS > 0 {
		select {
		case <-time.After(time.Duration(a.DelayMS) * time.Millisecond):
		case <-r.Context().Done():
			return
		}
	}
	h := w.Header()
	switch {
	case len(a.Types) > 0:
		h["Content-Type"] = append([]string{}, a.Types...)
	case a.Type == "-":
	case a.Type == "":
		h.Set("Content-Type", "application/json")
	default:
		h.Set("Content-Type", a.Type)
	}
	for _, kv := range a.Header {
		h.Add(kv[0], kv[1])
	}
	status := a.Status
	if a.Ranges && status == 200 {
		if rg := r.Header.Get("Range"); strings.HasPrefix(rg, "bytes=") {
			lo, hi, ok := parseRange(rg[6:], len(body))
			if ok {
				h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", lo, hi, len(body)))
				body, status = body[lo:hi+1], 206
			}
		}
	}
	if a.Location != "" {
		h.Set("Location", a.Location)
	}
	h["Date"] = nil
	if a.Chunked {
		w.WriteHeader(status)
		half := len(body) / 2
		w.Write(body[:half])
		w.(http.Flusher).Flush()
		w.Write(body[half:])
		return
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	if a.CutAfter > 0 && a.CutAfter < len(body) {
		w.Write(body[:a.CutAfter])
		w.(http.Flusher).Flush()
		time.Sleep(50 * time.Millisecond)
		panic(http.ErrAbortHandler)
	}
	w.Write(body)
}

func parseRange(s string, n int) (int, int, bool) {
	a, b, ok := strings.Cut(s, "-")
	if !ok {
		return 0, 0, false
	}
	lo, err := strconv.Atoi(a)
	if err != nil || lo >= n {
		return 0, 0, false
	}
	hi := n - 1
	if b != "" {
		if hi, err = strconv.Atoi(b); err != nil {
			return 0, 0, false
		}
		if hi >= n {
			hi = n - 1
		}
	}
	return lo, hi, lo <= hi
}

// holyarrs is the scripted HolyArrs: /s/<scenario>/<side>/<path?query>.
type holyarrs struct {
	s    *scripts
	srv  *http.Server
	addr string
}

func startHolyArrs(t testing.TB, s *scripts) *holyarrs {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h := &holyarrs{s: s, addr: l.Addr().String()}
	h.srv = &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, ErrorLog: quietLog()}
	go h.srv.Serve(l)
	t.Cleanup(func() { h.srv.Close() })
	return h
}

func (h *holyarrs) base(scen, side string) string {
	return "http://" + h.addr + "/s/" + scen + "/" + side
}

func (h *holyarrs) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := strings.SplitN(strings.TrimPrefix(r.RequestURI, "/s/"), "/", 3)
	if len(parts) != 3 {
		http.Error(w, "", 400)
		return
	}
	scen, side, path := parts[0], parts[1], "/"+parts[2]
	key := scen + "/" + side
	h.s.begin(key, describe("UP", r, path))
	defer h.s.end(key)
	h.s.mu.Lock()
	a := h.s.up[scen][path]
	h.s.mu.Unlock()
	if a == nil {
		a = &Answer{Status: 404}
	}
	body := []byte(strings.ReplaceAll(string(a.Body), "{{GV}}", "c="+scen+"."+side))
	write(w, r, a, body)
}

// googlevideo is the fake media host, TLS for gvHost1/gvHost2 under a test CA.
type googlevideo struct {
	s      *scripts
	addr   string
	caFile string
	pool   *x509.CertPool
}

func startGoogleVideo(t testing.TB, s *scripts) *googlevideo {
	dir := t.TempDir()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	now := time.Now()
	caTmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "difftest CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := x509.ParseCertificate(caDER)
	leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leafTmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: gvHost1},
		DNSNames: []string{gvHost1, gvHost2}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, ca, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	g := &googlevideo{s: s, caFile: filepath.Join(dir, "ca.pem"), pool: x509.NewCertPool()}
	g.pool.AddCert(ca)
	if err := os.WriteFile(g.caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g.addr = l.Addr().String()
	srv := &http.Server{Handler: g, ReadHeaderTimeout: 10 * time.Second, ErrorLog: quietLog(),
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}},
			NextProtos: []string{"http/1.1"}}}
	go srv.ServeTLS(l, "", "")
	t.Cleanup(func() { srv.Close() })
	return g
}

func (g *googlevideo) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	scen, side, _ := strings.Cut(q.Get("c"), ".")
	v := q.Get("v")
	key := scen + "/" + side
	g.s.begin(key, describe("GV "+r.Host, r, "/videoplayback?v="+v))
	defer g.s.end(key)
	g.s.mu.Lock()
	a := g.s.gv[scen][v]
	g.s.mu.Unlock()
	if a == nil {
		a = &Answer{Status: 404, Type: "text/plain"}
	}
	b := *a
	if b.Location == "{{GV2}}" {
		b.Location = "https://" + gvHost2 + "/videoplayback?v=" + v + "r&c=" + scen + "." + side + "&ip=142.250.80.46"
	}
	write(w, r, &b, a.Body)
}

// Go side hooks into the fake googlevideo.
type gvResolver struct{}

func (gvResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	if strings.HasSuffix(host, ".googlevideo.com") {
		return []netip.Addr{netip.MustParseAddr("142.250.80.46")}, nil
	}
	return nil, &net.DNSError{Err: "no such host", IsNotFound: true}
}

type gvDialer struct{ addr string }

func (d gvDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	var nd net.Dialer
	return nd.DialContext(ctx, "tcp4", d.addr)
}
