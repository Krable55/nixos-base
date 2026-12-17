package server

import (
	"encoding/json"
	"testing"
)

// scriptAdd: movie:438631 and show:90228 are open (not in the Library), with folders and pick rules
// of both kinds and saved title defaults that set keep_up_to_date and search_on_add.
func (r *rig) scriptAdd() {
	r.up.set(movieLookup, answer{status: 200, body: `{"movies":[{"ids":{"tmdb":"438631"},"never_add":false}]}`})
	r.up.set(showLookup, answer{status: 200, body: `{"shows":[{"ids":{"tmdb":"90228"}}]}`})
	r.up.set("/api/v1/library-folders", answer{status: 200, body: `{"library_folders":[` +
		`{"id":1,"path":"/data/movies","kind":"movie","label":"Movies","health":"ok","default_pick_rules_id":11},` +
		`{"id":2,"path":"/data/movies4k","kind":"movie","label":"/secret/path","health":"ok"},` +
		`{"id":3,"path":"/data/tv","kind":"show","label":"Shows","health":"ok","default_pick_rules_id":12}]}`})
	r.up.set("/api/v1/pick-rules", answer{status: 200, body: `{"pick_rules":[{"id":11,"name":"HD","kinds":[]},` +
		`{"id":12,"name":"TV","kinds":["show"]}]}`})
	r.up.set("/api/v1/settings/title-defaults", answer{status: 200, body: `{"movie":{"keep_up_to_date":true,` +
		`"search_on_add":false},"show":{"keep_up_to_date":false,"search_on_add":true}}`})
}

type panelRow struct {
	ID      string `json:"id"`
	Choices []any  `json:"choices"`
	Sel     string `json:"selected"`
}

// panel reads the request panel of title and returns its mode and rows by id.
func (w *writeRig) panel(t *testing.T, title string) (string, map[string]panelRow) {
	t.Helper()
	got := w.get("/tv/v2/request/"+title, "Origin: null")
	if got.status != 200 {
		t.Fatalf("panel %s: %d %s", title, got.status, got.body)
	}
	var p struct {
		Mode string     `json:"mode"`
		Rows []panelRow `json:"rows"`
	}
	if err := json.Unmarshal(got.body, &p); err != nil {
		t.Fatal(err)
	}
	rows := map[string]panelRow{}
	for _, r := range p.Rows {
		rows[r.ID] = r
	}
	return p.Mode, rows
}

// choice is the value of a row's n-th choice (an op- handle).
func (r panelRow) choice(n int) string { return r.Choices[n].(map[string]any)["value"].(string) }

// request.v2 add: the body carries the chosen folder and rules as upstream ids resolved from op-
// handles, and keep_up_to_date / search_on_add exactly as the saved defaults; follow is always true.
func TestRequestAddWrites(t *testing.T) {
	w := newWriteRig(t)
	w.scriptAdd()
	mode, rows := w.panel(t, "movie:438631")
	if mode != "add" {
		t.Fatalf("mode %s", mode)
	}
	w.up.set("POST /api/v1/titles", answer{status: 201, body: `{"id":77,"title_id":77,"path":"/data/movies/x"}`})
	mark := len(w.up.sent())
	got := w.write("/tv/v2/request", `{"mode":"add","title":"movie:438631","folder":"`+rows["folder"].Sel+
		`","rules":"`+rows["rules"].Sel+`"}`)
	st := wantState(t, got)
	if st["title"] != "movie:438631" || st["mark"] != "requested" || st["via"] != "add" || len(st) != 3 {
		t.Fatalf("state %v", st)
	}
	w.wantSent(t, mark, sentCall{"POST", "/api/v1/titles", `{"id":"tmdb:438631","library_folder_id":1,` +
		`"pick_rules_id":11,"keep_up_to_date":true,"search_on_add":false,"follow":true}`})
	noLeak(t, got.body, "/data", "77")
	// The other folder of the row (its label is unsafe, so it is "Library folder 2").
	mark = len(w.up.sent())
	wantState(t, w.write("/tv/v2/request", `{"mode":"add","title":"movie:438631","folder":"`+rows["folder"].choice(1)+
		`","rules":"`+rows["rules"].Sel+`"}`))
	w.wantSent(t, mark, sentCall{"POST", "/api/v1/titles", `{"id":"tmdb:438631","library_folder_id":2,` +
		`"pick_rules_id":11,"keep_up_to_date":true,"search_on_add":false,"follow":true}`})

	mode, rows = w.panel(t, "show:90228")
	if mode != "add" {
		t.Fatalf("show mode %s", mode)
	}
	w.up.set("POST /api/v1/shows", answer{status: 201, body: `{}`})
	mark = len(w.up.sent())
	wantState(t, w.write("/tv/v2/request", `{"mode":"add","title":"show:90228","folder":"`+rows["folder"].Sel+
		`","rules":"`+rows["rules"].Sel+`","seasons":"future","new_seasons":"none","order":"absolute","details":"tvdb"}`))
	w.wantSent(t, mark, sentCall{"POST", "/api/v1/shows", `{"id":"tmdb:90228","library_folder_id":3,` +
		`"pick_rules_id":12,"keep_up_to_date":false,"search_on_add":true,"seasons":"future","new_seasons":"none",` +
		`"episode_order":"absolute","details_source":"tvdb","follow":true}`})
	checkLogs(t, w.log.all(), w.tok)
}

