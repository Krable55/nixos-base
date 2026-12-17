package ssrf

import "testing"

func TestParseVideoURLAccepts(t *testing.T) {
	cases := []struct {
		in, host, target string
	}{
		{"https://r1---sn-abc.googlevideo.com/videoplayback?expire=1&ip=2600::9", "r1---sn-abc.googlevideo.com", "/videoplayback?expire=1&ip=2600::9"},
		{"https://b.googlevideo.com", "b.googlevideo.com", "/"},
		{"https://b.googlevideo.com?x=1", "b.googlevideo.com", "/?x=1"},
		{"https://b.googlevideo.com:443/v", "b.googlevideo.com", "/v"},
		{"HTTPS://B.GoogleVideo.COM/v", "b.googlevideo.com", "/v"},
		{"https://a.b.c.googlevideo.com/v#frag", "a.b.c.googlevideo.com", "/v"},
		{"https://b.googlevideo.com/v?", "b.googlevideo.com", "/v"},
		{"https://b.googlevideo.com/v?a=1#x?y", "b.googlevideo.com", "/v?a=1"},
	}
	for _, c := range cases {
		v, ok := ParseVideoURL(c.in)
		if !ok {
			t.Errorf("%q refused", c.in)
			continue
		}
		if v.Host != c.host || v.Target != c.target {
			t.Errorf("%q = %q %q, want %q %q", c.in, v.Host, v.Target, c.host, c.target)
		}
	}
}

func TestParseVideoURLRefuses(t *testing.T) {
	bad := []string{
		"", "http://b.googlevideo.com/v", "https://evil.test/v", "https://googlevideo.com.evil/v",
		"https://evilgooglevideo.com/v", "https://googlevideo.com/v", "https://.googlevideo.com/v",
		"https://u@b.googlevideo.com/v", "https://u:p@b.googlevideo.com/v", "https://b.googlevideo.com:8443/v",
		"https://b.googlevideo.com:/v", "https://b.googlevideo.com:0443/v", "https://b.googlevideo.com:80/v",
		"https://142.250.1.1/v", "https://[::1]/v", "https://[::1]:443/v", "//evil.test/v", "/v",
		"https://evil.test\\.googlevideo.com/v", "https://b.googlevideo.com\\@evil.test/v",
		"https://b.googlevideo.com/a b", "https://b.googlevideo.com/\t", "https://b.googlevideo.com/\n",
		"https://b.googlevideo.com/\x7f", "https://b.googlevideo.com/é", "https://b.googlevideo.com/\x00",
		"https://b.googlevideo.com./v", "https://b.googlevideo.com.:443/v", "https://-a.googlevideo.com/v",
		"https://a-.googlevideo.com/v", "https://a_b.googlevideo.com/v", "https://a..googlevideo.com/v",
		"https://b.googlevideo.com@evil.test/v", "https://evil.test#@b.googlevideo.com/v",
		"https://evil.test?@b.googlevideo.com/v", "https://evil.test/@b.googlevideo.com/v",
		"https:/b.googlevideo.com/v", "https:b.googlevideo.com/v", "https:///b.googlevideo.com/v",
		"ftp://b.googlevideo.com/v", "javascript:https://b.googlevideo.com/", "https://b.googlevideo.com:443:443/v",
		"https://b.googlevideo.com%2f@evil.test/v", "https://b.googlevideo.com%00/v",
		"https://" + longLabel(64) + ".googlevideo.com/v",
	}
	for _, in := range bad {
		if v, ok := ParseVideoURL(in); ok {
			t.Errorf("%q accepted as %+v", in, v)
		}
	}
	if _, ok := ParseVideoURL("https://" + longLabel(63) + ".googlevideo.com/v"); !ok {
		t.Error("63-byte label refused")
	}
}

func TestParseVideoURLHostLength(t *testing.T) {
	// Stricter than Python: a DNS name is at most 253 bytes.
	host := ""
	for len(host) < 250 {
		host += "a" + "."
	}
	if _, ok := ParseVideoURL("https://" + host + "googlevideo.com/v"); ok {
		t.Error("over-long host accepted")
	}
}

func longLabel(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = 'a'
	}
	return string(b)
}
