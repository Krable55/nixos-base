package upstream

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// Port of test_images.test_accepted_content_types.
func TestImageContentTypes(t *testing.T) {
	ok := map[string]string{"image/webp": "image/webp", "IMAGE/PNG; x=1": "image/png", "image/jpeg": "image/jpeg"}
	for sent, want := range ok {
		tr := &cupTransport{reply: cupFixed(cupReply{body: []byte("x"), header: http.Header{"Content-Type": {sent}}})}
		c := cupClient(t, "http://h.test", tr, nil)
		resp, err := c.Image(cupCtx(), "/a")
		if err != nil || resp.MediaType != want {
			t.Fatalf("%q: %+v %v", sent, resp, err)
		}
	}
	for _, sent := range []string{"image/svg+xml", "image/gif", "text/html", "application/json", "", "image/", "image", "image/png,image/jpeg", ";image/png"} {
		h := http.Header{}
		if sent != "" {
			h.Set("Content-Type", sent)
		}
		tr := &cupTransport{reply: cupFixed(cupReply{body: []byte("SENTINELBODY"), header: h})}
		c := cupClient(t, "http://h.test", tr, nil)
		_, err := c.Image(cupCtx(), "/a")
		if cupKindOf(t, err).Kind != KindUnavailable || strings.Contains(fmt.Sprint(err), "SENTINEL") {
			t.Fatalf("%q accepted or leaked: %v", sent, err)
		}
	}
}

func TestContentEncodingMustBeIdentity(t *testing.T) {
	for _, enc := range []string{"gzip", "br", "deflate", "Identity", "", "identity, gzip"} {
		h := http.Header{"Content-Type": {"image/png"}, "Content-Encoding": {enc}}
		tr := &cupTransport{reply: cupFixed(cupReply{body: []byte("x"), header: h})}
		c := cupClient(t, "http://h.test", tr, nil)
		if _, err := c.Image(cupCtx(), "/a"); err == nil {
			t.Errorf("Content-Encoding %q accepted", enc)
		}
	}
	h := http.Header{"Content-Type": {"image/png"}, "Content-Encoding": {"identity"}}
	tr := &cupTransport{reply: cupFixed(cupReply{body: []byte("x"), header: h})}
	c := cupClient(t, "http://h.test", tr, nil)
	if _, err := c.Image(cupCtx(), "/a"); err != nil {
		t.Fatalf("identity: %v", err)
	}
	// JSON gets the same rule: a compressed body is unreadable bytes, not JSON.
	h = http.Header{"Content-Encoding": {"gzip"}}
	tr = &cupTransport{reply: cupFixed(cupReply{body: []byte("{}"), header: h})}
	c = cupClient(t, "http://h.test", tr, nil)
	if _, err := c.JSON(cupCtx(), "/a"); err == nil {
		t.Fatal("gzip JSON accepted")
	}
}

