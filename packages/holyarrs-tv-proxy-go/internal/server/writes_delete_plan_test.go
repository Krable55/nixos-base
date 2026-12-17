package server

import (
	"fmt"
	"strings"
	"testing"
)

// showPlan is upstream's RemovePlan for a show of n episodes: every held file with its full path,
// holding path, reason and episodes (library/delete.go), far over the 16 KiB write reply cap.
func showPlan(n int, extra string) string {
	files := make([]string, n)
	for i := range files {
		files[i] = fmt.Sprintf(`{"file_id":%d,"library_folder_id":2,"origin":"imported","protected":false,`+
			`"path":"/data/media/tv/Some Long Show Name (2019)/Season %02d/Some Long Show Name - S%02dE%03d [WEBDL-1080p].mkv",`+
			`"to":"/data/media/.holding/2026-12-06/S%02dE%03d.mkv","why":"imported by HolyArrs","episodes":["S%02dE%03d"]}`,
			i, i/100, i/100, i%100, i/100, i%100, i/100, i%100)
	}
	return `{"title_id":9,"name":"Some Long Show Name","scope":"title","applied":true,"held":[` +
		strings.Join(files, ",") + `],"kept":[],"protected":[],"active_downloads":0` + extra + `}`
}

// Review H1: a 1000-episode delete that succeeds is a success (files held), drops the title's
// cached reads and relays no path or text; the same plan on a 409 is conflict (or feature_off with
// part); a plan reply over the plan cap is upstream_unavailable. One upstream delete each.
func TestTitleDeleteLargePlan(t *testing.T) {
	w := newWriteRig(t)
	w.up.set(showLookup, answer{status: 200, body: `{"shows":[{"ids":{"tmdb":"90228"},"title_id":9}]}`})
	w.up.set("/api/v1/metadata/show/90228/follow", answer{status: 200, body: `{"following":true}`})
	del := "POST /api/v1/titles/9/delete"
	delBody := `{"apply":true,"delete_files":true,"never_add":false,"acknowledge_protection":false}`
	plan := showPlan(1000, "")
	if len(plan) < 256*1024 {
		t.Fatalf("fixture only %d bytes", len(plan))
	}

	w.clk.advance(11e9)
	w.titleActions(t, "show:90228") // caches the lookup
	n := w.up.count(showLookup)
	w.up.set(del, answer{status: 200, body: plan})
	mark := len(w.up.sent())
	got := w.writeNow("/tv/v2/title/delete", `{"title":"show:90228"}`)
	st := wantState(t, got)
	if st["title"] != "show:90228" || st["files"] != "held" || st["mark"] != "none" {
		t.Fatalf("state %v", st)
	}
	w.wantSent(t, mark, sentCall{"POST", "/api/v1/titles/9/delete", delBody})
	noLeak(t, got.body, "/data", "Some Long", "imported by", "S01E")
	w.up.set(showLookup, answer{status: 200, body: `{"shows":[{"ids":{"tmdb":"90228"}}]}`})
	if v := w.titleActions(t, "show:90228"); v.InLibrary || w.up.count(showLookup) != n+1 {
		t.Fatalf("lookup not dropped after the delete: %+v (%d lookups, had %d)", v, w.up.count(showLookup), n)
	}

	w.up.set(showLookup, answer{status: 200, body: `{"shows":[{"ids":{"tmdb":"90228"},"title_id":9}]}`})
	for _, x := range []struct {
		answer answer
		code   string
	}{
		{answer{status: 409, body: plan}, "conflict"},
		{answer{status: 409, body: showPlan(1000, `,"part":"library"`)}, "feature_off"},
		{answer{status: 200, body: `{"held":[1],"pad":"` + strings.Repeat("a", 5<<20) + `"}`}, "upstream_unavailable"},
	} {
		w.up.set(del, x.answer)
		mark := len(w.up.sent())
		got := w.write("/tv/v2/title/delete", `{"title":"show:90228"}`)
		wantCode(t, got, x.code)
		w.wantSent(t, mark, sentCall{"POST", "/api/v1/titles/9/delete", delBody})
		noLeak(t, got.body, "/data", "Some Long", "imported by")
	}
}

// Review M4: the unauthenticated title-actions read is limited like the title page; a burst over
// many titles is refused with the title limit's 429, and upstream sees at most the bucket.
func TestTitleActionsBurstLimited(t *testing.T) {
	w := newWriteRig(t)
	statuses := map[int]int{}
	var refused []byte
	for n := 1; n <= 40; n++ { // under the rig's 64 connections: each get keeps its socket
		w.up.set(fmt.Sprintf("/api/v1/titles/lookup?term=tmdb:%d", n),
			answer{status: 200, body: fmt.Sprintf(`{"movies":[{"ids":{"tmdb":"%d"}}]}`, n)})
		got := w.get(fmt.Sprintf("/tv/v2/title-actions/movie:%d", n), "Origin: null")
		statuses[got.status]++
		if got.status == 429 {
			refused = got.body
		}
	}
	if statuses[429] == 0 || statuses[200] > 24 || w.up.total() > 48 {
		t.Fatalf("burst: %v, %d upstream calls", statuses, w.up.total())
	}
	if !sameJSON(refused, []byte(errorBody("rate_limited", "Too many titles. Try again shortly.", true))) {
		t.Fatalf("429 body %s", refused)
	}
}
