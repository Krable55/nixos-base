package upstream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// sendRig records each request's body and context deadline as the transport saw them.
type sendRig struct {
	mu        sync.Mutex
	bodies    [][]byte
	deadlines []time.Time
}

func (s *sendRig) wrap(reply func(*http.Request) cupReply) func(*http.Request) cupReply {
	return func(r *http.Request) cupReply {
		var b []byte
		if r.Body != nil {
			b, _ = io.ReadAll(r.Body)
		}
		d, _ := r.Context().Deadline()
		s.mu.Lock()
		s.bodies = append(s.bodies, b)
		s.deadlines = append(s.deadlines, d)
		s.mu.Unlock()
		return reply(r)
	}
}

func sendKey() WriteKey { return NewWriteKey(func() string { return cupKey2 }) }

func sendSetup(t *testing.T, reply func(*http.Request) cupReply) (*Client, *cupTransport, *sendRig) {
	t.Helper()
	rig := &sendRig{}
	tr := &cupTransport{reply: rig.wrap(reply)}
	return cupClient(t, "http://holyarrs.test:8080/base", tr, func() string { return cupKey }), tr, rig
}

func sendJSON(status int, body string) func(*http.Request) cupReply {
	return cupFixed(cupReply{status: status, body: []byte(body), header: http.Header{"Content-Type": {"application/json"}}})
}

func TestSendShapeExactMethodPathBodyAndWriteKey(t *testing.T) {
	cupNoLeak(t)
	c, tr, rig := sendSetup(t, sendJSON(200, `{"state":"cleaned"}`))
	body := []byte(`{"delete_files":true,"turn_down":true,"search_again":true}`)
	res, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/api/v1/downloads/7/remove", Body: body})
	if err != nil || res == nil || res.Status != 200 || res.Class != SendOK {
		t.Fatalf("res %+v err %v", res, err)
	}
	reqs := tr.Requests()
	if len(reqs) != 1 {
		t.Fatalf("%d requests", len(reqs))
	}
	r := reqs[0]
	if r.Method != "POST" || r.URL.Scheme != "http" || r.URL.Host != "holyarrs.test:8080" || r.Host != "holyarrs.test:8080" {
		t.Fatalf("method %s target %v host %q", r.Method, r.URL, r.Host)
	}
	if got := r.URL.RequestURI(); got != "/base/api/v1/downloads/7/remove" {
		t.Fatalf("uri %q", got)
	}
	if string(rig.bodies[0]) != string(body) || r.ContentLength != int64(len(body)) || len(r.TransferEncoding) != 0 {
		t.Fatalf("body %q length %d te %v", rig.bodies[0], r.ContentLength, r.TransferEncoding)
	}
	want := map[string]string{"X-Api-Key": cupKey2, "Accept": "application/json", "User-Agent": UserAgent,
		"Content-Type": "application/json"}
	if len(r.Header) != len(want) {
		t.Fatalf("headers %v", r.Header)
	}
	for k, v := range want {
		if got := r.Header.Values(k); len(got) != 1 || got[0] != v {
			t.Fatalf("%s = %v", k, got)
		}
	}
	if !tr.allClosed() {
		t.Fatal("response body left open")
	}
}

func TestSendNilBodySendsNoBodyOrContentType(t *testing.T) {
	c, tr, rig := sendSetup(t, sendJSON(200, `{}`))
	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		if _, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: m, Path: "/api/v1/releases/3/turn-down"}); err != nil {
			t.Fatalf("%s: %v", m, err)
		}
	}
	for i, r := range tr.Requests() {
		if r.ContentLength != 0 || len(rig.bodies[i]) != 0 || r.Header.Get("Content-Type") != "" {
			t.Fatalf("%s: length %d body %q ct %q", r.Method, r.ContentLength, rig.bodies[i], r.Header.Get("Content-Type"))
		}
	}
	if got := len(tr.Requests()); got != 4 {
		t.Fatalf("%d requests", got)
	}
}

