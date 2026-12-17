package upstream

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func cupKindOf(t *testing.T, err error) *Error {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("want *Error, got %T %v", err, err)
	}
	return e
}

// Port of test_images header assertion and fetch(): GET, exact header set, no body.
func TestRequestShape(t *testing.T) {
	tr := &cupTransport{reply: cupFixed(cupJSONReply(`{"items":[]}`))}
	c := cupClient(t, "http://holyarrs.test:8080", tr, nil)
	body, err := c.JSON(cupCtx(), "/api/v1/discover?row=trending")
	if err != nil || string(body) != `{"items":[]}` {
		t.Fatalf("body %q err %v", body, err)
	}
	reqs := tr.Requests()
	if len(reqs) != 1 {
		t.Fatalf("%d requests", len(reqs))
	}
	r := reqs[0]
	if r.Method != "GET" {
		t.Fatalf("method %s", r.Method)
	}
	if r.URL.Scheme != "http" || r.URL.Host != "holyarrs.test:8080" || r.Host != "holyarrs.test:8080" {
		t.Fatalf("target %v host %q", r.URL, r.Host)
	}
	if got := r.URL.RequestURI(); got != "/api/v1/discover?row=trending" {
		t.Fatalf("request uri %q", got)
	}
	if r.Body != nil && r.Body != http.NoBody {
		t.Fatal("GET must carry no body")
	}
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		t.Fatal("GET must carry no length framing")
	}
	want := map[string]string{"X-Api-Key": cupKey, "Accept": "application/json", "User-Agent": UserAgent}
	if len(r.Header) != len(want) {
		t.Fatalf("headers %v", r.Header)
	}
	for k, v := range want {
		if got := r.Header.Values(k); len(got) != 1 || got[0] != v {
			t.Fatalf("%s = %v", k, got)
		}
	}
}

func TestImageRequestAcceptsTheImageTypes(t *testing.T) {
	tr := &cupTransport{reply: cupFixed(cupReply{body: []byte("png"), header: http.Header{"Content-Type": {"IMAGE/PNG; x=1"}}})}
	c := cupClient(t, "http://h.test", tr, nil)
	resp, err := c.Image(cupCtx(), "/api/v1/artwork/x.png")
	if err != nil || resp.MediaType != "image/png" || string(resp.Body) != "png" {
		t.Fatalf("%+v %v", resp, err)
	}
	if got := tr.Requests()[0].Header.Get("Accept"); got != "image/jpeg, image/png, image/webp" {
		t.Fatalf("accept %q", got)
	}
}

// Port of test_failures.test_statuses_are_normalized_without_the_body.
func TestStatusClassification(t *testing.T) {
	cases := []struct {
		status int
		kind   Kind
	}{
		{401, KindAuth}, {403, KindAuth}, {404, KindNotFound}, {429, KindRateLimited},
		{500, KindUnavailable}, {502, KindUnavailable}, {503, KindUnavailable}, {400, KindUnavailable},
		{201, KindUnavailable}, {204, KindUnavailable}, {206, KindUnavailable},
		{301, KindUnavailable}, {302, KindUnavailable}, {307, KindUnavailable}, {308, KindUnavailable},
	}
	for _, tc := range cases {
		secret := cupReply{status: tc.status, body: []byte("SENTINELBODY " + cupKey),
			header: http.Header{"X-Evil": {"evil"}, "Location": {"http://evil.test/x"}}}
		tr := &cupTransport{reply: cupFixed(secret)}
		c := cupClient(t, "http://h.test", tr, nil)
		_, err := c.JSON(cupCtx(), "/p")
		e := cupKindOf(t, err)
		if e.Kind != tc.kind || e.Status != tc.status {
			t.Fatalf("status %d -> %+v", tc.status, e)
		}
		for _, leak := range []string{"SENTINEL", "hak_", "evil", "/p"} {
			for _, s := range []string{err.Error(), fmt.Sprintf("%v|%+v|%#v|%s|%q", err, err, err, err, err)} {
				if strings.Contains(s, leak) {
					t.Fatalf("status %d error %q leaks %q", tc.status, s, leak)
				}
			}
		}
		if reads := tr.bodies[0].reads; reads != 0 {
			t.Fatalf("status %d: the error body was read %d times", tc.status, reads)
		}
		if !tr.allClosed() {
			t.Fatalf("status %d: body not closed", tc.status)
		}
	}
}

