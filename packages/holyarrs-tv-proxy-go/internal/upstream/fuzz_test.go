package upstream

import (
	"net/http"
	"strings"
	"testing"
)

// Whatever the path, nothing panics, and a request that reaches the transport stays on the
// base authority, carries no fragment or userinfo and has only the three client headers.
func FuzzPathConfinement(f *testing.F) {
	for _, s := range []string{"/api/v1/x?q=1", "//evil", "/../x", "http://evil/", "@e", "/%2e%2e/", "/a b", "/x#y", "", "/\x00", "/é"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, path string) {
		tr := &cupTransport{reply: cupFixed(cupReply{body: []byte("{}"), header: http.Header{"Content-Type": {"application/json"}}})}
		c, err := New(Config{BaseURL: "http://holyarrs.test:81/pre", Key: func() string { return cupKey }, Transport: tr})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = c.JSON(cupCtx(), path)
		for _, r := range tr.Requests() {
			if r.URL.Host != "holyarrs.test:81" || r.Host != "holyarrs.test:81" || r.URL.Scheme != "http" ||
				r.URL.User != nil || r.URL.Fragment != "" || !strings.HasPrefix(r.URL.Path, "/pre/") && r.URL.Path != "/pre" {
				t.Fatalf("path %q escaped: %v", path, r.URL)
			}
			if len(r.Header) != 3 {
				t.Fatalf("headers %v", r.Header)
			}
			for _, seg := range strings.Split(r.URL.EscapedPath(), "/") {
				if l := strings.ToLower(seg); l == ".." || l == "." || l == "%2e%2e" || l == "%2e" || l == ".%2e" || l == "%2e." {
					t.Fatalf("dot segment in %q", r.URL.EscapedPath())
				}
			}
		}
	})
}

func FuzzBaseURL(f *testing.F) {
	for _, s := range []string{"http://h.test", "https://h:1", "http://u@h", "", "http://h?x", "http://[::1]:9"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, base string) {
		c, err := New(Config{BaseURL: base, Key: func() string { return cupKey }})
		if err != nil {
			if err.Error() != "upstream: not a usable http(s) base URL" {
				t.Fatalf("error text varies with the value: %v", err)
			}
			return
		}
		authority := strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(base), "http://"), "https://")
		authority, _, _ = strings.Cut(authority, "/")
		if strings.ContainsAny(base, "?# ") || strings.Contains(authority, "@") {
			t.Fatalf("accepted %q", base)
		}
		_ = c.String()
	})
}