func TestSendUsesOnlyTheWriteCredential(t *testing.T) {
	c, tr, _ := sendSetup(t, sendJSON(200, `{}`))
	for name, cred := range map[string]WriteKey{
		"zero":    {},
		"nil":     NewWriteKey(nil),
		"bad":     NewWriteKey(func() string { return "nope" }),
		"newline": NewWriteKey(func() string { return cupKey2 + "\n" }),
	} {
		_, err := c.Send(cupCtx(), cred, SendRequest{Method: "POST", Path: "/api/v1/hidden", Body: []byte(`{}`)})
		if e := cupKindOf(t, err); e.Kind != KindUnavailable {
			t.Fatalf("%s: kind %s", name, e.Kind)
		}
	}
	if n := len(tr.Requests()); n != 0 {
		t.Fatalf("read key must never stand in for the write key: %d requests", n)
	}
	if s := fmt.Sprintf("%v %+v %#v", sendKey(), sendKey(), sendKey()); strings.Contains(s, cupKey2) || strings.Contains(s, "0x") {
		t.Fatalf("write key formats as %q", s)
	}
}

func TestSendRefusesBadRequestsBeforeSending(t *testing.T) {
	c, tr, _ := sendSetup(t, sendJSON(200, `{}`))
	cases := map[string]SendRequest{
		"get":          {Method: "GET", Path: "/api/v1/x"},
		"head":         {Method: "HEAD", Path: "/api/v1/x"},
		"lower":        {Method: "post", Path: "/api/v1/x"},
		"empty method": {Path: "/api/v1/x"},
		"connect":      {Method: "CONNECT", Path: "/api/v1/x"},
		"absolute":     {Method: "POST", Path: "http://evil.test/api"},
		"authority":    {Method: "POST", Path: "//evil.test/api"},
		"relative":     {Method: "POST", Path: "api/v1/x"},
		"dotdot":       {Method: "POST", Path: "/../x"},
		"encoded dot":  {Method: "POST", Path: "/%2e%2e/x"},
		"fragment":     {Method: "POST", Path: "/x#y"},
		"space":        {Method: "POST", Path: "/x y"},
		"empty path":   {Method: "POST"},
		"body cap":     {Method: "POST", Path: "/x", Body: make([]byte, SendBodyCap+1)},
	}
	for name, r := range cases {
		_, err := c.Send(cupCtx(), sendKey(), r)
		if e := cupKindOf(t, err); e.Kind != KindUnavailable {
			t.Fatalf("%s: kind %s", name, e.Kind)
		}
	}
	if n := len(tr.Requests()); n != 0 {
		t.Fatalf("%d requests sent", n)
	}
	// Exactly the cap is admitted.
	if _, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/x", Body: make([]byte, SendBodyCap)}); err != nil {
		t.Fatalf("body at cap: %v", err)
	}
}

func TestSendNeverFollowsRedirects(t *testing.T) {
	for _, status := range []int{301, 302, 303, 307, 308} {
		c, tr, _ := sendSetup(t, cupFixed(cupReply{status: status, header: http.Header{"Location": {"http://evil.test/steal"}}}))
		res, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/api/v1/asks", Body: []byte(`{}`)})
		if err != nil || res.Status != status || res.Class != SendUnavailable {
			t.Fatalf("%d: %+v %v", status, res, err)
		}
		reqs := tr.Requests()
		if len(reqs) != 1 || reqs[0].URL.Host != "holyarrs.test:8080" {
			t.Fatalf("%d: followed: %d requests", status, len(reqs))
		}
	}
}

func TestSendClassifiesStatusWithoutRetry(t *testing.T) {
	cases := []struct {
		status int
		class  SendClass
	}{
		{200, SendOK}, {201, SendOK}, {202, SendOK}, {204, SendOK},
		{400, SendBadRequest}, {401, SendAuth}, {403, SendAuth}, {404, SendNotFound}, {409, SendConflict},
		{429, SendRateLimited}, {500, SendUnavailable}, {502, SendUnavailable}, {503, SendUnavailable},
		{418, SendUnavailable}, {206, SendUnavailable}, {304, SendUnavailable},
	}
	for _, tc := range cases {
		c, tr, _ := sendSetup(t, sendJSON(tc.status, `{"error":"secret upstream words"}`))
		res, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/x", Body: []byte(`{}`)})
		if err != nil || res.Status != tc.status || res.Class != tc.class {
			t.Fatalf("%d: %+v %v", tc.status, res, err)
		}
		if n := len(tr.Requests()); n != 1 {
			t.Fatalf("%d: %d requests", tc.status, n)
		}
		if s := fmt.Sprintf("%+v", *res); strings.Contains(s, "secret") {
			t.Fatalf("free text relayed: %s", s)
		}
	}
	// A transport failure is not retried either.
	c, tr, _ := sendSetup(t, cupFixed(cupReply{err: errors.New("dial http://holyarrs.test " + cupKey2)}))
	_, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/x"})
	if e := cupKindOf(t, err); e.Kind != KindUnavailable || strings.Contains(err.Error(), "holyarrs") || strings.Contains(err.Error(), cupKey2) {
		t.Fatalf("%v", err)
	}
	if n := len(tr.Requests()); n != 1 {
		t.Fatalf("transport failure retried: %d", n)
	}
}

