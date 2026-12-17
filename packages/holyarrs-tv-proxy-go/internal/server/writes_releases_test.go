package server

import (
	"encoding/json"
	"testing"
)

const (
	movieLookup = "/api/v1/titles/lookup?term=tmdb:438631"
	showLookup  = "/api/v1/shows/lookup?term=tmdb:90228"
	movieList   = "/api/v1/titles/9/releases?limit=100"
)

// scriptReleases: movie:438631 is Library title 9 with two releases (one grouped), show:90228 is
// Library title 10, and the downloads view has a Review row with one slot.
func (r *rig) scriptReleases() {
	r.scriptActionRows()
	r.up.set(movieLookup, answer{status: 200, body: `{"movies":[{"ids":{"tmdb":"438631"},"title_id":9}]}`})
	r.up.set(showLookup, answer{status: 200, body: `{"shows":[{"ids":{"tmdb":"90228"},"title_id":10}]}`})
	r.up.set(movieList, answer{status: 200, body: `{"releases":[` +
		`{"id":31337,"name":"Example.Movie.2024.1080p-SECRETGRP","state":"judged","passed":true,"rank":1,"points":2,` +
		`"read":{"group":"SECRETGRP","resolution":1080},"reasons":[]},` +
		`{"id":31338,"name":"Example.Movie.2024.720p","state":"judged","passed":true,"rank":2,"read":{},"reasons":[]}],` +
		`"total":2,"running_job_ids":[]}`})
	r.up.set("/api/v1/titles/10/releases?slot_id=501&limit=100", answer{status: 200, body: `{"releases":[` +
		`{"id":41,"name":"Night.Shift.Nine.S01E02-OTHERGRP","state":"judged","passed":true,"rank":1,` +
		`"read":{"group":"OTHERGRP"},"reasons":[]}],"total":1,"running_job_ids":[]}`})
}

type listed struct {
	ID       string   `json:"id"`
	GroupKey string   `json:"group_key"`
	Actions  []string `json:"actions"`
}

// releaseCards reads the release list of scope.
func (w *writeRig) releaseCards(t *testing.T, scope string) []listed {
	t.Helper()
	got := w.get("/tv/v2/releases/"+scope, "Origin: null")
	if got.status != 200 {
		t.Fatalf("releases %s: %d %s", scope, got.status, got.body)
	}
	var v struct {
		Releases []listed `json:"releases"`
	}
	if err := json.Unmarshal(got.body, &v); err != nil {
		t.Fatal(err)
	}
	return v.Releases
}

// releases.v2 POST /tv/v2/releases/search: a list-only search (choose:false) for the scope's
// Library title, with the scope's season or slot; 202 answers building.
func TestReleaseSearchWrite(t *testing.T) {
	w := newWriteRig(t)
	w.scriptReleases()
	ids, _ := w.rowIDs(t)
	review := ids["Night Shift Nine"]
	for _, path := range []string{"/api/v1/titles/9/search", "/api/v1/titles/10/search"} {
		w.up.set("POST "+path, answer{status: 202, body: `{"job_id":5}`})
	}
	rows := []struct {
		scope string
		call  sentCall
	}{
		{"movie:438631", sentCall{"POST", "/api/v1/titles/9/search", `{"choose":false}`}},
		{"show:90228/season/0", sentCall{"POST", "/api/v1/titles/10/search", `{"choose":false,"season":0}`}},
		{"show:90228/season/3", sentCall{"POST", "/api/v1/titles/10/search", `{"choose":false,"season":3}`}},
		{"download/" + review, sentCall{"POST", "/api/v1/titles/10/search", `{"choose":false,"slot_id":501}`}},
	}
	for _, x := range rows {
		mark := len(w.up.sent())
		st := wantState(t, w.write("/tv/v2/releases/search", `{"scope":"`+x.scope+`"}`))
		if st["scope"] != x.scope || st["building"] != true || len(st) != 2 {
			t.Fatalf("%s: state %v", x.scope, st)
		}
		w.wantSent(t, mark, x.call)
	}
	// After a search the list is read live at once.
	w.clk.advance(11e9)
	w.releaseCards(t, "movie:438631")
	before := w.up.count(movieList)
	w.releaseCards(t, "movie:438631")
	if w.up.count(movieList) != before {
		t.Fatal("list not kept fresh")
	}
	wantState(t, w.writeNow("/tv/v2/releases/search", `{"scope":"movie:438631"}`))
	w.releaseCards(t, "movie:438631")
	if w.up.count(movieList) != before+1 {
		t.Fatal("search did not drop the cached list")
	}
}

