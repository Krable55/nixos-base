package upstream

import (
	"strings"
	"testing"
)

// Port of proxy.upstream_url: an http(s) base URL without credentials, query or fragment.
func TestBaseURLValidation(t *testing.T) {
	good := []string{"http://holyarrs.test", "https://holyarrs.test:8443", "http://127.0.0.1:8787", "http://h.test/",
		"http://h.test/prefix", "http://h.test/prefix/", "http://[::1]:80", "http://h.test:65535"}
	bad := []string{"", "ftp://h.test", "file:///etc/passwd", "h.test", "//h.test", "http://", "http:///x", "http://h.test:0",
		"http://h.test:65536", "http://u:p@h.test", "http://u@h.test", "http://h.test?x=1", "http://h.test/?", "http://h.test#f",
		"http://h.test/#", "http://h .test", "http://h.test/\x00", "http://h.test/é", "http://h.test\n", " http://h.test",
		"http://h.test/a b", "http://h.test:abc", "http://[::1", "HTTP://H.TEST:99999", "http://h.test/\\x", "javascript:alert(1)"}
	for _, u := range good {
		if _, err := New(Config{BaseURL: u, Key: func() string { return cupKey }}); err != nil {
			t.Errorf("good %q: %v", u, err)
		}
	}
	for _, u := range bad {
		if _, err := New(Config{BaseURL: u, Key: func() string { return cupKey }}); err == nil {
			t.Errorf("bad %q accepted", u)
		}
	}
}

func TestBaseURLErrorNeverEchoesTheValue(t *testing.T) {
	_, err := New(Config{BaseURL: "http://user:SENTINELPASS@h.test"})
	if err == nil || strings.Contains(err.Error(), "SENTINEL") || strings.Contains(err.Error(), "user") {
		t.Fatalf("error %v", err)
	}
}

func TestBasePathPrefixIsKeptWithoutTrailingSlash(t *testing.T) {
	for _, base := range []string{"http://h.test/pre", "http://h.test/pre/", "http://h.test/pre//"} {
		tr := &cupTransport{reply: cupFixed(cupJSONReply("{}"))}
		c := cupClient(t, base, tr, nil)
		if _, err := c.JSON(cupCtx(), "/api/v1/x?y=1"); err != nil {
			t.Fatal(err)
		}
		if got := tr.Requests()[0].URL.RequestURI(); got != "/pre/api/v1/x?y=1" {
			t.Fatalf("%q -> %q", base, got)
		}
	}
}

// Every path that could change the authority, escape the prefix or smuggle a header is
// refused before any request is made.
func TestPathsThatEscapeTheBaseAreRefused(t *testing.T) {
	bad := []string{"", "api/v1/x", "http://evil.test/x", "//evil.test/x", "@evil.test", ".evil.test", ":80/x", "/x#frag",
		"/x y", "/x\r\nX-Evil: 1", "/x\x00", "/é", "/x\\y", "/../x", "/a/../x", "/a/./x", "/a/..", "/.", "/%2e%2e/x", "/%2E%2e/x",
		"/a/%2e/x", "/a/%2E%2E", "/\x7f", "/ x", "/\t", "/%zz", "/x%"}
	for _, p := range bad {
		tr := &cupTransport{reply: cupFixed(cupJSONReply("{}"))}
		c := cupClient(t, "http://h.test/pre", tr, nil)
		_, err := c.JSON(cupCtx(), p)
		if err == nil {
			t.Errorf("path %q accepted", p)
		}
		if len(tr.Requests()) != 0 {
			t.Errorf("path %q reached the transport", p)
		}
	}
}

func TestQueryMayContainDotsAndSlashes(t *testing.T) {
	tr := &cupTransport{reply: cupFixed(cupJSONReply("{}"))}
	c := cupClient(t, "http://h.test", tr, nil)
	if _, err := c.JSON(cupCtx(), "/api/v1/titles/lookup?term=..%2F..&q=a/../b"); err != nil {
		t.Fatalf("a query is data: %v", err)
	}
	if got := tr.Requests()[0].URL.RequestURI(); got != "/api/v1/titles/lookup?term=..%2F..&q=a/../b" {
		t.Fatalf("%q", got)
	}
}

func TestEncodedSearchTermsPassUntouched(t *testing.T) {
	tr := &cupTransport{reply: cupFixed(cupJSONReply("{}"))}
	c := cupClient(t, "http://h.test", tr, nil)
	p := "/api/v1/people/search?q=%E2%82%AC%20%26%3D%23"
	if _, err := c.JSON(cupCtx(), p); err != nil {
		t.Fatal(err)
	}
	if got := tr.Requests()[0].URL.RequestURI(); got != p {
		t.Fatalf("%q != %q", got, p)
	}
}
