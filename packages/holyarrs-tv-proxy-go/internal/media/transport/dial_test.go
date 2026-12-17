package transport

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestTheDialerSeesOnlyTheValidatedIPLiteralOnPort443(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("https_proxy", "http://127.0.0.1:1")
	t.Setenv("ALL_PROXY", "http://127.0.0.1:1")
	w := plain(t)
	resp, err := open(t, w, "https://"+hostA+":443/videoplayback?x=1")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if len(w.Dialed) != 1 || w.Dialed[0] != "tcp "+okayIP+":443" {
		t.Fatalf("dialled %v", w.Dialed)
	}
	for _, d := range w.Dialed {
		if strings.Contains(d, "googlevideo") {
			t.Fatalf("the dialer saw a name: %s", d)
		}
	}
}

func TestTLSIsVerifiedAgainstTheOriginalHostNotTheAddress(t *testing.T) {
	w := plain(t)
	resp, err := open(t, w, "https://"+strings.ToUpper(hostA)+"/v")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	ss := w.sessions()
	if len(ss) != 1 || ss[0].SNI != hostA {
		t.Fatalf("SNI = %+v, want %s", ss, hostA)
	}
}

func TestACertificateForAnotherNameIsRefused(t *testing.T) {
	w := plain(t)
	w.certFor[ip(okayIP)] = "evil.example"
	resp, err := open(t, w, "https://"+hostA+"/v")
	if resp != nil || !errors.Is(err, ErrTLS) {
		t.Fatalf("resp=%v err=%v, want tls refusal", resp, err)
	}
	// the certificate is valid for the IP literal's text too: still not accepted
	w.certFor[ip(okayIP)] = okayIP
	if resp, err := open(t, w, "https://"+hostA+"/v"); resp != nil || !errors.Is(err, ErrTLS) {
		t.Fatalf("ip-name cert: resp=%v err=%v", resp, err)
	}
}

func TestAnUntrustedCertificateIsRefusedEvenIfTheBaseConfigAsksToSkipVerification(t *testing.T) {
	w := plain(t)
	cfg := w.cfg()
	cfg.TLS = &tls.Config{InsecureSkipVerify: true, RootCAs: newPKI(t).pool, ServerName: "evil.example"}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := c.Open(context.Background(), Request{URL: "https://" + hostA + "/v"}); resp != nil || !errors.Is(err, ErrTLS) {
		t.Fatalf("resp=%v err=%v, want tls refusal", resp, err)
	}
	// and the caller's config is not modified
	if !cfg.TLS.InsecureSkipVerify || cfg.TLS.ServerName != "evil.example" {
		t.Fatal("the caller's tls.Config was changed")
	}
}

func TestOnlyHTTP11IsOfferedAndTLS12IsTheFloor(t *testing.T) {
	w := plain(t)
	var seen []string
	cfg := w.cfg()
	cfg.TLS = &tls.Config{RootCAs: w.pki.pool, MinVersion: tls.VersionTLS10, NextProtos: []string{"h2"},
		VerifyConnection: func(cs tls.ConnectionState) error {
			seen = append(seen, cs.NegotiatedProtocol)
			return nil
		}}
	c, _ := New(cfg)
	resp, err := c.Open(context.Background(), Request{URL: "https://" + hostA + "/v"})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(seen) != 1 || seen[0] != "http/1.1" {
		t.Fatalf("negotiated %v, want http/1.1", seen)
	}
	// a server that speaks nothing newer than TLS 1.1 is refused even though the base config allows it
	w.maxTLS = tls.VersionTLS11
	if resp, err := c.Open(context.Background(), Request{URL: "https://" + hostA + "/v"}); resp != nil || !errors.Is(err, ErrTLS) {
		t.Fatalf("TLS 1.1 accepted: resp=%v err=%v", resp, err)
	}
	// TLS 1.3 stays allowed
	w.maxTLS = 0
	if resp, err := c.Open(context.Background(), Request{URL: "https://" + hostA + "/v"}); err != nil {
		t.Fatalf("TLS 1.3 refused: %v", err)
	} else {
		resp.Body.Close()
	}
}

