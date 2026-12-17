package capability

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/upstream"
)

// Distinct read and write keys prove each call uses the right credential.
const (
	testKey      = "hak_" + "KKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKK" // read key, 4 + 43
	testWriteKey = "hak_" + "WWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWW" // write key
)

// Upstream text that must never reach a Result.
const (
	testCSRF = "csrf-SECRET-TOKEN-0123456789"
	testName = "Household Owner Name"
)

// reply is one canned upstream answer.
type reply struct {
	status int
	header http.Header
	body   []byte
	length int64 // Content-Length claimed; -1 unknown
	err    error
	block  bool
}

// seenReq is what the fake upstream received.
type seenReq struct {
	method, path, query, key, body, contentType string
}

// fakeRT is a deterministic RoundTripper recording what it saw.
type fakeRT struct {
	mu    sync.Mutex
	next  func(method, path string, n int) reply
	seen  []seenReq
	delay time.Duration
}

func (t *fakeRT) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.seen)
}

func (t *fakeRT) requests() []seenReq {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]seenReq(nil), t.seen...)
}

func (t *fakeRT) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
		req.Body.Close()
	}
	t.mu.Lock()
	t.seen = append(t.seen, seenReq{req.Method, req.URL.Path, req.URL.RawQuery, req.Header.Get("X-Api-Key"), string(body), req.Header.Get("Content-Type")})
	r := t.next(req.Method, req.URL.Path, len(t.seen))
	delay := t.delay
	t.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	if r.block {
		<-req.Context().Done()
		return nil, req.Context().Err()
	}
	if r.err != nil {
		return nil, r.err
	}
	h := r.header
	if h == nil {
		h = http.Header{"Content-Type": {"application/json"}}
	}
	length := r.length
	if length == 0 {
		length = int64(len(r.body))
	}
	return &http.Response{
		StatusCode:    r.status,
		Header:        h,
		Body:          io.NopCloser(bytes.NewReader(r.body)),
		ContentLength: length,
		Request:       req,
	}, nil
}

// probe400 is the answer every gate probe gets from 7e27952 once accounts.Gate let it through.
var probe400 = reply{status: 400, body: []byte(`{"error":"send {\"id\": \"tmdb:<number>\"}"}`)}

// routed answers /auth/me with me and every other call with probe(method+" "+path).
func routed(me reply, probe func(key string) reply) func(string, string, int) reply {
	return func(method, path string, _ int) reply {
		if method == http.MethodGet && path == ProbePath {
			return me
		}
		if probe == nil {
			return probe400
		}
		return probe(method + " " + path)
	}
}

func newClient(t *testing.T, rt http.RoundTripper, timeout time.Duration) *upstream.Client {
	t.Helper()
	c, err := upstream.New(upstream.Config{
		BaseURL:   "http://holyarrs.test:8080",
		Key:       func() string { return testKey },
		Transport: rt,
		Timeout:   timeout,
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func writeKey() upstream.WriteKey { return upstream.NewWriteKey(func() string { return testWriteKey }) }

func writeKeyZero() upstream.WriteKey { return upstream.WriteKey{} }

func newEval(t *testing.T, rt http.RoundTripper, timeout time.Duration) *Evaluator {
	t.Helper()
	return New(newClient(t, rt, timeout), writeKey())
}

// evaluate answers /auth/me with me and every probe with 400.
func evaluate(t *testing.T, me reply) Result {
	t.Helper()
	return newEval(t, &fakeRT{next: routed(me, nil)}, time.Second).Evaluate(context.Background())
}

// meBody is the exact key set HolyArrs 7e27952 GET /api/v1/auth/me answers
// (BE internal/accounts/signin.go:302-306), for an owner. It sends no key scope.
func meBody(edit func(m map[string]any)) map[string]any {
	m := map[string]any{
		"id": 1, "name": testName, "via": "api_key", "csrf": testCSRF, "role": "owner",
		"perms":      []string{"ask", "ask_four_k", "auto_approve", "auto_approve_four_k", "approve", "manage_library", "settings", "save_files"},
		"two_factor": false, "must_two_factor": false, "auth_method": "", "local_recent": false,
		"outside_recent": false, "setup_recent": false, "recent_proof": false, "setup_open": false,
		"setup_skipped": false, "has_password": true, "avatar": "", "safe_mode": false, "held": []string{},
		"max_rating": "", "rating_country": "US", "views": map[string]any{}, "opens_on": "home", "hands_off": false,
	}
	if edit != nil {
		edit(m)
	}
	return m
}

func encode(t testing.TB, m map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func ok200(b []byte) reply { return reply{status: 200, body: b} }

var errTransport = errors.New("dial tcp 10.0.0.1:8080: connect: refused " + testKey)

func itoa(n int) string { return strconv.Itoa(n) }