func TestReleaseSearchRefusals(t *testing.T) {
	w := newWriteRig(t)
	w.scriptReleases()
	w.up.set("/api/v1/titles/lookup?term=tmdb:5", answer{status: 200, body: `{"movies":[{"ids":{"tmdb":"5"}}]}`})
	rows := []struct{ body, code string }{
		{`{"scope":"movie:0"}`, "bad_request"},
		{`{"scope":"show:90228"}`, "bad_request"}, // no whole-show scope
		{`{"scope":"movie:438631?x"}`, "bad_request"},
		{`{"scope":"movie:438631/"}`, "bad_request"},
		{`{"scope":"download/dl-ZZZ"}`, "bad_request"},
		{`{"scope":438631}`, "bad_request"},
		{`{"scope":"show:90228/season/1/episode/2"}`, "unsupported"},
		{`{"scope":"movie:5"}`, "gone"}, // not in the Library
		{`{"scope":"download/dl-0123456789abcdef"}`, "gone"},
	}
	for _, x := range rows {
		got := w.write("/tv/v2/releases/search", x.body)
		if got.status != codeStatus[x.code] || !sameJSON(got.body, []byte(writeCodes[x.code])) {
			t.Errorf("%s: %d %s, want %s", x.body, got.status, got.body, x.code)
		}
	}
	w.denied["releases.search"] = true
	wantCode(t, w.write("/tv/v2/releases/search", `{"scope":"movie:438631"}`), "not_allowed")
	delete(w.denied, "releases.search")
	if n := len(w.up.sent()); n != 0 {
		t.Fatalf("refusals wrote upstream: %+v", w.up.sent())
	}
	maps := []struct {
		answer answer
		code   string
	}{
		{answer{status: 404, body: `{}`}, "gone"},
		{answer{status: 409, body: `{"error":"no source"}`}, "conflict"},
		{answer{status: 409, body: `{"part":"sources"}`}, "feature_off"},
		{answer{status: 400, body: `{}`}, "internal"},
		{answer{status: 403, body: `{}`}, "not_allowed"},
		{answer{status: 503, body: `{}`}, "upstream_unavailable"},
		{answer{status: 200, body: `{}`}, "upstream_unavailable"}, // only 202 proves the search
	}
	for _, x := range maps {
		w.up.set("POST /api/v1/titles/9/search", x.answer)
		wantCode(t, w.write("/tv/v2/releases/search", `{"scope":"movie:438631"}`), x.code)
	}
}

// The release-search bucket: 3, then 429, with no upstream call for the refusal; the write bucket
// is separate.
func TestReleaseSearchBucket(t *testing.T) {
	w := newWriteRig(t)
	w.scriptReleases()
	w.up.set("POST /api/v1/titles/9/search", answer{status: 202, body: `{}`})
	w.clk.advance(60e9)
	for i := 0; i < 3; i++ {
		wantState(t, w.writeNow("/tv/v2/releases/search", `{"scope":"movie:438631"}`))
	}
	wantCode(t, w.writeNow("/tv/v2/releases/search", `{"scope":"movie:438631"}`), "rate_limited")
	if n := len(w.up.sent()); n != 3 {
		t.Fatalf("%d upstream writes", n)
	}
	w.clk.advance(10e9)
	wantState(t, w.writeNow("/tv/v2/releases/search", `{"scope":"movie:438631"}`))
}

// releases.v2 Pick, Never pick this one and Block group: the rl- id resolves server-side to the
// release and the scope it was listed under; the group name never crosses.
func TestReleaseReleaseWrites(t *testing.T) {
	w := newWriteRig(t)
	w.scriptReleases()
	cards := w.releaseCards(t, "movie:438631")
	if len(cards) != 2 || cards[0].GroupKey == "" || cards[1].GroupKey != "" {
		t.Fatalf("cards %+v", cards)
	}
	grouped, plain := cards[0], cards[1]
	choose := "POST /api/v1/releases/31337/choose"
	pickRows := []struct {
		answer   answer
		delivery string
	}{
		{answer{status: 200, body: `{"id":1}`}, "sent"},
		{answer{status: 200, body: `{"sending":true}`}, "sending"},
		{answer{status: 200, body: `{"not_sent":{"reason":"Downloader said /data/x"},"warnings":["w"]}`}, "refused"},
	}
	for _, x := range pickRows {
		w.up.set(choose, x.answer)
		mark := len(w.up.sent())
		got := w.write("/tv/v2/releases/pick", `{"release":"`+grouped.ID+`"}`)
		st := wantState(t, got)
		if st["release"] != grouped.ID || st["status"] != "chosen" || st["delivery"] != x.delivery || len(st) != 3 {
			t.Fatalf("pick state %v", st)
		}
		w.wantSent(t, mark, sentCall{"POST", "/api/v1/releases/31337/choose", `{"force":false}`})
		noLeak(t, got.body, "31337", "SECRETGRP", "/data", "Downloader")
	}
	w.up.set("POST /api/v1/releases/31338/turn-down", answer{status: 200, body: `{"ok":true}`})
	mark := len(w.up.sent())
	st := wantState(t, w.write("/tv/v2/releases/never", `{"release":"`+plain.ID+`"}`))
	if st["release"] != plain.ID || st["status"] != "never" || len(st) != 2 {
		t.Fatalf("never state %v", st)
	}
	w.wantSent(t, mark, sentCall{"POST", "/api/v1/releases/31338/turn-down", ""})
	w.up.set("POST /api/v1/releases/31337/turn-down", answer{status: 200, body: `{"group":"SECRETGRP"}`})
	mark = len(w.up.sent())
	got := w.write("/tv/v2/releases/block-group", `{"release":"`+grouped.ID+`"}`)
	st = wantState(t, got)
	if st["release"] != grouped.ID || st["status"] != "blocked" || st["group_key"] != grouped.GroupKey || len(st) != 3 {
		t.Fatalf("block state %v", st)
	}
	w.wantSent(t, mark, sentCall{"POST", "/api/v1/releases/31337/turn-down", `{"block_group":true}`})
	noLeak(t, got.body, "SECRETGRP", "31337")
	// A release with no group has no Block group: refused before any call.
	mark = len(w.up.sent())
	wantCode(t, w.write("/tv/v2/releases/block-group", `{"release":"`+plain.ID+`"}`), "conflict")
	w.wantSent(t, mark)
	checkLogs(t, w.log.all(), w.tok, "SECRETGRP")
}

