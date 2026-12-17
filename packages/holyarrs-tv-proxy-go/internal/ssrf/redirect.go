package ssrf

import (
	"errors"
	"strings"
)

// MostRedirects is how many redirects a caller may follow.
const MostRedirects = 3

// ErrDestination is the fixed reason for a URL or Location that may not be used.
var ErrDestination = errors.New("destination")

// Redirect resolves a Location header received from v and validates the
// result like ParseVideoURL. The raw Location is checked before any joining,
// so tidying cannot hide what validation must see. Forms with a scheme other
// than "https://" are refused, including "https:path" (the Python oracle
// resolves it; this package fails closed).
func (v Video) Redirect(location string) (Video, error) {
	if location == "" || !printable(location) {
		return Video{}, ErrDestination
	}
	if hasScheme(location) {
		if len(location) < len("https://") || !strings.EqualFold(location[:len("https://")], "https://") {
			return Video{}, ErrDestination
		}
		return v.network(location[len("https:"):])
	}
	if strings.HasPrefix(location, "//") {
		return v.network(location)
	}
	return v.relative(location)
}

// network handles "//authority/path?query#fragment". An empty authority
// ("///x") is a path on the current host, as urlsplit reads it.
func (v Video) network(rest string) (Video, error) {
	authority, path, query := split(rest[2:])
	if authority == "" {
		return v.relative(rest[2:])
	}
	authority = strings.ToLower(authority)
	if len(authority) > maxHost+len(":443") || !videoHost.MatchString(authority) {
		return Video{}, ErrDestination
	}
	host := strings.TrimSuffix(authority, ":443")
	if len(host) > maxHost {
		return Video{}, ErrDestination
	}
	path, params := splitParams(path)
	return build(host, path+joinParams(params), query), nil
}

// relative resolves a reference with no authority against v, as Python's
// urljoin does for a base with the same scheme.
func (v Video) relative(ref string) (Video, error) {
	_, path, query := splitRef(ref)
	path, params := splitParams(path)
	bpath, bparams := splitParams(v.path)
	if path == "" && params == "" {
		if query == "" {
			query = v.query
		}
		return build(v.Host, bpath+joinParams(bparams), query), nil
	}
	var segments []string
	baseParts := strings.Split(bpath, "/")
	if baseParts[len(baseParts)-1] != "" {
		baseParts = baseParts[:len(baseParts)-1]
	}
	if strings.HasPrefix(path, "/") {
		segments = strings.Split(path, "/")
	} else {
		segments = append(baseParts, strings.Split(path, "/")...)
		if len(segments) > 2 {
			kept := segments[:1]
			for _, s := range segments[1 : len(segments)-1] {
				if s != "" {
					kept = append(kept, s)
				}
			}
			segments = append(kept, segments[len(segments)-1])
		}
	}
	resolved := make([]string, 0, len(segments))
	for _, s := range segments {
		switch s {
		case "..":
			if len(resolved) > 0 {
				resolved = resolved[:len(resolved)-1]
			}
		case ".":
		default:
			resolved = append(resolved, s)
		}
	}
	if last := segments[len(segments)-1]; last == "." || last == ".." {
		resolved = append(resolved, "")
	}
	joined := strings.Join(resolved, "/")
	if joined == "" {
		joined = "/"
	}
	if joined[0] != '/' {
		joined = "/" + joined
	}
	return build(v.Host, joined+joinParams(params), query), nil
}

// splitRef cuts a reference into (unused authority, path, query), dropping the fragment.
func splitRef(ref string) (string, string, string) {
	if i := strings.IndexByte(ref, '#'); i >= 0 {
		ref = ref[:i]
	}
	query := ""
	if i := strings.IndexByte(ref, '?'); i >= 0 {
		ref, query = ref[:i], ref[i+1:]
	}
	return "", ref, query
}

// splitParams is urllib's _splitparams: ";params" of the last path segment.
func splitParams(path string) (string, string) {
	var i int
	if slash := strings.LastIndexByte(path, '/'); slash >= 0 {
		j := strings.IndexByte(path[slash:], ';')
		if j < 0 {
			return path, ""
		}
		i = slash + j
	} else if i = strings.IndexByte(path, ';'); i < 0 {
		return path, ""
	}
	return path[:i], path[i+1:]
}

func joinParams(params string) string {
	if params == "" {
		return ""
	}
	return ";" + params
}

// hasScheme reports whether ref starts with a URL scheme as urlsplit reads
// one: ALPHA *(ALPHA / DIGIT / "+" / "-" / ".") before the first ":".
func hasScheme(ref string) bool {
	i := strings.IndexByte(ref, ':')
	if i <= 0 || !isAlpha(ref[0]) {
		return false
	}
	for j := 0; j < i; j++ {
		c := ref[j]
		if !isAlpha(c) && !(c >= '0' && c <= '9') && c != '+' && c != '-' && c != '.' {
			return false
		}
	}
	return true
}

func isAlpha(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