func TestSendParsesOnlyStableExtras(t *testing.T) {
	cases := []struct {
		body string
		want SendResult
	}{
		{`{"needs_force":true,"error":"x"}`, SendResult{NeedsForce: true}},
		{`{"needs_force":false}`, SendResult{}},
		{`{"needs_force":"true"}`, SendResult{}},
		{`{"ready":true}`, SendResult{Ready: true}},
		{`{"ready":1}`, SendResult{}},
		{`{"title_id":42}`, SendResult{TitleID: 42, HasTitleID: true}},
		{`{"title_id":0}`, SendResult{}},
		{`{"title_id":-3}`, SendResult{}},
		{`{"title_id":1.5}`, SendResult{}},
		{`{"title_id":"42"}`, SendResult{}},
		{`{"title_id":99999999999999999999}`, SendResult{}},
		{`{"title_id":9007199254740993}`, SendResult{}},
		{`{"health":"folder /mnt/secret is missing"}`, SendResult{HasHealth: true}},
		{`{"health":null}`, SendResult{}},
		{`{"reason":"user typed text"}`, SendResult{HasReason: true}},
		{`{"part":"requests"}`, SendResult{HasPart: true}},
		{`{"files":["/mnt/a.mkv"]}`, SendResult{HasFiles: true}},
		{`{"held":[1],"kept":[],"name":"x"}`, SendResult{HeldAny: true}},
		{`[1,2]`, SendResult{}},
		{`not json`, SendResult{}},
		{``, SendResult{}},
		{`{"needs_force":true} trailing`, SendResult{}},
	}
	for _, tc := range cases {
		c, _, _ := sendSetup(t, sendJSON(409, tc.body))
		res, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/x"})
		if err != nil {
			t.Fatalf("%s: %v", tc.body, err)
		}
		tc.want.Status, tc.want.Class = 409, SendConflict
		if *res != tc.want {
			t.Fatalf("%s:\n got %+v\nwant %+v", tc.body, *res, tc.want)
		}
	}
}

