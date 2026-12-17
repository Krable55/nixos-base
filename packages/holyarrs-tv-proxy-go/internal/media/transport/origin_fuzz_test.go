package transport

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// memOrigin answers every dial over an in-memory pipe: it records the request head, then writes
// answer and hangs up.
type memOrigin struct {
	answer string
	dials  atomic.Int32
	mu     sync.Mutex
	reqs   []string
	wg     sync.WaitGroup
}

func (m *memOrigin) dial(ctx context.Context, network, hostport string) (net.Conn, error) {
	m.dials.Add(1)
	client, server := memPipe()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer server.Close()
		br := bufio.NewReader(server)
		var head strings.Builder
		for {
			line, err := br.ReadString('\n')
			head.WriteString(line)
			if err != nil {
				return
			}
			if line == "\r\n" {
				break
			}
		}
		m.mu.Lock()
		m.reqs = append(m.reqs, head.String())
		m.mu.Unlock()
		io.WriteString(server, m.answer)
	}()
	return client, nil
}

var (
	pathOracle = regexp.MustCompile(`\A(?:/[A-Za-z0-9._~-]+)+\z`)
	keyOracle  = regexp.MustCompile(`\A[!-~]{1,256}\z`)
	rangeOracl = regexp.MustCompile(`\A[ -~]{0,100}\z`)
)

