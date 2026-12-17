package server

import (
	"bufio"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/route"
)

// Slice 3: method, Host, Origin and framing guards in Python's order over raw TCP (G1, G17),
// the early-404 invariant (plan §3.1) and the documented parser-boundary rows (P1–P7).

func healthBody(ready bool) string {
	if ready {
		return `{"ready":true,"status":"ok"}`
	}
	return `{"ready":false,"status":"ok"}`
}

// G1: each row fails if its answer differs.
func TestGuardOrder(t *testing.T) {
	// Each row dials a new connection that stays open until cleanup, so give each its own
	// source address: this test is about guards, not perSourceConns.
	r := newRigOn(t, spreadSources(t), func(c *Config) { c.AllowHosts = []string{"tv.lan:8790"} })
	port := r.host[strings.LastIndexByte(r.host, ':')+1:]
	type row struct {
		name   string
		raw    string
		method string
		status int
		table  map[int]string // nil: a health answer
	}
	h := "Host: " + r.host
	rows := []row{
		{"HEAD bad host", "HEAD /healthz HTTP/1.1\r\nHost: evil:1\r\n\r\n", "HEAD", 405, general},
		{"lowercase get", "get /healthz HTTP/1.1\r\n" + h + "\r\n\r\n", "GET", 405, general},
		{"OPTIONS star", "OPTIONS * HTTP/1.1\r\n" + h + "\r\n\r\n", "OPTIONS", 405, general},
		{"OPTIONS path", "OPTIONS /healthz HTTP/1.1\r\n" + h + "\r\n\r\n", "OPTIONS", 405, general},
		{"POST", "POST /healthz HTTP/1.1\r\n" + h + "\r\nContent-Length: 0\r\n\r\n", "POST", 405, general},
		{"bad host bare query", "GET /tv/v1/media/x? HTTP/1.1\r\nHost: evil:1\r\n\r\n", "GET", 403, general},
		{"preview query + chunked", "GET /tv/v1/preview/movie:1? HTTP/1.1\r\n" + h + "\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n", "GET", 404, previewErr},
		{"no route + chunked", "GET /nope HTTP/1.1\r\n" + h + "\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n", "GET", 400, general},
		{"new without query", "GET /tv/v2/new HTTP/1.1\r\n" + h + "\r\n\r\n", "GET", 400, general},
		{"new other path with query", "GET /tv/v2/new/x?a HTTP/1.1\r\n" + h + "\r\n\r\n", "GET", 404, general},
		{"two Origin null", "GET /healthz HTTP/1.1\r\n" + h + "\r\nOrigin: null\r\nOrigin: null\r\n\r\n", "GET", 403, general},
		{"other Origin", "GET /healthz HTTP/1.1\r\n" + h + "\r\nOrigin: https://a\r\n\r\n", "GET", 403, general},
		{"empty Origin", "GET /healthz HTTP/1.1\r\n" + h + "\r\nOrigin:\r\n\r\n", "GET", 403, general},
		{"upper-case host", "GET /healthz HTTP/1.1\r\nHost: LOCALHOST:" + port + "\r\n\r\n", "GET", 403, general},
		{"other port", "GET /healthz HTTP/1.1\r\nHost: 127.0.0.1:1\r\n\r\n", "GET", 403, general},
		{"localhost", "GET /healthz HTTP/1.1\r\nHost: localhost:" + port + "\r\n\r\n", "GET", 200, nil},
		{"allow-host", "GET /healthz HTTP/1.1\r\nHost: tv.lan:8790\r\n\r\n", "GET", 200, nil},
		{"allow-host other port", "GET /healthz HTTP/1.1\r\nHost: tv.lan:8791\r\n\r\n", "GET", 403, general},
		{"CL 0", "GET /healthz HTTP/1.1\r\n" + h + "\r\nContent-Length: 0\r\n\r\n", "GET", 200, nil},
		{"CL 5", "GET /healthz HTTP/1.1\r\n" + h + "\r\nContent-Length: 5\r\n\r\nhello", "GET", 400, general},
		{"CL 00", "GET /healthz HTTP/1.1\r\n" + h + "\r\nContent-Length: 00\r\n\r\n", "GET", 400, general},
		{"double slash", "GET //healthz HTTP/1.1\r\n" + h + "\r\n\r\n", "GET", 404, general},
		{"trailing slash", "GET /healthz/ HTTP/1.1\r\n" + h + "\r\n\r\n", "GET", 404, general},
		{"dot segment", "GET /tv/v2/title/movie:1/../x HTTP/1.1\r\n" + h + "\r\n\r\n", "GET", 404, general},
		{"query on health", "GET /healthz?x HTTP/1.1\r\n" + h + "\r\n\r\n", "GET", 400, general},
		{"bare query on health", "GET /healthz? HTTP/1.1\r\n" + h + "\r\n\r\n", "GET", 400, general},
		{"HTTP/1.0 no host", "GET /healthz HTTP/1.0\r\n\r\n", "GET", 403, general},
		{"HTTP/1.0 host", "GET /healthz HTTP/1.0\r\n" + h + "\r\n\r\n", "GET", 200, nil},
		{"absolute form", "GET http://" + r.host + "/healthz HTTP/1.1\r\n" + h + "\r\nOrigin: null\r\n\r\n", "GET", 403, general},
		{"preview bad host", "GET /tv/v2/preview/movie:1 HTTP/1.1\r\nHost: evil\r\n\r\n", "GET", 403, general},
		{"preview late 404", "GET /tv/v2/preview/movie:0 HTTP/1.1\r\n" + h + "\r\n\r\n", "GET", 404, previewErr},
		{"media late 404", "GET /tv/v1/media/short HTTP/1.1\r\n" + h + "\r\n\r\n", "GET", 404, general},
	}
	for _, x := range rows {
		got := r.send(x.raw, x.method)
		if x.table == nil {
			if got.status != 200 || got.header.Get("Location") != "" || !sameJSON(got.body, []byte(healthBody(true))) {
				t.Errorf("%s: %d %q", x.name, got.status, got.body)
			}
			continue
		}
		if got.status != x.status || got.header.Get("Location") != "" {
			t.Errorf("%s: status %d, want %d (%q)", x.name, got.status, x.status, got.body)
			continue
		}
		if x.method == "HEAD" {
			if len(got.body) != 0 || got.header.Get("Content-Length") != itoa(len(x.table[x.status])) {
				t.Errorf("%s: HEAD body %q CL %q", x.name, got.body, got.header.Get("Content-Length"))
			}
			continue
		}
		if !sameJSON(got.body, []byte(x.table[x.status])) {
			t.Errorf("%s: body %q, want %q", x.name, got.body, x.table[x.status])
		}
	}
}