func TestTheRequestIsExactlyTheFourHeadersPythonSends(t *testing.T) {
	w := plain(t)
	c := w.client(t)
	resp, err := c.Open(context.Background(), Request{URL: "https://" + hostA + ":443/videoplayback?id=1&ip=1.2.3.4", Range: "bytes=10-"})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	want := "GET /videoplayback?id=1&ip=1.2.3.4 HTTP/1.1\r\nHost: " + hostA + "\r\nRange: bytes=10-\r\n" +
		"Accept-Encoding: identity\r\nUser-Agent: holyarrs-tv-proxy/1\r\n\r\n"
	if got := w.sessions()[0].Request; got != want {
		t.Fatalf("request:\n%q\nwant:\n%q", got, want)
	}
	// no range, no path: the target is "/"
	w2 := plain(t)
	resp, err = w2.client(t).Open(context.Background(), Request{URL: "https://" + hostA})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	want = "GET / HTTP/1.1\r\nHost: " + hostA + "\r\nAccept-Encoding: identity\r\nUser-Agent: holyarrs-tv-proxy/1\r\n\r\n"
	if got := w2.sessions()[0].Request; got != want {
		t.Fatalf("request:\n%q\nwant:\n%q", got, want)
	}
}

func TestFramingIsObservableAndTheBodyStreams(t *testing.T) {
	type frame struct {
		raw     string
		status  int
		length  int64
		chunked bool
	}
	for name, f := range map[string]frame{
		"length":  {head(200, "Content-Type: video/mp4", "Content-Length: 5") + "hello", 200, 5, false},
		"chunked": {head(206, "Transfer-Encoding: chunked", "Content-Range: bytes 0-4/9") + "5\r\nhello\r\n0\r\n\r\n", 206, -1, true},
		"close":   {"HTTP/1.0 200 OK\r\nContent-Type: video/mp4\r\n\r\nhello", 200, -1, false},
		"http1.0": {"HTTP/1.0 200 OK\r\nContent-Length: 5\r\n\r\nhello", 200, 5, false},
	} {
		w := plain(t)
		w.serve(okayIP, Reply(f.raw))
		resp, err := open(t, w, "https://"+hostA+"/v")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if resp.Status != f.status || resp.ContentLength != f.length || resp.Chunked != f.chunked {
			t.Errorf("%s: %d %d %v", name, resp.Status, resp.ContentLength, resp.Chunked)
		}
		got, err := io.ReadAll(resp.Body)
		if err != nil || string(got) != "hello" {
			t.Errorf("%s: body %q %v", name, got, err)
		}
		resp.Body.Close()
	}
}

func TestEveryReceivedHeaderIsKeptWithDuplicates(t *testing.T) {
	w := plain(t)
	w.serve(okayIP, Reply(head(200, "Content-Type: video/mp4", "Content-Type: text/html", "Content-Length: 5",
		"Content-Length: 5", "Content-Encoding: gzip", "Content-Encoding: identity", "Accept-Ranges: bytes",
		"content-range: bytes 0-4/5")+"hello"))
	resp, err := open(t, w, "https://"+hostA+"/v")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	for name, want := range map[string]int{"Content-Type": 2, "Content-Length": 2, "Content-Encoding": 2, "Accept-Ranges": 1, "Content-Range": 1} {
		if got := len(resp.Header[name]); got != want {
			t.Errorf("%s: %d values, want %d (%v)", name, got, want, resp.Header)
		}
	}
}

func TestLengthPlusChunkedStaysObservableAsBoth(t *testing.T) {
	w := plain(t)
	w.serve(okayIP, Reply(head(200, "Content-Length: 5", "Transfer-Encoding: chunked")+"5\r\nhello\r\n0\r\n\r\n"))
	resp, err := open(t, w, "https://"+hostA+"/v")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if len(resp.Header["Content-Length"]) != 1 || len(resp.Header["Transfer-Encoding"]) != 1 {
		t.Fatalf("framing headers lost: %v", resp.Header)
	}
}

func TestMalformedAnswersAreRefusedWithoutDetail(t *testing.T) {
	long := "X: " + strings.Repeat("a", 70<<10) + "\r\n"
	for name, raw := range map[string]string{
		"garbage":           "SENTINEL not http\r\n\r\n",
		"no status":         "\r\n\r\n",
		"short":             "HTTP/1.1 200",
		"informational":     head(100) + head(200, "Content-Length: 0"),
		"switching":         head(101, "Upgrade: websocket"),
		"bad length":        head(200, "Content-Length: abc"),
		"conflict":          head(200, "Content-Length: 5", "Content-Length: 6") + "hello",
		"unknown coding":    head(200, "Transfer-Encoding: gzip, chunked") + "0\r\n\r\n",
		"huge head":         "HTTP/1.1 200 OK\r\n" + long + "\r\n",
		"too many lines":    "HTTP/1.1 200 OK\r\n" + strings.Repeat("X: y\r\n", 5000) + "\r\n",
		"nul in header":     "HTTP/1.1 200 OK\r\nX: y\x00z\r\nContent-Length: 0\r\n\r\n",
		"bad header name":   "HTTP/1.1 200 OK\r\nX Y: z\r\nContent-Length: 0\r\n\r\n",
		"closed before":     "",
		"truncated headers": "HTTP/1.1 200 OK\r\nContent-Length: 5\r\n",
	} {
		w := plain(t)
		w.serve(okayIP, Reply(raw))
		resp, err := open(t, w, "https://"+hostA+"/v")
		if resp != nil {
			resp.Body.Close()
			t.Errorf("%s accepted", name)
			continue
		}
		if !errors.Is(err, ErrResponse) {
			t.Errorf("%s: %v", name, err)
		}
		if strings.Contains(err.Error(), "SENTINEL") {
			t.Errorf("%s leaked: %v", name, err)
		}
	}
}

