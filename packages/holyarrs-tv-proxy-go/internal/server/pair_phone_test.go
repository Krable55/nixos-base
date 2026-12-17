package server

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

var nonceRe = regexp.MustCompile(`name="nonce" value="([A-Za-z0-9_-]{43})"`)

// wantPhone checks a phone answer: status, fixed HTML text and the phone security headers.
func wantPhone(t *testing.T, name string, got *resp, status int, text string) {
	t.Helper()
	if got.status != status {
		t.Errorf("%s: status %d, want %d (%q)", name, got.status, status, got.body)
		return
	}
	h := got.header
	if h.Get("Content-Type") != htmlType || h.Get("Cache-Control") != "no-store" ||
		h.Get("X-Content-Type-Options") != "nosniff" || h.Get("X-Frame-Options") != "DENY" ||
		h.Get("Referrer-Policy") != "no-referrer" ||
		!strings.Contains(h.Get("Content-Security-Policy"), "frame-ancestors 'none'") ||
		!strings.Contains(h.Get("Content-Security-Policy"), "default-src 'none'") ||
		h.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("%s: headers %q", name, got.head)
	}
	if text != "" && !strings.Contains(string(got.body), text) {
		t.Errorf("%s: body %q lacks %q", name, got.body, text)
	}
}

// pairing.v2 slice: GET /pair?code= shows the code and one form with a single-use nonce.
func TestPairPage(t *testing.T) {
	r := newRig(t)
	s := r.start()
	got := r.get("/pair?code=" + s.UserCode)
	wantPhone(t, "page", got, 200, s.UserCode)
	body := string(got.body)
	for _, want := range []string{`<form method="post" action="/pair/approve">`, `name="code" value="` + s.UserCode + `"`,
		`name="decision" value="approve"`, `name="decision" value="deny"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q:\n%s", want, body)
		}
	}
	m := nonceRe.FindStringSubmatch(body)
	if m == nil || strings.Count(body, "<form") != 1 {
		t.Fatalf("page has no single form with a nonce:\n%s", body)
	}
	if strings.Contains(body, s.DeviceCode) {
		t.Fatal("page holds the device code")
	}
	if err := r.srv.pairs.Decide(s.UserCode, m[1], true); err != nil {
		t.Fatalf("page nonce is not live: %v", err)
	}
	checkLogs(t, r.log.all(), s.UserCode, s.DeviceCode, m[1])
}

func TestPairPageRefusals(t *testing.T) {
	r := newRigOn(t, spreadSources(t))
	s := r.start()
	h := "Host: " + r.host
	ok := "/pair?code=" + s.UserCode
	rows := []struct {
		name, raw, method string
		status            int
		text, allow       string
	}{
		{"POST", "POST " + ok + " HTTP/1.1\r\n" + h + "\r\nContent-Length: 0\r\n\r\n", "POST", 405, "not allowed", "GET"},
		{"HEAD", "HEAD " + ok + " HTTP/1.1\r\n" + h + "\r\n\r\n", "HEAD", 405, "", "GET"},
		{"bad host", "GET " + ok + " HTTP/1.1\r\nHost: evil:1\r\n\r\n", "GET", 403, "not allowed", ""},
		{"other origin", "GET " + ok + " HTTP/1.1\r\n" + h + "\r\nOrigin: http://evil\r\n\r\n", "GET", 403, "not allowed", ""},
		{"null origin", "GET " + ok + " HTTP/1.1\r\n" + h + "\r\nOrigin: null\r\n\r\n", "GET", 403, "not allowed", ""},
		{"no code", "GET /pair HTTP/1.1\r\n" + h + "\r\n\r\n", "GET", 400, "not valid", ""},
		{"bad code", "GET /pair?code=bktrmwqz HTTP/1.1\r\n" + h + "\r\n\r\n", "GET", 400, "not valid", ""},
		{"extra param", "GET " + ok + "&x=1 HTTP/1.1\r\n" + h + "\r\n\r\n", "GET", 400, "not valid", ""},
		{"body", "GET " + ok + " HTTP/1.1\r\n" + h + "\r\nContent-Length: 2\r\n\r\nab", "GET", 400, "not valid", ""},
		{"unknown code", "GET /pair?code=BBBBBBBB HTTP/1.1\r\n" + h + "\r\n\r\n", "GET", 404, "Start pairing again on the TV", ""},
		{"same origin", "GET " + ok + " HTTP/1.1\r\n" + h + "\r\nOrigin: http://" + r.host + "\r\n\r\n", "GET", 200, s.UserCode, ""},
	}
	for _, x := range rows {
		got := r.send(x.raw, x.method)
		wantPhone(t, x.name, got, x.status, x.text)
		if got.header.Get("Allow") != x.allow {
			t.Errorf("%s: Allow %q", x.name, got.header.Get("Allow"))
		}
	}
}

// The phone routes answer only peers on the local network.
func TestPairPhoneLocalOnly(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:1": true, "192.168.50.20:5000": true, "10.0.0.2:1": true, "172.16.3.4:1": true,
		"[::1]:1": true, "[fd00::1]:1": true, "[fe80::1%eth0]:1": true, "[::ffff:192.168.1.2]:1": true,
		"169.254.1.1:1": true,
		"203.0.113.5:1": false, "8.8.8.8:53": false, "100.64.0.1:1": false, "[2001:db8::1]:1": false,
		"": false, "pipe": false, "192.168.1.1": false,
	} {
		if got := localPeer(addr); got != want {
			t.Errorf("localPeer(%q) = %v", addr, got)
		}
	}
	r := newRig(t)
	s := r.start()
	for _, target := range []string{"/pair?code=" + s.UserCode, "/pair/approve"} {
		method := http.MethodGet
		if target == "/pair/approve" {
			method = http.MethodPost
		}
		req := httptest.NewRequest(method, target, strings.NewReader("code=x"))
		req.RequestURI, req.Host, req.RemoteAddr = target, r.host, "203.0.113.5:4000"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		r.srv.ServeHTTP(w, req)
		if w.Code != 403 || strings.Contains(w.Body.String(), "nonce") {
			t.Errorf("%s from a public peer: %d %q", target, w.Code, w.Body.String())
		}
	}
}

// The page is held to 10 a minute across all codes.
func TestPairPageRateLimit(t *testing.T) {
	clk := &stepClock{}
	r := newRig(t, clk.edit)
	s := r.start()
	for i := 0; i < 10; i++ {
		wantPhone(t, "page", r.get("/pair?code="+s.UserCode), 200, "")
	}
	wantPhone(t, "page 11", r.get("/pair?code="+s.UserCode), 429, "Too many tries")
	wantPhone(t, "unknown 12", r.get("/pair?code=BBBBBBBB"), 429, "Too many tries")
	clk.advance(6 * time.Second)
	wantPhone(t, "page after 6 s", r.get("/pair?code="+s.UserCode), 200, "")
}
