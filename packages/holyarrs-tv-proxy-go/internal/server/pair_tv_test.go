package server

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// pairing.v2 slice: POST /tv/v2/pair/start answers the contract's pairStartResponse with
// no-store and the read CORS answer for Origin null.
func TestPairStartAnswer(t *testing.T) {
	r := newRig(t)
	got := r.post("/tv/v2/pair/start", textPlain, "{}", "Origin: null")
	if got.status != 200 {
		t.Fatalf("status %d %q", got.status, got.body)
	}
	if got.header.Get("Content-Type") != jsonType || got.header.Get("Cache-Control") != "no-store" ||
		got.header.Get("Access-Control-Allow-Origin") != "null" || got.header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("headers %q", got.head)
	}
	var keys map[string]any
	if err := json.Unmarshal(got.body, &keys); err != nil {
		t.Fatal(err)
	}
	var names []string
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "device_code,expires_in,interval,schema_version,user_code,verification_uri,verification_uri_complete" {
		t.Fatalf("keys %v", names)
	}
	var s started
	_ = json.Unmarshal(got.body, &s)
	if s.SchemaVersion != 2 || !userCodeRe.MatchString(s.UserCode) || !secretRe.MatchString(s.DeviceCode) ||
		s.VerificationURI != "http://"+r.host+"/pair" ||
		s.VerificationURIComplete != "http://"+r.host+"/pair?code="+s.UserCode ||
		s.ExpiresIn != 600 || s.Interval != 5 {
		t.Fatalf("answer %+v", s)
	}
	// A new start replaces the pending code.
	s2 := r.start()
	if s2.UserCode == s.UserCode || s2.DeviceCode == s.DeviceCode {
		t.Fatal("start did not mint new codes")
	}
	checkLogs(t, r.log.all(), s.UserCode, s.DeviceCode, s2.UserCode, s2.DeviceCode)
}