// The 200 answer keys of the write contracts, each reduced to a bool or an allowlisted enum.
func TestSendParsesContract200Fields(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   SendResult
	}{
		// title delete plan (actions.v2)
		{200, `{"held":[{"path":"/mnt/x"}],"kept":[]}`, SendResult{HeldAny: true}},
		{200, `{"held":[],"kept":["/mnt/y"]}`, SendResult{KeptAny: true}},
		{200, `{"held":[],"kept":[]}`, SendResult{}},
		{200, `{"held":"lots","kept":{"a":1},"files":null}`, SendResult{}},
		{200, `{"held":null,"kept":[ ]}`, SendResult{}},
		// ask (request.v2)
		{200, `{"joined":true}`, SendResult{Joined: true}},
		{200, `{"already":true}`, SendResult{Already: true}},
		{200, `{"joined":"yes","already":false}`, SendResult{}},
		{200, `{"source_off":true}`, SendResult{SourceOff: true}},
		{200, `{"source_off":"Indexer X is off"}`, SendResult{}},
		{200, `{"source_off":"true"}`, SendResult{}},
		{200, `{"source_off":1}`, SendResult{}},
		{200, `{"source_off":{}}`, SendResult{}},
		{200, `{"source_off":[true]}`, SendResult{}},
		{200, `{"source_off":false}`, SendResult{}},
		{200, `{"source_off":null}`, SendResult{}},
		// downloads remove / pause / resume / keep (actions.v2)
		{200, `{"state":"cleaned","name":"Dune"}`, SendResult{State: SendStateCleaned}},
		{200, `{"state":"Cleaned"}`, SendResult{}},
		{200, `{"state":"free text from upstream"}`, SendResult{}},
		{200, `{"state":"clean\u0065d"}`, SendResult{State: SendStateCleaned}},
		{200, `{"state":true}`, SendResult{}},
		{200, `{"ok":true}`, SendResult{OK: true}},
		{200, `{"ok":"true"}`, SendResult{}},
		{200, `{"action":"stop","note":"x"}`, SendResult{Action: SendActionStop}},
		{202, `{"action":"search"}`, SendResult{Action: SendActionSearch}},
		{200, `{"action":"delete everything"}`, SendResult{}},
		// follow (actions.v2)
		{200, `{"following":true}`, SendResult{Following: true, HasFollowing: true}},
		{200, `{"following":false}`, SendResult{HasFollowing: true}},
		{200, `{"following":"no"}`, SendResult{}},
		// release pick Choice (releases.v2)
		{200, `{"sending":true}`, SendResult{Sending: true}},
		{200, `{"not_sent":"Downloader said: disk full"}`, SendResult{HasNotSent: true}},
		{200, `{"not_sent":null,"sending":1}`, SendResult{}},
	}
	for _, tc := range cases {
		c, _, _ := sendSetup(t, sendJSON(tc.status, tc.body))
		res, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/x"})
		if err != nil {
			t.Fatalf("%s: %v", tc.body, err)
		}
		tc.want.Status, tc.want.Class = tc.status, SendOK
		if *res != tc.want {
			t.Fatalf("%s:\n got %+v\nwant %+v", tc.body, *res, tc.want)
		}
		if s := fmt.Sprintf("%+v", *res); strings.Contains(s, "mnt") || strings.Contains(s, "free text") ||
			strings.Contains(s, "Indexer") || strings.Contains(s, "disk full") || strings.Contains(s, "everything") {
			t.Fatalf("free text relayed: %s", s)
		}
	}
}

func TestSendReplyCap(t *testing.T) {
	big := `{"part":"x","pad":"` + strings.Repeat("a", SendReplyCap) + `"}`
	at := `{"part":"x","pad":"` + strings.Repeat("a", SendReplyCap-len(`{"part":"x","pad":""}`)) + `"}`
	if len(at) != SendReplyCap {
		t.Fatalf("fixture %d", len(at))
	}
	for name, reply := range map[string]cupReply{
		"declared": {status: 409, body: []byte(big)},
		"unknown":  {status: 409, body: []byte(big), length: -1},
		"lying":    {status: 409, body: []byte(big), length: 10},
	} {
		c, tr, _ := sendSetup(t, cupFixed(reply))
		_, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/x"})
		if e := cupKindOf(t, err); e.Kind != KindUnavailable {
			t.Fatalf("%s: %v", name, err)
		}
		if !tr.allClosed() {
			t.Fatalf("%s: body left open", name)
		}
	}
	for name, length := range map[string]int64{"declared": 0, "unknown": -1} {
		c, _, _ := sendSetup(t, cupFixed(cupReply{status: 409, body: []byte(at), length: length}))
		res, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/x"})
		if err != nil || !res.HasPart {
			t.Fatalf("at cap %s: %+v %v", name, res, err)
		}
	}
	// A short body (Content-Length still owed) is not an answer.
	c, _, _ := sendSetup(t, cupFixed(cupReply{status: 409, body: []byte(`{"part":"x"}`), length: 100}))
	if _, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/x"}); cupKindOf(t, err).Kind != KindUnavailable {
		t.Fatalf("short body: %v", err)
	}
	// An encoded body is not read as JSON.
	c, _, _ = sendSetup(t, cupFixed(cupReply{status: 409, body: []byte(`{"part":"x"}`), header: http.Header{"Content-Encoding": {"gzip"}}}))
	if _, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/x"}); cupKindOf(t, err).Kind != KindUnavailable {
		t.Fatalf("encoded body: %v", err)
	}
}