func pathAllowed(p string) bool {
	if len(p) > maxOriginPath || !pathOracle.MatchString(p) {
		return false
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

var originReasons = map[string]bool{"no key": true, "request": true, "dial": true, "tls": true, "response": true,
	"read": true, "timeout": true, "canceled": true}

func FuzzHLSOriginOpen(f *testing.F) {
	f.Add(oPath, "bytes=0-", oKey)
	f.Add("/x", "", "k")
	f.Add("/a/../b", "", oKey)
	f.Add("/a%2e", "", oKey)
	f.Add("/a\r\nX-Evil: 1", "", oKey)
	f.Add("/x", "bytes=0-\r\nX-Evil: 1", oKey)
	f.Add("/x", "", oKey+"\r\nX-Evil: 1")
	f.Add("/x", "", "")
	f.Add("//x", " ", "a b")
	f.Add("/./.../..../a~b-c_d.e", strings.Repeat("r", 100), strings.Repeat("k", 256))
	f.Fuzz(func(t *testing.T, path, rng, key string) {
		m := &memOrigin{answer: "HTTP/1.1 204 No Content\r\n\r\n"}
		o, err := NewHLSOrigin(HLSOriginConfig{BaseURL: "http://fuzz.test:8096/base/", Key: fixedKey(key), Dial: m.dial,
			Setup: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := o.Open(context.Background(), path, rng)
		m.wg.Wait()
		ok := pathAllowed(path) && rangeOracl.MatchString(rng) && keyOracle.MatchString(key)
		if !ok {
			if resp != nil || m.dials.Load() != 0 {
				t.Fatalf("refusable input dialled (%d) path=%q range=%q key=%q", m.dials.Load(), path, rng, key)
			}
			want := "request"
			if key == "" && pathAllowed(path) && rangeOracl.MatchString(rng) {
				want = "no key"
			}
			if err == nil || err.Error() != want {
				t.Fatalf("err %v, want %s", err, want)
			}
			return
		}
		if err != nil {
			t.Fatalf("allowed input refused: %v (path=%q range=%q key=%q)", err, path, rng, key)
		}
		resp.Body.Close()
		want := "GET /base" + path + " HTTP/1.1\r\nHost: fuzz.test:8096\r\nX-Api-Key: " + key + "\r\n"
		if rng != "" {
			want += "Range: " + rng + "\r\n"
		}
		want += "Accept-Encoding: identity\r\nUser-Agent: holyarrs-tv-proxy/1\r\n\r\n"
		if len(m.reqs) != 1 || m.reqs[0] != want {
			t.Fatalf("request %q want %q", m.reqs, want)
		}
		if strings.Count(m.reqs[0], "\r\n") != strings.Count(want, "\r\n") || strings.Count(m.reqs[0], "\n") != strings.Count(m.reqs[0], "\r\n") {
			t.Fatalf("line structure changed: %q", m.reqs[0])
		}
	})
}

func FuzzHLSOriginBaseURL(f *testing.F) {
	for _, s := range []string{"http://origin.test", "HTTPS://Origin.Test:8443/a/b/", "http://[::1]:80/x", "http://1.2.3.4:00080",
		"http://u@h/", "http://h/a/../b", "http://h:0", "http://h/?", "http://[fe80::1%25x]/", "http://h_/x~y", "http://h///"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, base string) {
		m := &memOrigin{answer: "HTTP/1.1 204 No Content\r\n\r\n"}
		o, err := NewHLSOrigin(HLSOriginConfig{BaseURL: base, Key: fixedKey("k"), Dial: m.dial, Setup: time.Second})
		if err != nil {
			if o != nil || err.Error() != "destination" {
				t.Fatalf("%q: %v %v", base, o, err)
			}
			return
		}
		// Differential: whatever is accepted must parse the same way under net/url.
		u, perr := url.Parse(base)
		if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
			u.Opaque != "" || u.Host == "" {
			t.Fatalf("accepted %q but net/url says %v %+v", base, perr, u)
		}
		s := o.state()
		if s.host != strings.ToLower(u.Hostname()) && !strings.Contains(s.host, ":") {
			t.Fatalf("host %q vs net/url %q", s.host, u.Hostname())
		}
		h, p, err := net.SplitHostPort(s.hostport)
		if err != nil || h != s.host || p == "" || p[0] == '0' {
			t.Fatalf("hostport %q", s.hostport)
		}
		if s.secure != (u.Scheme == "https") {
			t.Fatalf("%q: secure %v", base, s.secure)
		}
		if s.secure {
			return // the in-memory origin speaks no TLS; the TLS path has its own loopback tests
		}
		resp, err := o.Open(context.Background(), "/x", "")
		m.wg.Wait()
		if err != nil {
			t.Fatalf("%q: open %v", base, err)
		}
		resp.Body.Close()
		req := m.reqs[0]
		line := req[:strings.Index(req, "\r\n")]
		if !strings.HasPrefix(line, "GET "+strings.TrimRight(u.EscapedPath(), "/")+"/x HTTP/1.1") && !strings.HasPrefix(line, "GET "+strings.TrimRight(u.Path, "/")+"/x HTTP/1.1") {
			t.Fatalf("%q: request line %q", base, line)
		}
		if strings.Count(line, " ") != 2 || strings.Count(req, "\r\n") != 6 {
			t.Fatalf("%q: request %q", base, req)
		}
	})
}

func FuzzHLSOriginAnswer(f *testing.F) {
	for _, s := range []string{
		"HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok",
		"HTTP/1.1 206 X\r\nContent-Length: 2\r\nContent-Length: 2\r\n\r\nok",
		"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n2\r\nok\r\n0\r\n\r\n",
		"HTTP/1.1 200 OK\r\nContent-Length: 2\r\nTransfer-Encoding: chunked\r\n\r\n2\r\nok\r\n0\r\n\r\n",
		"HTTP/1.1 302 Found\r\nLocation: http://evil.test/\r\n\r\n",
		"HTTP/1.0 200 OK\r\n\r\nuntil eof",
		"HTTP/2.0 200 OK\r\n\r\n",
		"HTTP/1.1 100 Continue\r\n\r\n",
		"HTTP/1.1 200 OK\r\nX: a\r\n b\r\n\r\n",
		"garbage",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, answer string) {
		m := &memOrigin{answer: answer}
		o, err := NewHLSOrigin(HLSOriginConfig{BaseURL: "http://fuzz.test", Key: fixedKey(oKey), Dial: m.dial, Setup: 200 * time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := o.Open(context.Background(), oPath, "")
		if err != nil {
			m.wg.Wait()
			if resp != nil || !originReasons[err.Error()] || strings.Contains(err.Error(), oKey) {
				t.Fatalf("err %T %q", err, err)
			}
			return
		}
		defer resp.Body.Close()
		if !strings.HasPrefix(answer, "HTTP/1.") || resp.Status < 200 || resp.Status > 999 || resp.Redirects != 0 {
			t.Fatalf("accepted %q as %+v", answer, resp)
		}
		if resp.Chunked && resp.ContentLength != -1 {
			t.Fatalf("chunked with length %d", resp.ContentLength)
		}
		n, rerr := io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		if resp.ContentLength >= 0 && !resp.Chunked && n > resp.ContentLength {
			t.Fatalf("read %d past Content-Length %d", n, resp.ContentLength)
		}
		var e *Error
		if rerr != nil && rerr != io.ErrUnexpectedEOF && (!errors.As(rerr, &e) || !originReasons[e.Error()]) {
			t.Fatalf("body error %T %v", rerr, rerr)
		}
		m.wg.Wait()
	})
}
