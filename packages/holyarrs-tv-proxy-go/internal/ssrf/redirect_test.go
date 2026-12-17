package ssrf

import (
	"errors"
	"strings"
	"testing"
)

func mustVideo(t testing.TB, s string) Video {
	t.Helper()
	v, ok := ParseVideoURL(s)
	if !ok {
		t.Fatalf("%q refused", s)
	}
	return v
}

func TestRedirectFollowed(t *testing.T) {
	base := mustVideo(t, "https://b.googlevideo.com/a/b/c?ip=2600::9&x=1")
	cases := []struct {
		location, host, target string
		family                 int
	}{
		{"/next", "b.googlevideo.com", "/next", 0},
		{"next", "b.googlevideo.com", "/a/b/next", 0},
		{"../next", "b.googlevideo.com", "/a/next", 0},
		{"../../../../x", "b.googlevideo.com", "/x", 0},
		{"?q=1", "b.googlevideo.com", "/a/b/c?q=1", 0},
		{"#f", "b.googlevideo.com", "/a/b/c?ip=2600::9&x=1", 6},
		{"/c?ip=203.0.113.9", "b.googlevideo.com", "/c?ip=203.0.113.9", 4},
		{"//c.googlevideo.com/x", "c.googlevideo.com", "/x", 0},
		{"https://C.GoogleVideo.com:443/x#f", "c.googlevideo.com", "/x", 0},
		{"///x", "b.googlevideo.com", "/x", 0},
	}
	for _, c := range cases {
		got, err := base.Redirect(c.location)
		if err != nil {
			t.Errorf("%q: %v", c.location, err)
			continue
		}
		if got.Host != c.host || got.Target != c.target || got.Family != c.family {
			t.Errorf("%q = %+v, want %s %s %d", c.location, got, c.host, c.target, c.family)
		}
	}
}

func TestRedirectRefused(t *testing.T) {
	base := mustVideo(t, "https://b.googlevideo.com/a/b/c")
	for _, location := range []string{
		"", "http://b.googlevideo.com/v", "https://evil.test/v", "https://googlevideo.com.evil/v",
		"https://evilgooglevideo.com/v", "https://u@b.googlevideo.com/v", "https://b.googlevideo.com:8443/v",
		"https://142.250.1.1/v", "https://[::1]/v", "//evil.test/v", "//u@b.googlevideo.com/v",
		"//b.googlevideo.com:80/v", "//142.250.1.1/", "https://evil.test\\.googlevideo.com/v",
		"https://b.googlevideo.com/a b", "/a b", "/a\tb", "/a\r\nSet-Cookie: x", "/é", "\\evil", "/\\evil",
		"https://b.googlevideo.com./v", "javascript:x", "data:text/html,x", "file:///etc/passwd", "ftp://b.googlevideo.com/",
		"https:b.googlevideo.com", "https:/x", "gopher://b.googlevideo.com/", "mailto:x@b.googlevideo.com",
		"https://evil.test#@b.googlevideo.com/", "https://evil.test?@b.googlevideo.com/",
		"https://evil.test/@b.googlevideo.com", "//evil.test#.googlevideo.com", "//evil.test?.googlevideo.com",
		"https://b.googlevideo.com@evil.test/", "//b.googlevideo.com%2f@evil.test/", "\x00", "\x7f",
	} {
		if got, err := base.Redirect(location); !errors.Is(err, ErrDestination) || got != (Video{}) {
			t.Errorf("%q = %+v, %v", location, got, err)
		}
	}
}

// A redirect that only differs in path can never change the host.
func TestRedirectKeepsHostOnRelative(t *testing.T) {
	base := mustVideo(t, "https://b.googlevideo.com/a")
	for _, location := range []string{"@evil.test", ":80", "//", "///evil.test/x", "x@evil.test", "..@x", "/x@evil.test"} {
		got, err := base.Redirect(location)
		if err == nil && got.Host != "b.googlevideo.com" {
			t.Errorf("%q moved host to %s", location, got.Host)
		}
	}
}

func TestMostRedirects(t *testing.T) {
	if MostRedirects != 3 {
		t.Fatal(MostRedirects)
	}
}

func TestRedirectResultRevalidates(t *testing.T) {
	base := mustVideo(t, "https://b.googlevideo.com/a?ip=1.2.3.4")
	long := "/" + strings.Repeat("a", 5000)
	got, err := base.Redirect(long)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ParseVideoURL("https://" + got.Host + got.Target); !ok {
		t.Error("result does not round-trip")
	}
}