// Port of media.read_manifest: exactly one Content-Type, one of the playlist types.
func TestManifestTypesNeedExactlyOneContentType(t *testing.T) {
	types := []string{"application/vnd.apple.mpegurl", "application/x-mpegurl", "audio/mpegurl"}
	run := func(h http.Header) error {
		tr := &cupTransport{reply: cupFixed(cupReply{body: []byte("#EXTM3U"), header: h})}
		c := cupClient(t, "http://h.test", tr, nil)
		_, err := c.Do(cupCtx(), Request{Path: "/m", Cap: ManifestCap, Accept: types[0], Types: types, SingleType: true})
		return err
	}
	for _, v := range types {
		if err := run(http.Header{"Content-Type": {strings.ToUpper(v) + "; charset=utf-8"}}); err != nil {
			t.Errorf("%s: %v", v, err)
		}
	}
	for name, h := range map[string]http.Header{
		"none":     {},
		"two":      {"Content-Type": {types[0], types[0]}},
		"wrong":    {"Content-Type": {"text/plain"}},
		"gzip":     {"Content-Type": {types[0]}, "Content-Encoding": {"gzip"}},
		"unparsed": {"Content-Type": {"\x00"}},
	} {
		if err := run(h); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestAcceptHeaderFollowsTheRequest(t *testing.T) {
	tr := &cupTransport{reply: cupFixed(cupJSONReply("{}"))}
	c := cupClient(t, "http://h.test", tr, nil)
	if _, err := c.Do(cupCtx(), Request{Path: "/p", Accept: "application/vnd.apple.mpegurl"}); err != nil {
		t.Fatal(err)
	}
	if got := tr.Requests()[0].Header.Get("Accept"); got != "application/vnd.apple.mpegurl" {
		t.Fatalf("%q", got)
	}
	// An Accept with a line break would split the header: refused, no call.
	tr = &cupTransport{reply: cupFixed(cupJSONReply("{}"))}
	c = cupClient(t, "http://h.test", tr, nil)
	if _, err := c.Do(cupCtx(), Request{Path: "/p", Accept: "a\r\nX-Api-Key: other"}); err == nil || len(tr.Requests()) != 0 {
		t.Fatal("header injection through Accept")
	}
}

// ---- sanitized errors and loggable values ----

func TestTransportErrorsAreSanitised(t *testing.T) {
	secrets := []string{cupKey, "SENTINELTERM", "hak_", "holyarrs.test", "dial tcp", "127.0.0.1"}
	failures := []error{
		errors.New("dial tcp 127.0.0.1:1: connect: connection refused to http://holyarrs.test/api?term=SENTINELTERM key " + cupKey),
		fmt.Errorf("wrap: %w", errors.New("X-Api-Key: "+cupKey)),
		&httpErr{"Get \"http://holyarrs.test/api/v1/people/search?q=SENTINELTERM\": EOF"},
	}
	for _, f := range failures {
		tr := &cupTransport{reply: cupFixed(cupReply{err: f})}
		c := cupClient(t, "http://holyarrs.test", tr, nil)
		_, err := c.JSON(cupCtx(), "/api/v1/people/search?q=SENTINELTERM")
		e := cupKindOf(t, err)
		if e.Kind != KindUnavailable {
			t.Fatalf("%+v", e)
		}
		shown := []string{err.Error(), fmt.Sprintf("%v %+v %#v %s %q %x", err, err, err, err, err, err), fmt.Sprintf("%v %+v %#v", e, e, *e)}
		for _, s := range shown {
			for _, secret := range secrets {
				if strings.Contains(s, secret) {
					t.Fatalf("error text %q leaks %q", s, secret)
				}
			}
		}
		if errors.Unwrap(err) != nil {
			t.Fatalf("unwrap exposes the transport error: %v", errors.Unwrap(err))
		}
	}
}

type httpErr struct{ s string }

func (e *httpErr) Error() string { return e.s }

func TestClientAndConfigAreSafeToLog(t *testing.T) {
	tr := &cupTransport{reply: cupFixed(cupJSONReply("{}"))}
	cfg := Config{BaseURL: "http://holyarrs.test:81/pre", Key: func() string { return cupKey }, Transport: tr}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.JSON(cupCtx(), "/api?q=SENTINELTERM"); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{fmt.Sprintf("%v", c), fmt.Sprintf("%+v", c), fmt.Sprintf("%#v", c), fmt.Sprintf("%s", c),
		fmt.Sprintf("%+v", cfg), fmt.Sprintf("%#v", cfg)} {
		for _, secret := range []string{cupKey, "hak_", "SENTINELTERM"} {
			if strings.Contains(s, secret) {
				t.Fatalf("%q leaks %q", s, secret)
			}
		}
	}
}

// ---- panic containment and body hygiene ----

func TestTransportPanicIsContained(t *testing.T) {
	tr := &cupTransport{reply: cupFixed(cupReply{panicValue: "SENTINEL " + cupKey})}
	c := cupClient(t, "http://h.test", tr, nil)
	_, err := c.JSON(cupCtx(), "/p")
	if e := cupKindOf(t, err); e.Kind != KindUnavailable {
		t.Fatalf("%+v", e)
	}
	if strings.Contains(fmt.Sprintf("%v %#v", err, err), "SENTINEL") {
		t.Fatal("panic value leaked")
	}
}

// Port of test_every_upstream_response_is_closed.
func TestEveryResponseIsClosed(t *testing.T) {
	replies := []cupReply{
		{status: 500}, {status: 302}, {status: 401, body: []byte("x")},
		{body: []byte("{}"), length: -1},
		{body: []byte("too long"), length: -1},
		{body: []byte("too long")},
		{body: []byte("{}"), header: http.Header{"Content-Encoding": {"gzip"}}},
		{body: []byte("{}"), length: 500},
	}
	for i, r := range replies {
		tr := &cupTransport{reply: cupFixed(r)}
		c := cupClient(t, "http://h.test", tr, nil)
		_, _ = c.Do(cupCtx(), Request{Path: "/p", Cap: 4})
		if len(tr.bodies) != 1 || !tr.allClosed() {
			t.Fatalf("reply %d left a body open", i)
		}
	}
}