func itoa(n int) string { return strings.TrimSpace(strings.Repeat(" ", 0) + intString(n)) }

func intString(n int) string {
	if n == 0 {
		return "0"
	}
	s := ""
	for n > 0 {
		s = string(rune('0'+n%10)) + s
		n /= 10
	}
	return s
}

// G2/G3 on refusals: no-store follows the path class (decided before any guard); CORS only
// for an allowed Host with Origin exactly ["null"] on a CORS path; never on 405 or 403.
func TestGuardFlags(t *testing.T) {
	r := newRig(t)
	h := "Host: " + r.host
	cases := []struct {
		name          string
		raw           string
		status        int
		noStore, cors bool
	}{
		{"405 on preview with null", "PUT /tv/v1/preview/movie:1 HTTP/1.1\r\n" + h + "\r\nOrigin: null\r\nContent-Length: 0\r\n\r\n", 405, false, false},
		{"403 on media", "GET /tv/v1/media/x HTTP/1.1\r\nHost: evil\r\nOrigin: null\r\n\r\n", 403, true, false},
		{"403 bad origin on health", "GET /healthz HTTP/1.1\r\n" + h + "\r\nOrigin: x\r\n\r\n", 403, false, false},
		{"early 404 preview with null", "GET /tv/v1/preview/movie:1? HTTP/1.1\r\n" + h + "\r\nOrigin: null\r\n\r\n", 404, true, true},
		{"early 404 preview no origin", "GET /tv/v1/preview/movie:1? HTTP/1.1\r\n" + h + "\r\n\r\n", 404, true, false},
		{"400 search with null", "GET /tv/v2/search?type=all HTTP/1.1\r\n" + h + "\r\nOrigin: null\r\n\r\n", 400, true, true},
		{"404 media with null (not a CORS path)", "GET /tv/v1/media/x HTTP/1.1\r\n" + h + "\r\nOrigin: null\r\n\r\n", 404, true, false},
		{"health with null", "GET /healthz HTTP/1.1\r\n" + h + "\r\nOrigin: null\r\n\r\n", 200, false, true},
		{"health via HTTP/1.0", "GET /healthz HTTP/1.0\r\n" + h + "\r\n\r\n", 200, false, false},
	}
	for _, c := range cases {
		got := r.send(c.raw, "GET")
		if got.status != c.status {
			t.Errorf("%s: status %d, want %d", c.name, got.status, c.status)
		}
		if (got.header.Get("Cache-Control") == "no-store") != c.noStore {
			t.Errorf("%s: no-store %q", c.name, got.header.Get("Cache-Control"))
		}
		hasCORS := got.header.Get("Access-Control-Allow-Origin") == "null" && got.header.Get("Vary") == "Origin"
		if hasCORS != c.cors || (!c.cors && (got.header.Get("Access-Control-Allow-Origin") != "" || got.header.Get("Vary") != "")) {
			t.Errorf("%s: cors %v", c.name, got.header)
		}
		for _, n := range headerNames(got.head) {
			switch n {
			case "Content-Type", "Content-Length", "X-Content-Type-Options", "Cache-Control",
				"Access-Control-Allow-Origin", "Vary", "Connection":
			default:
				t.Errorf("%s: extra header %q", c.name, n)
			}
		}
	}
}

