package catalog

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/idmap"
)

const (
	reqTarget   = "/tv/v2/request/movie:438631"
	reqLookup   = "/api/v1/titles/lookup?term=tmdb:438631"
	reqFolders  = "/api/v1/library-folders"
	reqRules    = "/api/v1/pick-rules"
	reqDefaults = "/api/v1/settings/title-defaults"
)

func (r *rig) scriptRequest() {
	r.up.set(reqLookup, reply{status: 200, body: `{"movies":[{"name":"X","ids":{"tmdb":"438631"},"never_add":false}]}`})
	r.up.set(reqFolders, reply{status: 200, body: `{"library_folders":[{"id":1,"path":"/data/movies","kind":"movie",` +
		`"label":"Movies","health":"ok","default_pick_rules_id":11}]}`})
	r.up.set(reqRules, reply{status: 200, body: `{"pick_rules":[{"id":11,"name":"Movies 4K","kinds":["movie"]}]}`})
	r.up.set(reqDefaults, reply{status: 200, body: `{"movie":{"library_folder_id":0,"pick_rules_id":0},"show":{}}`})
}

// Writes off: the panel route looks absent, before any upstream call.
func TestRequestPanelWritesOff(t *testing.T) {
	r := newRig(t)
	r.scriptRequest()
	r.wantStatus(reqTarget, 404)
	if r.up.total() != 0 {
		t.Fatalf("calls with writes off: %v", r.up.callList())
	}
}

// Writes on: the panel, with op- values that resolve in the catalog's id map under kind/row only.
func TestRequestPanelAnswer(t *testing.T) {
	r := newWriteRig(t, everything)
	r.scriptRequest()
	a := r.wantStatus(reqTarget, 200)
	var p struct {
		Mode string `json:"mode"`
		Rows []struct {
			ID       string `json:"id"`
			Selected string `json:"selected"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(a.Body, &p); err != nil || p.Mode != "add" || len(p.Rows) != 2 {
		t.Fatalf("%v %s", err, a.Body)
	}
	ids := r.cat.IDs()
	tg, err := ids.Resolve(p.Rows[0].Selected, idmap.Option, "movie/folder")
	if err != nil || tg.ID != 1 {
		t.Fatalf("folder handle: %v %+v", err, tg)
	}
	if _, err := ids.Resolve(p.Rows[0].Selected, idmap.Option, "movie/rules"); err != idmap.ErrGone {
		t.Fatalf("folder handle accepted on the rules row: %v", err)
	}
	if _, err := ids.Resolve(p.Rows[0].Selected, idmap.Option, "show/folder"); err != idmap.ErrGone {
		t.Fatalf("movie folder handle accepted for a show: %v", err)
	}
	if tg, err := ids.Resolve(p.Rows[1].Selected, idmap.Option, "movie/rules"); err != nil || tg.ID != 11 {
		t.Fatalf("rules handle: %v %+v", err, tg)
	}
	if strings.Contains(string(a.Body), "/data") {
		t.Fatalf("path leak: %s", a.Body)
	}
}

func TestRequestPanelUpstreamFailures(t *testing.T) {
	r := newWriteRig(t, everything)
	r.scriptRequest()
	r.up.set(reqLookup, reply{status: 200, body: `{"movies":[]}`})
	r.wantStatus(reqTarget, 404)
	r.clk.Advance(time.Minute)
	r.up.set(reqLookup, reply{status: 502})
	r.wantStatus(reqTarget, 503)
	r.clk.Advance(time.Minute)
	r.scriptRequest()
	r.up.set(reqRules, reply{status: 500})
	r.wantStatus(reqTarget, 503)
}

// The parts are kept fresh briefly, so a TV reopening the panel does not refetch; never stale.
func TestRequestPanelCache(t *testing.T) {
	r := newWriteRig(t, everything)
	r.scriptRequest()
	r.wantStatus(reqTarget, 200)
	r.wantStatus(reqTarget, 200)
	if n := r.up.count(reqLookup); n != 1 {
		t.Fatalf("lookup calls %d while fresh", n)
	}
	r.clk.Advance(requestFresh)
	r.up.set(reqLookup, reply{status: 503})
	r.wantStatus(reqTarget, 503) // no stale copy
}