// Write rules 1 to 6 on both TV pairing routes, in the contract's order.
func TestPairTVWriteRules(t *testing.T) {
	r := newRigOn(t, spreadSources(t))
	h := "Host: " + r.host
	ok := "Content-Type: " + textPlain + "\r\nContent-Length: 2\r\n\r\n{}"
	type row struct {
		name   string
		raw    string
		method string
		status int
		table  map[int]string
		allow  bool
	}
	rows := []row{
		{"GET", "GET /tv/v2/pair/start HTTP/1.1\r\n" + h + "\r\n\r\n", "GET", 405, writeErr, true},
		{"HEAD", "HEAD /tv/v2/pair/poll HTTP/1.1\r\n" + h + "\r\n\r\n", "HEAD", 405, nil, true},
		{"OPTIONS", "OPTIONS /tv/v2/pair/start HTTP/1.1\r\n" + h + "\r\nOrigin: null\r\n\r\n", "OPTIONS", 405, writeErr, true},
		{"PUT bad host", "PUT /tv/v2/pair/start HTTP/1.1\r\nHost: evil:1\r\n" + ok, "PUT", 405, writeErr, true},
		{"bad host", "POST /tv/v2/pair/start HTTP/1.1\r\nHost: evil:1\r\n" + ok, "POST", 403, general, false},
		{"other origin", "POST /tv/v2/pair/start HTTP/1.1\r\n" + h + "\r\nOrigin: http://" + r.host + "\r\n" + ok, "POST", 403, general, false},
		{"two null origins", "POST /tv/v2/pair/start HTTP/1.1\r\n" + h + "\r\nOrigin: null\r\nOrigin: null\r\n" + ok, "POST", 403, general, false},
		{"query", "POST /tv/v2/pair/start?x=1 HTTP/1.1\r\n" + h + "\r\n" + ok, "POST", 400, writeErr, false},
		{"bare query", "POST /tv/v2/pair/poll? HTTP/1.1\r\n" + h + "\r\n" + ok, "POST", 400, writeErr, false},
		{"trailing slash", "POST /tv/v2/pair/start/ HTTP/1.1\r\n" + h + "\r\n" + ok, "POST", 400, writeErr, false},
		{"no type", "POST /tv/v2/pair/start HTTP/1.1\r\n" + h + "\r\nContent-Length: 2\r\n\r\n{}", "POST", 415, writeErr, false},
		{"json type", "POST /tv/v2/pair/start HTTP/1.1\r\n" + h + "\r\nContent-Type: application/json\r\nContent-Length: 2\r\n\r\n{}", "POST", 415, writeErr, false},
		{"type spaced", "POST /tv/v2/pair/start HTTP/1.1\r\n" + h + "\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Length: 2\r\n\r\n{}", "POST", 415, writeErr, false},
		{"two types", "POST /tv/v2/pair/start HTTP/1.1\r\n" + h + "\r\nContent-Type: " + textPlain + "\r\nContent-Type: " + textPlain + "\r\nContent-Length: 2\r\n\r\n{}", "POST", 415, writeErr, false},
		{"no length", "POST /tv/v2/pair/start HTTP/1.1\r\n" + h + "\r\nContent-Type: " + textPlain + "\r\n\r\n", "POST", 411, writeErr, false},
		{"chunked", "POST /tv/v2/pair/start HTTP/1.1\r\n" + h + "\r\nContent-Type: " + textPlain + "\r\nTransfer-Encoding: chunked\r\n\r\n2\r\n{}\r\n0\r\n\r\n", "POST", 411, writeErr, false},
		{"too long", "POST /tv/v2/pair/start HTTP/1.1\r\n" + h + "\r\nContent-Type: " + textPlain + "\r\nContent-Length: 2049\r\n\r\n{}", "POST", 413, writeErr, false},
		{"empty body", "POST /tv/v2/pair/start HTTP/1.1\r\n" + h + "\r\nContent-Type: " + textPlain + "\r\nContent-Length: 0\r\n\r\n", "POST", 400, writeErr, false},
	}
	bodies := []struct{ target, body string }{
		{"start", `{"x":1}`}, {"start", `[]`}, {"start", `{}{}`}, {"start", `{} x`}, {"start", `"{}"`},
		{"start", "{\"\xff\":1}"}, {"start", `{"pairing_token":"x"}`},
		{"poll", `{}`}, {"poll", `{"device_code":"x"}`}, {"poll", `{"device_code":null}`},
		{"poll", `{"device_code":1}`},
		{"poll", `{"device_code":"Zm9vYmFyLWRldmljZS1jb2RlLWV4YW1wbGUtMDEyMzQ","device_code":"Zm9vYmFyLWRldmljZS1jb2RlLWV4YW1wbGUtMDEyMzQ"}`},
		{"poll", `{"device_code":"Zm9vYmFyLWRldmljZS1jb2RlLWV4YW1wbGUtMDEyMzQ","pairing_token":"x"}`},
		{"poll", `{"device_code":"Zm9vYmFyLWRldmljZS1jb2RlLWV4YW1wbGUtMDEyMzQ!"}`},
	}
	for _, b := range bodies {
		rows = append(rows, row{"body " + b.target + " " + b.body,
			"POST /tv/v2/pair/" + b.target + " HTTP/1.1\r\n" + h + "\r\nOrigin: null\r\nContent-Type: " + textPlain +
				"\r\nContent-Length: " + strconv.Itoa(len(b.body)) + "\r\n\r\n" + b.body, "POST", 400, writeErr, false})
	}
	for _, x := range rows {
		got := r.send(x.raw, x.method)
		if got.status != x.status {
			t.Errorf("%s: status %d, want %d (%q)", x.name, got.status, x.status, got.body)
			continue
		}
		if x.table != nil && !sameJSON(got.body, []byte(x.table[x.status])) {
			t.Errorf("%s: body %q", x.name, got.body)
		}
		if (got.header.Get("Allow") == "POST") != x.allow {
			t.Errorf("%s: Allow %q", x.name, got.header.Get("Allow"))
		}
		if got.header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: no no-store: %q", x.name, got.head)
		}
		if got.header.Get("Access-Control-Allow-Origin") != "" && !strings.Contains(x.raw, "Origin: null\r\n") {
			t.Errorf("%s: CORS without Origin null", x.name)
		}
	}
}

// Pair start is limited to a bucket of 3 refilled 1 every 200 s (write rule 10), spent only by
// a request that passed rules 1 to 6.
func TestPairStartRateLimit(t *testing.T) {
	clk := &stepClock{}
	r := newRig(t, clk.edit)
	for i := 0; i < 3; i++ {
		_ = r.post("/tv/v2/pair/start", textPlain, `{"x":1}`) // refused at rule 6: spends nothing
	}
	for i := 0; i < 3; i++ {
		r.start()
	}
	got := r.post("/tv/v2/pair/start", textPlain, "{}", "Origin: null")
	wantError(t, got, 429, pairErr)
	if got.header.Get("Cache-Control") != "no-store" || got.header.Get("Access-Control-Allow-Origin") != "null" {
		t.Fatalf("429 headers %q", got.head)
	}
	clk.advance(199 * time.Second)
	wantError(t, r.post("/tv/v2/pair/start", textPlain, "{}"), 429, pairErr)
	clk.advance(time.Second)
	r.start()
	wantError(t, r.post("/tv/v2/pair/start", textPlain, "{}"), 429, pairErr)
}