// Plan §3.1: a 404 from route is early iff the raw target holds "?"; a query target that is
// neither early nor routed is always 400.
func TestEarly404Invariant(t *testing.T) {
	targets := []string{"/tv/v1/media/x?", "/tv/v1/hls/a/b?q", "/tv/v1/preview/movie:1?", "/tv/v2/preview/show:2?a=b",
		"/tv/v2/new/x?a", "/tv/v2/new/?", "/tv/v2/new/rows/?type=all", "/healthz?", "/nope?x", "/tv/v2/home?type=bad",
		"/tv/v2/new?type=all&x=1", "/tv/v1/media/x", "/nope", "/tv/v2/new/x", "/img/t/w92/a.jpg?x", "?", "/?",
		"/tv/v2/search?type=all&q=a", "/tv/v2/title/movie:1?x", "/tv/v1/home?"}
	for _, raw := range targets {
		res := route.Classify(raw)
		hasQuery := strings.Contains(raw, "?")
		path := raw
		if i := strings.IndexByte(raw, '?'); i >= 0 {
			path = raw[:i]
		}
		bare := strings.HasPrefix(path, "/tv/v1/preview/") || strings.HasPrefix(path, "/tv/v2/preview/") ||
			strings.HasPrefix(path, "/tv/v1/media/") || strings.HasPrefix(path, "/tv/v1/hls/")
		newOther := strings.HasPrefix(path, "/tv/v2/new/") && path != "/tv/v2/new/rows"
		early := hasQuery && (bare || newOther)
		if res.Status == 404 && hasQuery != early {
			t.Errorf("%q: 404 with query but not an early refusal", raw)
		}
		if early && res.Status != 404 {
			t.Errorf("%q: early refusal answered %d", raw, res.Status)
		}
		if hasQuery && !early && res.Status != 200 && res.Status != 400 {
			t.Errorf("%q: query target neither routed nor 400: %d", raw, res.Status)
		}
	}
}

// A refusal of a request that carries a body (TE or a non-zero CL) closes the connection, so
// no byte of that body can be read as a next request (request smuggling).
func TestFramingRefusalCloses(t *testing.T) {
	r := newRig(t)
	h := "Host: " + r.host
	smuggled := "GET /healthz HTTP/1.1\r\n" + h + "\r\n\r\n"
	for name, raw := range map[string]string{
		"CL body": "GET /healthz HTTP/1.1\r\n" + h + "\r\nContent-Length: " + itoa(len(smuggled)) + "\r\n\r\n" + smuggled,
		"chunked": "GET /healthz HTTP/1.1\r\n" + h + "\r\nTransfer-Encoding: chunked\r\n\r\n" +
			strings.ToLower(hex(len(smuggled))) + "\r\n" + smuggled + "\r\n0\r\n\r\n",
		"TE and CL": "GET /healthz HTTP/1.1\r\n" + h + "\r\nContent-Length: 4\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n" + smuggled,
	} {
		all := string(r.rawAll(raw))
		if strings.Count(all, "HTTP/1.1 ") != 1 || !strings.HasPrefix(all, "HTTP/1.1 400 ") {
			t.Errorf("%s: answers %q", name, all)
		}
	}
}

