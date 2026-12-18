package server

import (
	"strings"
	"testing"
)

var libraryID = strings.Repeat("0123456789abcdef", 2)

// With no media server configured, a Library target is a plain 404 as it was before one could be: no
// 500, no log line and no upstream call.
func TestLibraryIsNotFoundWithoutAMediaServer(t *testing.T) {
	r := newRig(t)
	if r.cfg.MediaServer != nil {
		t.Fatal("the rig has a media server")
	}
	for _, target := range []string{"/tv/v2/library?type=movies", "/tv/v2/library/item/" + libraryID, "/img/l/w342/" + libraryID + "/a1"} {
		wantError(t, r.get(target), 404, general)
	}
	if lines := r.log.all(); len(lines) != 0 {
		t.Errorf("logged %q", lines)
	}
	if n := r.up.total(); n != 0 {
		t.Errorf("%d upstream calls", n)
	}
}

// Library artwork stays unwired until U8: 404 even with the gate open, and no call of either kind.
func TestLibraryArtworkIsNotFoundUntilWired(t *testing.T) {
	r, media := newLibraryRig(t)
	media.open(t)
	before := media.calls.Load()
	wantError(t, r.get("/img/l/w342/"+libraryID+"/a1"), 404, general)
	if n := media.calls.Load() - before; n != 0 || r.up.total() != 0 {
		t.Errorf("%d media and %d HolyArrs calls", n, r.up.total())
	}
}