// request.v2 ask, when the key may only ask: movie, whole show, future seasons; a joined ask.
func TestRequestAskWrites(t *testing.T) {
	w := newWriteRig(t)
	w.denied["request.add_movie"], w.denied["request.add_show"] = true, true
	w.scriptAdd()
	if mode, _ := w.panel(t, "movie:438631"); mode != "ask" {
		t.Fatalf("mode %s", mode)
	}
	rows := []struct {
		body, via, answerBody string
		status                int
		call                  string
	}{
		{`{"mode":"ask","title":"movie:438631"}`, "ask", `{"id":5}`, 201,
			`{"id":"tmdb:438631","kind":"movie","follow":true}`},
		{`{"mode":"ask","title":"show:90228","scope":"all"}`, "ask", `{}`, 201,
			`{"id":"tmdb:90228","kind":"show","seasons":[],"follow":true}`},
		{`{"mode":"ask","title":"show:90228","scope":"future"}`, "joined", `{"joined":true}`, 200,
			`{"id":"tmdb:90228","kind":"show","future_only":true,"follow":true}`},
		{`{"mode":"ask","title":"movie:438631"}`, "joined", `{"already":true}`, 200,
			`{"id":"tmdb:438631","kind":"movie","follow":true}`},
	}
	for _, x := range rows {
		w.up.set("POST /api/v1/asks", answer{status: x.status, body: x.answerBody})
		mark := len(w.up.sent())
		st := wantState(t, w.write("/tv/v2/request", x.body))
		if st["via"] != x.via || st["mark"] != "requested" {
			t.Fatalf("%s: state %v", x.body, st)
		}
		w.wantSent(t, mark, sentCall{"POST", "/api/v1/asks", x.call})
	}
}

func TestRequestRefusals(t *testing.T) {
	w := newWriteRig(t)
	w.scriptAdd()
	_, movie := w.panel(t, "movie:438631")
	_, show := w.panel(t, "show:90228")
	f, r := movie["folder"].Sel, movie["rules"].Sel
	add := func(folder, rules string) string {
		return `{"mode":"add","title":"movie:438631","folder":"` + folder + `","rules":"` + rules + `"}`
	}
	rows := []struct{ name, body, code string }{
		{"bad mode", `{"mode":"buy","title":"movie:438631"}`, "bad_request"},
		{"bad title", `{"mode":"ask","title":"movie:0"}`, "bad_request"},
		{"person title", `{"mode":"ask","title":"person:5"}`, "bad_request"},
		{"movie with show keys", `{"mode":"add","title":"movie:438631","folder":"` + f + `","rules":"` + r +
			`","seasons":"all","new_seasons":"all","order":"aired","details":"tmdb"}`, "bad_request"},
		{"show add without show keys", `{"mode":"add","title":"show:90228","folder":"` + show["folder"].Sel +
			`","rules":"` + show["rules"].Sel + `"}`, "bad_request"},
		{"show ask without scope", `{"mode":"ask","title":"show:90228"}`, "bad_request"},
		{"movie ask with scope", `{"mode":"ask","title":"movie:438631","scope":"all"}`, "bad_request"},
		{"ask with add keys", `{"mode":"ask","title":"movie:438631","folder":"` + f + `","rules":"` + r + `"}`, "bad_request"},
		{"bad season enum", `{"mode":"add","title":"show:90228","folder":"` + show["folder"].Sel + `","rules":"` +
			show["rules"].Sel + `","seasons":"some","new_seasons":"all","order":"aired","details":"tmdb"}`, "bad_request"},
		{"bad scope enum", `{"mode":"ask","title":"show:90228","scope":"latest"}`, "bad_request"},
		{"text folder", add("Movies", r), "bad_request"},
		{"malformed handle", add("op-XYZ", r), "bad_request"},
		{"rules handle as folder", add(r, r), "gone"},
		{"show folder for a movie", add(show["folder"].Sel, r), "gone"},
		{"unknown handle", add("op-0123456789abcdef", r), "gone"},
		{"ask while the panel adds", `{"mode":"ask","title":"movie:438631"}`, "conflict"},
	}
	for _, x := range rows {
		got := w.write("/tv/v2/request", x.body)
		if got.status != codeStatus[x.code] || !sameJSON(got.body, []byte(writeCodes[x.code])) {
			t.Errorf("%s: %d %s, want %s", x.name, got.status, got.body, x.code)
		}
	}
	w.denied["request.add_movie"] = true
	wantCode(t, w.write("/tv/v2/request", add(f, r)), "not_allowed")
	delete(w.denied, "request.add_movie")
	// In the Library: the panel offers nothing, so an add is a conflict.
	w.up.set(movieLookup, answer{status: 200, body: `{"movies":[{"ids":{"tmdb":"438631"},"title_id":9}]}`})
	w.clk.advance(11e9)
	wantCode(t, w.write("/tv/v2/request", add(f, r)), "conflict")
	// Defaults that do not say keep_up_to_date and search_on_add cannot be sent explicitly.
	w.up.set(movieLookup, answer{status: 200, body: `{"movies":[{"ids":{"tmdb":"438631"}}]}`})
	w.up.set("/api/v1/settings/title-defaults", answer{status: 200, body: `{"movie":{},"show":{}}`})
	w.clk.advance(11e9)
	wantCode(t, w.write("/tv/v2/request", add(f, r)), "upstream_unavailable")
	if n := len(w.up.sent()); n != 0 {
		t.Fatalf("refusals wrote upstream: %+v", w.up.sent())
	}
}