func hex(n int) string { return strconv.FormatInt(int64(n), 16) }

// Keep-alive: ordinary answers keep the connection; pipelined requests are answered in order.
func TestKeepAlivePipelining(t *testing.T) {
	r := newRig(t)
	c := r.dial()
	br := bufio.NewReader(c)
	io.WriteString(c, r.request("GET", "/healthz")+r.request("GET", "/nope")+r.request("GET", "/healthz", "Origin: null"))
	a, b, d := readResp(t, br, "GET"), readResp(t, br, "GET"), readResp(t, br, "GET")
	if a.status != 200 || b.status != 404 || d.status != 200 || d.header.Get("Access-Control-Allow-Origin") != "null" {
		t.Fatalf("pipelined %d %d %d", a.status, b.status, d.status)
	}
	for _, x := range []*resp{a, b, d} {
		if x.header.Get("Connection") == "close" || x.header.Get("Date") != "" {
			t.Fatalf("head %q", x.head)
		}
	}
	// Still open: one more request on the same connection.
	io.WriteString(c, r.request("GET", "/healthz"))
	if e := readResp(t, br, "GET"); e.status != 200 {
		t.Fatalf("after pipelining: %d", e.status)
	}
}

// Parser-boundary rows (plan §7 P1–P7): what net/http does before the handler, pinned so the
// divergence allowlist (T6c) names a test for each. No answer ever echoes the request.
func TestParserBoundary(t *testing.T) {
	r := newRig(t)
	h := "Host: " + r.host
	plain := func(name, raw string, statuses ...int) {
		t.Helper()
		all := string(r.rawAll(raw))
		ok := false
		for _, s := range statuses {
			if strings.HasPrefix(all, "HTTP/1.1 "+itoa(s)+" ") {
				ok = true
			}
		}
		if !ok || strings.Contains(all, secret) || strings.Contains(all, "application/json") {
			t.Errorf("%s: got %q, want plain %v", name, all, statuses)
		}
	}
	// P1
	plain("P1 tab in request line", "GET\t/healthz"+secret+" HTTP/1.1\r\n"+h+"\r\n\r\n", 400)
	plain("P1 bad path escape", "GET /%zz"+secret+" HTTP/1.1\r\n"+h+"\r\n\r\n", 400)
	plain("P1 bad header name", "GET /healthz HTTP/1.1\r\n"+h+"\r\nBad Name"+secret+": x\r\n\r\n", 400)
	plain("P1 bad header value", "GET /healthz HTTP/1.1\r\n"+h+"\r\nX-A: a\x01"+secret+"\r\n\r\n", 400)
	plain("P1 headers over the limit", "GET /healthz HTTP/1.1\r\n"+h+"\r\nX-Big: "+strings.Repeat("a", MaxHeaderBytes+8192)+secret+"\r\n\r\n", 431)
	plain("P1 HTTP/0.9", "GET /healthz"+secret+"\r\n\r\n", 400)
	plain("P1 version 2", "GET /healthz HTTP/2.0\r\n"+h+"\r\n\r\n"+secret, 505)
	// P2
	plain("P2 no Host on 1.1", "GET /healthz HTTP/1.1\r\n\r\n", 400)
	plain("P2 two Host", "GET /healthz HTTP/1.1\r\n"+h+"\r\n"+h+"\r\n\r\n", 400)
	// P3
	plain("P3 TE gzip", "GET /healthz HTTP/1.1\r\n"+h+"\r\nTransfer-Encoding: gzip"+secret+"\r\n\r\n", 501)
	plain("P3 TE identity", "GET /healthz HTTP/1.1\r\n"+h+"\r\nTransfer-Encoding: identity\r\n\r\n", 501)
	plain("P3 TE chunked twice", "GET /healthz HTTP/1.1\r\n"+h+"\r\nTransfer-Encoding: chunked, chunked\r\n\r\n", 501)
	plain("P3 Expect", "GET /healthz HTTP/1.1\r\n"+h+"\r\nExpect: x-"+secret+"\r\n\r\n", 417)
	// Differing Content-Length values and bad ones never reach the handler.
	plain("CL differ", "GET /healthz HTTP/1.1\r\n"+h+"\r\nContent-Length: 0\r\nContent-Length: 1\r\n\r\nx", 400)
	plain("CL junk", "GET /healthz HTTP/1.1\r\n"+h+"\r\nContent-Length: x"+secret+"\r\n\r\n", 400)
	plain("CL negative", "GET /healthz HTTP/1.1\r\n"+h+"\r\nContent-Length: -1\r\n\r\n", 400)
	// G16: the h2c preface is never served as HTTP/2.
	all := r.rawAll("PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n")
	if !strings.HasPrefix(string(all), "HTTP/1.1 ") || strings.Contains(string(all), "\x00\x00") {
		t.Errorf("h2c preface answered %q", all)
	}
	// P4 is in TestGuardOrder (absolute form: 403).
	// P5: duplicate identical Content-Length: 0 is merged and served.
	if got := r.send("GET /healthz HTTP/1.1\r\n"+h+"\r\nContent-Length: 0\r\nContent-Length: 0\r\n\r\n", "GET"); got.status != 200 {
		t.Errorf("P5: %d", got.status)
	}
	// P6: Transfer-Encoding on HTTP/1.0 is dropped by net/http and the request served.
	if got := r.send("GET /healthz HTTP/1.0\r\n"+h+"\r\nTransfer-Encoding: chunked\r\n\r\n", "GET"); got.status != 200 {
		t.Errorf("P6: %d", got.status)
	}
	// P7: trailing whitespace in Host and Origin is trimmed by net/http.
	if got := r.send("GET /healthz HTTP/1.1\r\nHost: "+r.host+" \t\r\nOrigin: null \r\n\r\n", "GET"); got.status != 200 ||
		got.header.Get("Access-Control-Allow-Origin") != "null" {
		t.Errorf("P7: %d %v", got.status, got.header)
	}
	// Accepted by net/http and answered by the handler (JSON, never an echo):
	// a bad escape in the query (only the path is checked), HTTP/1.2 (served as 1.x) and an
	// obs-fold continuation line (folded into the previous value; risk 1 of the plan).
	served := func(name, raw string, status int) {
		t.Helper()
		got := r.send(raw, "GET")
		if got.status != status || !strings.HasPrefix(got.header.Get("Content-Type"), "application/json") ||
			strings.Contains(got.head+string(got.body), secret) {
			t.Errorf("%s: %d %q %q", name, got.status, got.head, got.body)
		}
	}
	served("bad escape in query", "GET /healthz?q=%zz"+secret+" HTTP/1.1\r\n"+h+"\r\n\r\n", 400)
	served("HTTP/1.2", "GET /healthz HTTP/1.2\r\n"+h+"\r\n\r\n", 200)
	served("obs-fold", "GET /healthz HTTP/1.1\r\n"+h+"\r\nX-A: a\r\n "+secret+"\r\n\r\n", 200)
	// P9: a folded Host value is joined by net/http; an empty first line folds to the
	// continuation alone. Pinned; a browser cannot send it.
	plain("P9 folded host junk", "GET /healthz HTTP/1.1\r\nHost: evil\r\n "+r.host+"\r\n\r\n", 400)
	if got := r.send("GET /healthz HTTP/1.1\r\nHost:\r\n "+r.host+"\r\n\r\n", "GET"); got.status != 200 {
		t.Errorf("P9 folded empty Host + continuation: %d (pinned: served as the continuation value)", got.status)
	}
	// Nothing above reached the upstream.
	if n := r.up.total(); n != 0 {
		t.Errorf("upstream calls %d", n)
	}
}

// The header read deadline closes a connection that never finishes its head.
func TestReadHeaderTimeout(t *testing.T) {
	r := newRig(t, func(c *Config) { c.Timeouts.ReadHeader = 200 * time.Millisecond })
	c := r.dial()
	io.WriteString(c, "GET /healthz HTTP/1.1\r\nHost: "+r.host+"\r\n")
	start := time.Now()
	b, _ := io.ReadAll(c)
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("closed after %v", d)
	}
	if strings.Contains(string(b), "200 OK") {
		t.Fatalf("answered %q", b)
	}
}

// An idle keep-alive connection is closed after the Idle timeout.
func TestIdleTimeout(t *testing.T) {
	r := newRig(t, func(c *Config) { c.Timeouts.Idle = 200 * time.Millisecond })
	c := r.dial()
	br := bufio.NewReader(c)
	io.WriteString(c, r.request("GET", "/healthz"))
	readResp(t, br, "GET")
	start := time.Now()
	_, err := br.ReadByte()
	if err == nil || time.Since(start) > 3*time.Second {
		t.Fatalf("idle connection: %v after %v", err, time.Since(start))
	}
}
