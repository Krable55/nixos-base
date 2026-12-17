package server

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"

	"holyarrs-tv-proxy-go/internal/route"
)

const (
	fakeWrite    route.Kind = 1000 // a paired write route with a handler
	fakeAbsent   route.Kind = 1001 // a paired write route with no handler (writes off)
	fakeTarget              = "/tv/v2/test/write"
	absentTarget            = "/tv/v2/test/absent"
)

// fakeWrites routes two fake write kinds through the real pipeline and records handler calls.
type fakeWrites struct {
	mu    sync.Mutex
	calls []map[string]json.RawMessage
}

func installFakeWrites(t *testing.T) *fakeWrites {
	f := &fakeWrites{}
	oldClassify, oldWrites := classify, pairedWrites
	classify = func(raw string) route.Result {
		switch raw {
		case fakeTarget:
			return route.Result{Kind: fakeWrite, Status: 200, Post: true, NoStore: true, CORSPath: true}
		case absentTarget:
			return route.Result{Kind: fakeAbsent, Status: 200, Post: true, NoStore: true, CORSPath: true}
		}
		return oldClassify(raw)
	}
	pairedWrites = map[route.Kind]writeRoute{fakeWrite: {shapes: [][]string{{"target"}},
		handle: func(_ *Server, p *reply, _ *http.Request, _ route.Result, fields map[string]json.RawMessage) {
			f.mu.Lock()
			f.calls = append(f.calls, fields)
			f.mu.Unlock()
			p.json(200, []byte(`{"schema_version":2,"ok":true,"state":{}}`))
		}}}
	t.Cleanup(func() { classify, pairedWrites = oldClassify, oldWrites })
	return f
}

func (f *fakeWrites) n() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }

// pairToken runs the whole pairing flow over HTTP and returns the TV's token.
func (r *rig) pairToken(clk *stepClock) string {
	r.t.Helper()
	s := r.start()
	n := r.pageNonce(s.UserCode)
	if got := r.approve("code=" + s.UserCode + "&nonce=" + n + "&decision=approve"); got.status != 200 {
		r.t.Fatalf("approve: %d", got.status)
	}
	clk.advance(5 * 1e9)
	p := r.poll(s.DeviceCode)
	if p.Status != "approved" {
		r.t.Fatalf("poll: %+v", p)
	}
	return p.Token
}

// pairing.v2 slice: every paired write passes rules 1 to 6 and then the pairing token check
// (rule 7, fail closed with 401 unpaired) before its handler; the token never reaches it.
func TestWriteAuthMiddleware(t *testing.T) {
	f := installFakeWrites(t)
	clk := &stepClock{}
	r := newRigOn(t, spreadSources(t), clk.edit, func(c *Config) { c.Writes = true }) // many requests: not about perSourceConns
	tok := r.pairToken(clk)
	unknown := "cGFpcmluZy10b2tlbi1leGFtcGxlLWFiY2RlZmdoaWo"
	rows := []struct {
		name, target, body string
		status             int
	}{
		{"no token", fakeTarget, `{"target":"movie:1"}`, 401},
		{"short token", fakeTarget, `{"target":"movie:1","pairing_token":"x"}`, 401},
		{"unknown token", fakeTarget, `{"target":"movie:1","pairing_token":"` + unknown + `"}`, 401},
		{"number token", fakeTarget, `{"target":"movie:1","pairing_token":1}`, 401},
		{"object token", fakeTarget, `{"target":"movie:1","pairing_token":{"a":"` + tok + `"}}`, 401},
		{"padded token", fakeTarget, `{"target":"movie:1","pairing_token":" ` + tok + `"}`, 401},
		{"null token", fakeTarget, `{"target":"movie:1","pairing_token":null}`, 400},
		{"extra key", fakeTarget, `{"target":"movie:1","x":1,"pairing_token":"` + tok + `"}`, 400},
		{"missing key", fakeTarget, `{"pairing_token":"` + tok + `"}`, 400},
		{"dup token", fakeTarget, `{"target":"movie:1","pairing_token":"` + tok + `","pairing_token":"` + tok + `"}`, 400},
		{"nested null", fakeTarget, `{"target":[null],"pairing_token":"` + tok + `"}`, 400},
		{"nested dup", fakeTarget, `{"target":{"a":1,"a":2},"pairing_token":"` + tok + `"}`, 400},
		{"absent, bad token", absentTarget, `{"pairing_token":"` + unknown + `"}`, 401},
		{"absent, good token", absentTarget, `{"pairing_token":"` + tok + `"}`, 404},
	}
	for _, x := range rows {
		got := r.post(x.target, textPlain, x.body, "Origin: null")
		if got.status != x.status || !sameJSON(got.body, []byte(writeErr[x.status])) {
			t.Errorf("%s: %d %q, want %d", x.name, got.status, got.body, x.status)
		}
		if got.header.Get("Cache-Control") != "no-store" || got.header.Get("Access-Control-Allow-Origin") != "null" {
			t.Errorf("%s: headers %q", x.name, got.head)
		}
	}
	if f.n() != 0 {
		t.Fatalf("handler ran %d times on refusals", f.n())
	}
	got := r.post(fakeTarget, textPlain, `{"target":"movie:1","pairing_token":"`+tok+`"}`, "Origin: null")
	if got.status != 200 || f.n() != 1 {
		t.Fatalf("paired write: %d %q, calls %d", got.status, got.body, f.n())
	}
	f.mu.Lock()
	fields := f.calls[0]
	f.mu.Unlock()
	if len(fields) != 1 || string(fields["target"]) != `"movie:1"` {
		t.Fatalf("handler fields %q", fields)
	}
	// Write rules 1 to 5 still come first: a GET with a good token in a body is 405.
	if got := r.send(r.request("GET", fakeTarget), "GET"); got.status != 405 || got.header.Get("Allow") != "POST" {
		t.Fatalf("GET on a write route: %d", got.status)
	}
	// A revoked token fails closed.
	r.srv.pairs.Revoke(tok)
	got = r.post(fakeTarget, textPlain, `{"target":"movie:1","pairing_token":"`+tok+`"}`, "Origin: null")
	wantError(t, got, 401, writeErr)
	if f.n() != 1 {
		t.Fatal("handler ran with a revoked token")
	}
	// Reads stay token-free.
	if got := r.get("/healthz"); got.status != 200 {
		t.Fatalf("read without token: %d", got.status)
	}
	checkLogs(t, r.log.all(), tok)
}