func TestSendDeadline(t *testing.T) {
	c, _, rig := sendSetup(t, sendJSON(200, `{}`))
	start := time.Now()
	if _, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/x"}); err != nil {
		t.Fatal(err)
	}
	d := rig.deadlines[0]
	if d.IsZero() || d.Before(start.Add(SendTimeout-time.Second)) || d.After(time.Now().Add(SendTimeout)) {
		t.Fatalf("deadline %v from start, want %v", d.Sub(start), SendTimeout)
	}
	// A longer override is clamped to SendTimeout; a shorter one or a shorter parent wins.
	if _, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/x", Timeout: time.Hour}); err != nil {
		t.Fatal(err)
	}
	if d := rig.deadlines[1]; d.After(time.Now().Add(SendTimeout)) {
		t.Fatalf("override not clamped: %v", time.Until(d))
	}
	ctx, cancel := context.WithTimeout(cupCtx(), time.Second)
	defer cancel()
	if _, err := c.Send(ctx, sendKey(), SendRequest{Method: "POST", Path: "/x"}); err != nil {
		t.Fatal(err)
	}
	if pd, _ := ctx.Deadline(); !rig.deadlines[2].Equal(pd) {
		t.Fatalf("parent deadline not kept")
	}
}

func TestSendTimeoutWhileBlocked(t *testing.T) {
	cupNoLeak(t)
	c, _, _ := sendSetup(t, cupFixed(cupReply{block: true}))
	_, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/x", Timeout: 20 * time.Millisecond})
	if e := cupKindOf(t, err); e.Kind != KindTimeout {
		t.Fatalf("%v", err)
	}
}

// blockingBody blocks reads until closed.
type blockingBody struct {
	started chan struct{}
	once    sync.Once
	closed  chan struct{}
	cOnce   sync.Once
}

func (b *blockingBody) Read([]byte) (int, error) {
	b.once.Do(func() { close(b.started) })
	<-b.closed
	return 0, errors.New("closed")
}
func (b *blockingBody) Close() error { b.cOnce.Do(func() { close(b.closed) }); return nil }

func TestSendCancelWhileReadingClosesBody(t *testing.T) {
	cupNoLeak(t)
	body := &blockingBody{started: make(chan struct{}), closed: make(chan struct{})}
	c, _, _ := sendSetup(t, cupFixed(cupReply{status: 409, length: -1, bodyOverride: func() io.ReadCloser { return body }}))
	ctx, cancel := context.WithCancel(cupCtx())
	go func() { <-body.started; cancel() }()
	_, err := c.Send(ctx, sendKey(), SendRequest{Method: "POST", Path: "/x"})
	if !errors.Is(err, context.Canceled) || cupKindOf(t, err).Kind != KindUnavailable {
		t.Fatalf("%v", err)
	}
	select {
	case <-body.closed:
	default:
		t.Fatal("body not closed")
	}
}

func TestSendCancelledBeforeSending(t *testing.T) {
	c, tr, _ := sendSetup(t, sendJSON(200, `{}`))
	ctx, cancel := context.WithCancel(cupCtx())
	cancel()
	_, err := c.Send(ctx, sendKey(), SendRequest{Method: "POST", Path: "/x"})
	if !errors.Is(err, context.Canceled) || len(tr.Requests()) != 0 {
		t.Fatalf("%v, %d requests", err, len(tr.Requests()))
	}
	//nolint:staticcheck // a nil context is treated as Background.
	if _, err := c.Send(nil, sendKey(), SendRequest{Method: "POST", Path: "/x"}); err != nil {
		t.Fatalf("nil ctx: %v", err)
	}
}

func TestSendPanicIsAnOutage(t *testing.T) {
	c, _, _ := sendSetup(t, cupFixed(cupReply{panicValue: "boom " + cupKey2}))
	_, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/x"})
	if e := cupKindOf(t, err); e.Kind != KindUnavailable || strings.Contains(err.Error(), cupKey2) {
		t.Fatalf("%v", err)
	}
	c2, _, _ := sendSetup(t, sendJSON(200, `{}`))
	_, err = c2.Send(cupCtx(), NewWriteKey(func() string { panic("key") }), SendRequest{Method: "POST", Path: "/x"})
	if e := cupKindOf(t, err); e.Kind != KindUnavailable {
		t.Fatalf("%v", err)
	}
}
