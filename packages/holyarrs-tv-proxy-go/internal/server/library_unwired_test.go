package server

import (
	"strings"
	"testing"
)

// Until a media server can be configured (U6, U8), a Library target is a plain 404: no 500, no log
// line and no upstream call.
func TestLibraryIsNotFoundUntilWired(t *testing.T) {
	r := newRig(t)
	id := strings.Repeat("0123456789abcdef", 2)
	for _, target := range []string{"/tv/v2/library?type=movies", "/tv/v2/library/item/" + id, "/img/l/w342/" + id + "/a1"} {
		wantError(t, r.get(target), 404, general)
	}
	if lines := r.log.all(); len(lines) != 0 {
		t.Errorf("logged %q", lines)
	}
	if n := r.up.total(); n != 0 {
		t.Errorf("%d upstream calls", n)
	}
}