func TestNonRedirectStatusesAreReturnedForTheCallerToJudge(t *testing.T) {
	for _, st := range []int{200, 206, 204, 300, 304, 305, 306, 400, 403, 404, 416, 500, 503} {
		w := plain(t)
		w.serve(okayIP, Reply(head(st, "Content-Length: 0", "Location: https://evil.test/")))
		resp, err := open(t, w, "https://"+hostA+"/v")
		if err != nil {
			t.Errorf("%d: %v", st, err)
			continue
		}
		if resp.Status != st || resp.Redirects != 0 {
			t.Errorf("%d: got %d after %d redirects", st, resp.Status, resp.Redirects)
		}
		resp.Body.Close()
		if n := len(w.sessions()); n != 1 {
			t.Errorf("%d: %d connections", st, n)
		}
	}
}

func TestDialFailureAndHangupBeforeTLSAreFixedReasons(t *testing.T) {
	w := plain(t)
	w.dialErr = errors.New("SENTINELDIAL connect 142.250.1.1:443")
	resp, err := open(t, w, "https://"+hostA+"/v")
	if resp != nil || !errors.Is(err, ErrDial) || strings.Contains(err.Error(), "SENTINEL") {
		t.Fatalf("resp=%v err=%v", resp, err)
	}
	w.dialErr = nil
	delete(w.origins, ip(okayIP)) // the fake refuses the connection itself
	if resp, err := open(t, w, "https://"+hostA+"/v"); resp != nil || !errors.Is(err, ErrDial) {
		t.Fatalf("resp=%v err=%v", resp, err)
	}
	w.serve(okayIP, func(s *Session) {}) // answers nothing and hangs up
	if resp, err := open(t, w, "https://"+hostA+"/v"); resp != nil || !errors.Is(err, ErrResponse) {
		t.Fatalf("resp=%v err=%v", resp, err)
	}
}

var _ = http.StatusOK
var _ = time.Second

func TestTheIPParameterPicksTheFamilyAndTheFirstMatchingAnswerIsUsed(t *testing.T) {
	both := []string{okayIP, "2607:f8b0::1", "142.250.1.2", "2607:f8b0::2"}
	for _, c := range []struct{ query, want string }{
		{"ip=2600%3A1700%3A%3A9&x=1", "[2607:f8b0::1]:443"}, {"x=1&ip=203.0.113.9", okayIP + ":443"},
		{"x=1", okayIP + ":443"}, {"ip=junk", okayIP + ":443"}, {"ip=", okayIP + ":443"},
		{"ip=2600::9&ip=1.2.3.4", "[2607:f8b0::1]:443"}, {"ip=1.2.3.4&ip=2600::9", okayIP + ":443"},
	} {
		w := newWorld(t)
		w.resolve(hostA, both...)
		w.serve("2607:f8b0::1", Reply(head(200, "Content-Length: 0"))).serve(okayIP, Reply(head(200, "Content-Length: 0")))
		resp, err := open(t, w, "https://"+hostA+"/v?"+c.query)
		if err != nil {
			t.Errorf("%s: %v", c.query, err)
			continue
		}
		resp.Body.Close()
		if len(w.Dialed) != 1 || w.Dialed[0] != "tcp "+c.want {
			t.Errorf("%s: dialled %v, want %s", c.query, w.Dialed, c.want)
		}
	}
	// the wanted family is absent from an otherwise safe answer
	w := plain(t)
	if _, err := open(t, w, "https://"+hostA+"/v?ip=2600::9"); !errors.Is(err, ErrNoAddress) {
		t.Errorf("v6 wanted, only v4: %v", err)
	}
	w.resolve(hostA, "2607:f8b0::1")
	if _, err := open(t, w, "https://"+hostA+"/v?ip=1.2.3.4"); !errors.Is(err, ErrNoAddress) {
		t.Errorf("v4 wanted, only v6: %v", err)
	}
	if len(w.Dialed) != 0 {
		t.Errorf("dialled %v", w.Dialed)
	}
}
