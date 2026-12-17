package hls

import (
	"path"
	"regexp"
	"strings"
)

// A reference spells no scheme, query, fragment, escape, userinfo or space.
var (
	referencePattern = regexp.MustCompile(`^[A-Za-z0-9._~/-]{1,512}$`)
	tokenPattern     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	// A base is the master URL or a path this function returned, so it has the same alphabet.
	basePattern = regexp.MustCompile(`^/[A-Za-z0-9._~/-]*$`)
)

// StreamRoot is the upstream path every followed URI must stay inside.
func StreamRoot(token string) string { return "/api/v1/trailer/stream/" + token + "/" }

// Resolve is the upstream path a reference in the playlist at base names,
// inside token's stream only. token is the HolyArrs stream token,
// [A-Za-z0-9_-]{1,128}. A relative reference needs base to be an absolute
// upstream path with one leading slash and the reference alphabet (so base
// text can never put a space, escape or query into the result); an absolute
// reference ignores base.
func Resolve(base, reference, token string) (string, error) {
	if !tokenPattern.MatchString(token) || !referencePattern.MatchString(reference) ||
		strings.Contains(reference, "//") || strings.HasSuffix(reference, "/") {
		return "", refuse("reference")
	}
	joined := reference
	if !strings.HasPrefix(reference, "/") {
		if len(base) > 1024 || !basePattern.MatchString(base) || strings.HasPrefix(base, "//") {
			return "", refuse("reference")
		}
		dir := strings.TrimRight(base[:strings.LastIndexByte(base, '/')+1], "/")
		joined = dir + "/" + reference
	}
	resolved := path.Clean(joined)
	if !strings.HasPrefix(resolved, StreamRoot(token)) {
		return "", refuse("reference")
	}
	return resolved, nil
}
