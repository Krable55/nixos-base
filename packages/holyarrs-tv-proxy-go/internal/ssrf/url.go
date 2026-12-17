// Package ssrf validates the upstream video URLs the proxy may follow and the
// addresses it may connect to. It is pure: it performs no DNS lookup and opens
// no connection. Callers resolve and dial, and pass the answers back in.
package ssrf

import (
	"regexp"
	"strings"
)

// videoHost is the whole authority, lower-cased: googlevideo.com subdomains
// only; no userinfo, no other port, no IP literal, no trailing dot.
var videoHost = regexp.MustCompile(`\A(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+googlevideo\.com(?::443)?\z`)

// maxHost is the longest DNS name (stricter than the Python oracle, which has no bound).
const maxHost = 253

// Video is a validated https URL on a googlevideo.com subdomain.
type Video struct {
	// Host is the lower-cased host name without the port; it is also the TLS server name.
	Host string
	// Target is the request target: path (or "/") plus "?query" when non-empty. No fragment.
	Target string
	// Family is 4 or 6 as the URL's ip= parameter says, else 0.
	Family int

	path, query string // as written: path may be empty
}

// printable reports whether every byte is in "!".."~" and none is a backslash.
func printable(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '!' || s[i] > '~' || s[i] == '\\' {
			return false
		}
	}
	return true
}

// split cuts "//authority/path?query#fragment" after the scheme.
func split(rest string) (authority, path, query string) {
	if i := strings.IndexByte(rest, '#'); i >= 0 {
		rest = rest[:i]
	}
	if i := strings.IndexByte(rest, '?'); i >= 0 {
		rest, query = rest[:i], rest[i+1:]
	}
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		return rest[:i], rest[i:], query
	}
	return rest, "", query
}

// ParseVideoURL validates value and returns its parts. It reports false for
// anything but an https URL whose authority is exactly <labels>.googlevideo.com
// with an optional ":443".
func ParseVideoURL(value string) (Video, bool) {
	const scheme = "https://"
	if !printable(value) || len(value) < len(scheme) || !strings.EqualFold(value[:len(scheme)], scheme) {
		return Video{}, false
	}
	authority, path, query := split(value[len(scheme):])
	authority = strings.ToLower(authority)
	if len(authority) > maxHost+len(":443") || !videoHost.MatchString(authority) {
		return Video{}, false
	}
	host := strings.TrimSuffix(authority, ":443")
	if len(host) > maxHost {
		return Video{}, false
	}
	return build(host, path, query), true
}

func build(host, path, query string) Video {
	target := path
	if target == "" {
		target = "/"
	}
	if query != "" {
		target += "?" + query
	}
	return Video{Host: host, Target: target, Family: familyOf(query), path: path, query: query}
}