// Port of test_redirects_are_not_followed: exactly one request, no Location chase.
func TestRedirectsAreNotFollowed(t *testing.T) {
	for _, status := range []int{301, 302, 303, 307, 308} {
		tr := &cupTransport{reply: cupFixed(cupReply{status: status, header: http.Header{"Location": {"http://holyarrs.test/evil"}}})}
		c := cupClient(t, "http://holyarrs.test", tr, nil)
		_, err := c.JSON(cupCtx(), "/api/v1/x")
		if e := cupKindOf(t, err); e.Kind != KindUnavailable || e.Status != status {
			t.Fatalf("%d -> %+v", status, e)
		}
		if n := len(tr.Requests()); n != 1 {
			t.Fatalf("%d: %d requests", status, n)
		}
	}
}

// Port of test_no_key_means_no_upstream_call, plus key shape validation.
func TestNoUsableKeyMeansNoCall(t *testing.T) {
	for _, key := range []string{"", "   ", "nope", cupKey + "x", cupKey[:len(cupKey)-1], "hak_" + strings.Repeat("A", 42) + "\r\nX: y",
		cupKey + "\n", " " + cupKey, strings.Replace(cupKey, "A", "é", 1), "hak_" + strings.Repeat("A", 42) + "="} {
		tr := &cupTransport{reply: cupFixed(cupJSONReply("{}"))}
		k := key
		c := cupClient(t, "http://h.test", tr, func() string { return k })
		_, err := c.JSON(cupCtx(), "/p")
		if e := cupKindOf(t, err); e.Kind != KindUnavailable {
			t.Fatalf("key %q -> %+v", key, e)
		}
		if len(tr.Requests()) != 0 {
			t.Fatalf("key %q reached the transport", key)
		}
	}
}

func TestNilAndPanickingKeyFuncMeanNoCall(t *testing.T) {
	tr := &cupTransport{reply: cupFixed(cupJSONReply("{}"))}
	c, err := New(Config{BaseURL: "http://h.test", Transport: tr})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.JSON(cupCtx(), "/p"); cupKindOf(t, err).Kind != KindUnavailable {
		t.Fatal("nil key func")
	}
	c = cupClient(t, "http://h.test", tr, func() string { panic("SENTINEL " + cupKey) })
	_, err = c.JSON(cupCtx(), "/p")
	if cupKindOf(t, err).Kind != KindUnavailable || strings.Contains(err.Error(), "SENTINEL") {
		t.Fatalf("panicking key func: %v", err)
	}
	if len(tr.Requests()) != 0 {
		t.Fatal("transport reached")
	}
}

// Auth rotation: the key is read for every call and sent exactly as read.
func TestKeyRotationIsReadPerCall(t *testing.T) {
	tr := &cupTransport{reply: cupFixed(cupJSONReply("{}"))}
	key := cupKey
	c := cupClient(t, "http://h.test", tr, func() string { return key })
	for _, k := range []string{cupKey, cupKey2, cupKey} {
		key = k
		if _, err := c.JSON(cupCtx(), "/p"); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	for _, r := range tr.Requests() {
		got = append(got, r.Header.Get("X-Api-Key"))
	}
	if strings.Join(got, ",") != strings.Join([]string{cupKey, cupKey2, cupKey}, ",") {
		t.Fatalf("keys sent: %v", got)
	}
}

// A key the file reader would trim is the caller's job; a key with surrounding
// whitespace is rejected here rather than silently changed.
func TestKeyIsNeverRewritten(t *testing.T) {
	tr := &cupTransport{reply: cupFixed(cupJSONReply("{}"))}
	c := cupClient(t, "http://h.test", tr, func() string { return cupKey + " " })
	if _, err := c.JSON(cupCtx(), "/p"); err == nil {
		t.Fatal("whitespace around a key must be refused")
	}
}

func TestOnlyTheClientSetsCredentialHeaders(t *testing.T) {
	tr := &cupTransport{reply: cupFixed(cupJSONReply("{}"))}
	c := cupClient(t, "http://h.test", tr, nil)
	if _, err := c.JSON(cupCtx(), "/p"); err != nil {
		t.Fatal(err)
	}
	h := tr.Requests()[0].Header
	for _, banned := range []string{"Authorization", "Cookie", "Proxy-Authorization", "Referer", "Origin", "Content-Length"} {
		if h.Get(banned) != "" {
			t.Fatalf("%s present", banned)
		}
	}
}

var _ = io.EOF