func TestRequestUpstreamMapping(t *testing.T) {
	w := newWriteRig(t)
	w.scriptAdd()
	_, movie := w.panel(t, "movie:438631")
	add := `{"mode":"add","title":"movie:438631","folder":"` + movie["folder"].Sel + `","rules":"` + movie["rules"].Sel + `"}`
	for _, x := range []struct {
		answer answer
		code   string
	}{
		{answer{status: 409, body: `{"error":"x","title_id":5}`}, "already_in_library"},
		{answer{status: 409, body: `{"error":"x","health":"missing"}`}, "folder_unavailable"},
		{answer{status: 409, body: `{"part":"library"}`}, "feature_off"},
		{answer{status: 409, body: `{"error":"never add"}`}, "conflict"},
		{answer{status: 429, body: `{}`}, "upstream_unavailable"},
		{answer{status: 404, body: `{}`}, "gone"},
		{answer{status: 401, body: `{}`}, "not_allowed"},
		{answer{status: 403, body: `{}`}, "not_allowed"},
		{answer{status: 400, body: `{"error":"bad"}`}, "internal"},
		{answer{status: 200, body: `{"source_off":true}`}, "upstream_unavailable"},
		{answer{status: 201, body: `{"source_off":true}`}, "upstream_unavailable"},
		{answer{status: 502, body: `{}`}, "upstream_unavailable"},
	} {
		w.up.set("POST /api/v1/titles", x.answer)
		wantCode(t, w.write("/tv/v2/request", add), x.code)
	}
	w.denied["request.add_movie"] = true
	w.clk.advance(11e9)
	for _, x := range []struct {
		answer answer
		code   string
	}{
		{answer{status: 429, body: `{"error":"weekly"}`}, "ask_limit"},
		{answer{status: 409, body: `{"title_id":3}`}, "already_in_library"},
		{answer{status: 200, body: `{"source_off":true}`}, "upstream_unavailable"},
	} {
		w.up.set("POST /api/v1/asks", x.answer)
		wantCode(t, w.write("/tv/v2/request", `{"mode":"ask","title":"movie:438631"}`), x.code)
	}
}

// After a request the title's lookup is read live at once; a refusal keeps the cached one.
func TestRequestInvalidates(t *testing.T) {
	w := newWriteRig(t)
	w.scriptAdd()
	w.clk.advance(11e9)
	_, movie := w.panel(t, "movie:438631")
	add := `{"mode":"add","title":"movie:438631","folder":"` + movie["folder"].Sel + `","rules":"` + movie["rules"].Sel + `"}`
	n := w.up.count(movieLookup)
	w.up.set("POST /api/v1/titles", answer{status: 409, body: `{}`})
	wantCode(t, w.writeNow("/tv/v2/request", add), "conflict")
	w.panel(t, "movie:438631")
	if w.up.count(movieLookup) != n {
		t.Fatal("a refused write dropped the lookup")
	}
	w.up.set("POST /api/v1/titles", answer{status: 201, body: `{}`})
	w.clk.advance(1e9) // the write bucket is per write, not per title
	wantState(t, w.writeNow("/tv/v2/request", add))
	w.panel(t, "movie:438631")
	if w.up.count(movieLookup) != n+1 {
		t.Fatal("a request did not drop the title's lookup")
	}
}