// A pick from a Review download's scope sends that row's one slot.
func TestReleasePickDownloadScope(t *testing.T) {
	w := newWriteRig(t)
	w.scriptReleases()
	ids, _ := w.rowIDs(t)
	cards := w.releaseCards(t, "download/"+ids["Night Shift Nine"])
	if len(cards) != 1 {
		t.Fatalf("cards %+v", cards)
	}
	w.up.set("POST /api/v1/releases/41/choose", answer{status: 200, body: `{}`})
	mark := len(w.up.sent())
	wantState(t, w.write("/tv/v2/releases/pick", `{"release":"`+cards[0].ID+`"}`))
	w.wantSent(t, mark, sentCall{"POST", "/api/v1/releases/41/choose", `{"force":false,"slot_id":501}`})
}

func TestReleaseReleaseRefusals(t *testing.T) {
	w := newWriteRig(t)
	w.scriptReleases()
	cards := w.releaseCards(t, "movie:438631")
	id := cards[0].ID
	for _, route := range []string{"/tv/v2/releases/pick", "/tv/v2/releases/never", "/tv/v2/releases/block-group"} {
		for _, x := range []struct{ body, code string }{
			{`{"release":"rl-XYZ"}`, "bad_request"},
			{`{"release":"dl-0123456789abcdef"}`, "bad_request"},
			{`{"release":true}`, "bad_request"},
			{`{"release":"rl-0123456789abcdef"}`, "gone"},
		} {
			if got := w.write(route, x.body); got.status != codeStatus[x.code] || !sameJSON(got.body, []byte(writeCodes[x.code])) {
				t.Errorf("%s %s: %d %s, want %s", route, x.body, got.status, got.body, x.code)
			}
		}
	}
	for entry, route := range map[string]string{"releases.pick": "/tv/v2/releases/pick",
		"releases.never": "/tv/v2/releases/never", "releases.block_group": "/tv/v2/releases/block-group"} {
		w.denied[entry] = true
		wantCode(t, w.write(route, `{"release":"`+id+`"}`), "not_allowed")
		delete(w.denied, entry)
	}
	if n := len(w.up.sent()); n != 0 {
		t.Fatalf("refusals wrote upstream: %+v", w.up.sent())
	}
	pick := []struct {
		answer answer
		code   string
	}{
		{answer{status: 409, body: `{"needs_force":true,"error":"x"}`}, "needs_force"},
		{answer{status: 409, body: `{"error":"slot busy"}`}, "conflict"},
		{answer{status: 404, body: `{}`}, "gone"},
		{answer{status: 400, body: `{}`}, "conflict"},
		{answer{status: 401, body: `{}`}, "not_allowed"},
		{answer{status: 500, body: `{}`}, "upstream_unavailable"},
	}
	for _, x := range pick {
		w.up.set("POST /api/v1/releases/31337/choose", x.answer)
		wantCode(t, w.write("/tv/v2/releases/pick", `{"release":"`+id+`"}`), x.code)
	}
	turnDown := []struct {
		answer answer
		code   string
	}{
		{answer{status: 404, body: `{}`}, "gone"},
		{answer{status: 400, body: `{}`}, "conflict"},
		{answer{status: 403, body: `{}`}, "not_allowed"},
		{answer{status: 502, body: `{}`}, "upstream_unavailable"},
	}
	for _, route := range []string{"/tv/v2/releases/never", "/tv/v2/releases/block-group"} {
		for _, x := range turnDown {
			w.up.set("POST /api/v1/releases/31337/turn-down", x.answer)
			wantCode(t, w.write(route, `{"release":"`+id+`"}`), x.code)
		}
	}
}
