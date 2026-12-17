package server

import (
	"strings"
	"testing"
)

// scriptActionRows is a downloads view with one row per write-relevant stage.
func (r *rig) scriptActionRows() {
	r.up.set(dlViewPath, answer{status: 200, body: `{"downloads":[` +
		`{"id":4242,"kind":"movie","phase":"downloading","title":"Saltwater","title_id":9,"can_act":true},` +
		`{"id":4243,"kind":"movie","phase":"paused","title":"Copperline","title_id":11,"can_act":true},` +
		`{"id":4244,"kind":"movie","phase":"failed","title":"Lantern Bay","title_id":12,"can_act":true},` +
		`{"id":77,"kind":"show","phase":"needs_a_decision","title":"Night Shift Nine","title_id":10,"can_act":true,` +
		`"episodes":[{"slot_id":501,"season":1,"episode":2}]},` +
		`{"id":4245,"kind":"movie","phase":"done","title":"Old Harbour","title_id":13,"can_act":true}]}`})
	r.up.set("/api/v1/titles?brief=1", answer{status: 200, body: `{"titles":[]}`})
	r.up.set("/api/v1/downloads/clients", answer{status: 200, body: `{"clients":[]}`})
}

// rowIDs reads Downloads and returns each row's dl- id and actions by title.
func (w *writeRig) rowIDs(t *testing.T) (map[string]string, map[string]string) {
	t.Helper()
	got := w.get("/tv/v2/downloads?type=all")
	if got.status != 200 {
		t.Fatalf("downloads: %d %s", got.status, got.body)
	}
	ids, acts := map[string]string{}, map[string]string{}
	for _, g := range decodeDownloads(t, got.body).Groups {
		for _, it := range g.Items {
			ids[it.Title] = it.ID
			if it.Actions != nil {
				acts[it.Title] = strings.Join(*it.Actions, ",")
			}
		}
	}
	return ids, acts
}

const removeBody = `{"delete_files":%v,"turn_down":%v,"search_again":%v}`

// actions.v2 POST /tv/v2/downloads/action: each listed action makes exactly its upstream call, with
// every remove boolean sent, and answers the fixed result.
func TestDownloadActionWrites(t *testing.T) {
	w := newWriteRig(t)
	w.scriptActionRows()
	ids, acts := w.rowIDs(t)
	want := map[string]string{"Saltwater": "pause,search,cancel", "Copperline": "resume,cancel",
		"Lantern Bay": "search,remove", "Night Shift Nine": "choose,remove", "Old Harbour": "remove"}
	for title, a := range want {
		if acts[title] != a {
			t.Fatalf("%s actions %q, want %q", title, acts[title], a)
		}
	}
	w.up.set("POST /api/v1/downloads/4242/pause", answer{status: 200, body: `{"ok":true}`})
	w.up.set("POST /api/v1/downloads/4243/resume", answer{status: 200, body: `{"ok":true}`})
	cleaned := answer{status: 200, body: `{"id":4242,"state":"cleaned","name":"Saltwater.2024.1080p-GRP","path":"/data/x"}`}
	for _, id := range []string{"4242", "4244", "4245", "77"} {
		w.up.set("POST /api/v1/downloads/"+id+"/remove", cleaned)
	}
	rows := []struct {
		title, action, result string
		call                  sentCall
	}{
		{"Saltwater", "pause", "accepted", sentCall{"POST", "/api/v1/downloads/4242/pause", ""}},
		{"Copperline", "resume", "accepted", sentCall{"POST", "/api/v1/downloads/4243/resume", ""}},
		{"Saltwater", "search", "gone", sentCall{"POST", "/api/v1/downloads/4242/remove", `{"delete_files":true,"turn_down":true,"search_again":true}`}},
		{"Lantern Bay", "search", "gone", sentCall{"POST", "/api/v1/downloads/4244/remove", `{"delete_files":true,"turn_down":true,"search_again":true}`}},
		{"Saltwater", "cancel", "gone", sentCall{"POST", "/api/v1/downloads/4242/remove", `{"delete_files":true,"turn_down":false,"search_again":false}`}},
		{"Lantern Bay", "remove", "gone", sentCall{"POST", "/api/v1/downloads/4244/remove", `{"delete_files":false,"turn_down":false,"search_again":false}`}},
		{"Night Shift Nine", "remove", "gone", sentCall{"POST", "/api/v1/downloads/77/remove", `{"delete_files":false,"turn_down":false,"search_again":false}`}},
		{"Old Harbour", "remove", "gone", sentCall{"POST", "/api/v1/downloads/4245/remove", `{"delete_files":false,"turn_down":false,"search_again":false}`}},
	}
	for _, x := range rows {
		mark := len(w.up.sent())
		got := w.write("/tv/v2/downloads/action", `{"id":"`+ids[x.title]+`","action":"`+x.action+`"}`)
		st := wantState(t, got)
		if st["id"] != ids[x.title] || st["action"] != x.action || st["result"] != x.result || len(st) != 3 {
			t.Fatalf("%s %s: state %v", x.title, x.action, st)
		}
		w.wantSent(t, mark, x.call)
		noLeak(t, got.body, "4242", "4244", "Saltwater", "GRP", "/data")
	}
	checkLogs(t, w.log.all(), w.tok)
}

// Refusals come before any upstream write: body values, handles, capability, listing.
func TestDownloadActionRefusals(t *testing.T) {
	w := newWriteRig(t)
	w.scriptActionRows()
	ids, _ := w.rowIDs(t)
	salt, review := ids["Saltwater"], ids["Night Shift Nine"]
	rows := []struct {
		name, body, code string
	}{
		{"retry is not an action", `{"id":"` + salt + `","action":"retry"}`, "bad_request"},
		{"choose is navigation", `{"id":"` + review + `","action":"choose"}`, "bad_request"},
		{"go is navigation", `{"id":"` + salt + `","action":"go"}`, "bad_request"},
		{"upper case", `{"id":"` + salt + `","action":"PAUSE"}`, "bad_request"},
		{"number action", `{"id":"` + salt + `","action":1}`, "bad_request"},
		{"number id", `{"id":4242,"action":"pause"}`, "bad_request"},
		{"malformed id", `{"id":"dl-XYZ","action":"pause"}`, "bad_request"},
		{"release id", `{"id":"rl-0123456789abcdef","action":"pause"}`, "bad_request"},
		{"extra key", `{"id":"` + salt + `","action":"pause","force":true}`, "bad_request"},
		{"missing action", `{"id":"` + salt + `"}`, "bad_request"},
		{"unknown id", `{"id":"dl-0123456789abcdef","action":"pause"}`, "gone"},
		{"not listed for the stage", `{"id":"` + salt + `","action":"resume"}`, "conflict"},
		{"remove not listed while downloading", `{"id":"` + salt + `","action":"remove"}`, "conflict"},
		// G-04: Review keep and Review search are never listed, so never sent.
		{"review keep", `{"id":"` + review + `","action":"keep"}`, "conflict"},
		{"review search", `{"id":"` + review + `","action":"search"}`, "conflict"},
	}
	for _, x := range rows {
		got := w.write("/tv/v2/downloads/action", x.body)
		if got.status != codeStatus[x.code] || !sameJSON(got.body, []byte(writeCodes[x.code])) {
			t.Errorf("%s: %d %s, want %s", x.name, got.status, got.body, x.code)
		}
	}
	w.denied["downloads.pause"] = true
	wantCode(t, w.write("/tv/v2/downloads/action", `{"id":"`+salt+`","action":"pause"}`), "not_allowed")
	if n := len(w.up.sent()); n != 0 {
		t.Fatalf("refusals made %d upstream writes: %+v", n, w.up.sent())
	}
	// The token check still comes first: a bad token is 401 whatever the body.
	got := w.post("/tv/v2/downloads/action", textPlain, `{"id":"`+salt+`","action":"pause","pairing_token":"`+
		"cGFpcmluZy10b2tlbi1leGFtcGxlLWFiY2RlZmdoaWo"+`"}`, "Origin: null")
	wantCode(t, got, "unpaired")
}

// Upstream answers map to the fixed codes; nothing is cached as changed after a failure.
func TestDownloadActionUpstreamMapping(t *testing.T) {
	w := newWriteRig(t)
	w.scriptActionRows()
	ids, _ := w.rowIDs(t)
	salt := ids["Saltwater"]
	rows := []struct {
		answer answer
		code   string
	}{
		{answer{status: 400, body: `{"error":"bad thing /data/x"}`}, "conflict"},
		{answer{status: 404, body: `{"error":"no"}`}, "conflict"},
		{answer{status: 409, body: `{"error":"busy"}`}, "conflict"},
		{answer{status: 409, body: `{"error":"off","part":"downloads"}`}, "feature_off"},
		{answer{status: 401, body: `{}`}, "not_allowed"},
		{answer{status: 403, body: `{}`}, "not_allowed"},
		{answer{status: 500, body: `{}`}, "upstream_unavailable"},
		{answer{status: 502, body: `{}`}, "upstream_unavailable"},
		{answer{status: 302, body: ``, header: map[string]string{"Location": "http://elsewhere/"}}, "upstream_unavailable"},
		{answer{status: 204}, "upstream_unavailable"}, // not the route's success status
	}
	for _, x := range rows {
		w.up.set("POST /api/v1/downloads/4242/pause", x.answer)
		got := w.write("/tv/v2/downloads/action", `{"id":"`+salt+`","action":"pause"}`)
		if got.status != codeStatus[x.code] || !sameJSON(got.body, []byte(writeCodes[x.code])) {
			t.Errorf("upstream %d: %d %s, want %s", x.answer.status, got.status, got.body, x.code)
		}
		noLeak(t, got.body, "/data", "busy", "downloads")
	}
	// Exactly one call per write: no retries.
	if n := w.up.count("/api/v1/downloads/4242/pause"); n != len(rows) {
		t.Fatalf("%d upstream calls for %d writes", n, len(rows))
	}
}

// After a proven success, and only then, the Downloads view is read live again at once.
func TestDownloadActionInvalidates(t *testing.T) {
	w := newWriteRig(t)
	w.scriptActionRows()
	w.clk.advance(11e9)
	ids, _ := w.rowIDs(t)
	salt := ids["Saltwater"]
	if n := w.up.count(dlViewPath); n != 1 {
		t.Fatalf("view reads %d", n)
	}
	w.up.set("POST /api/v1/downloads/4242/pause", answer{status: 500, body: `{}`})
	wantCode(t, w.writeNow("/tv/v2/downloads/action", `{"id":"`+salt+`","action":"pause"}`), "upstream_unavailable")
	w.rowIDs(t)
	if n := w.up.count(dlViewPath); n != 1 {
		t.Fatalf("a failed write dropped the cached view: %d reads", n)
	}
	w.up.set("POST /api/v1/downloads/4242/pause", answer{status: 200, body: `{"ok":true}`})
	wantState(t, w.writeNow("/tv/v2/downloads/action", `{"id":"`+salt+`","action":"pause"}`))
	if n := w.up.count(dlViewPath); n != 1 {
		t.Fatalf("the write read the view again: %d reads", n)
	}
	w.rowIDs(t)
	if n := w.up.count(dlViewPath); n != 2 {
		t.Fatalf("after a success the view was not read live: %d reads", n)
	}
}

// writeShapes is one well-shaped body (without pairing_token) for every paired write route.
var writeShapes = map[string]string{
	"/tv/v2/downloads/action":     `{"id":"dl-0123456789abcdef","action":"pause"}`,
	"/tv/v2/request":              `{"mode":"ask","title":"movie:1"}`,
	"/tv/v2/releases/search":      `{"scope":"movie:1"}`,
	"/tv/v2/releases/pick":        `{"release":"rl-0123456789abcdef"}`,
	"/tv/v2/releases/never":       `{"release":"rl-0123456789abcdef"}`,
	"/tv/v2/releases/block-group": `{"release":"rl-0123456789abcdef"}`,
	"/tv/v2/title/follow":         `{"title":"movie:1","follow":true}`,
	"/tv/v2/title/hide":           `{"title":"movie:1"}`,
	"/tv/v2/title/delete":         `{"title":"movie:1"}`,
}

// Writes off: every write route looks absent once the token passes, before any upstream call.
func TestWritesOffAbsent(t *testing.T) {
	clk := &stepClock{}
	r := newRigOn(t, spreadSources(t), clk.edit, func(c *Config) { c.Allowed = func(string) bool { return true } })
	tok := r.pairToken(clk)
	for target, body := range writeShapes {
		got := r.post(target, textPlain, strings.TrimSuffix(body, "}")+`,"pairing_token":"`+tok+`"}`, "Origin: null")
		if got.status != 404 || !sameJSON(got.body, []byte(writeErr[404])) {
			t.Errorf("%s: %d %s", target, got.status, got.body)
		}
		// Rule 6 still comes first: a body without the route's keys is 400.
		if got := r.post(target, textPlain, `{"pairing_token":"`+tok+`"}`, "Origin: null"); got.status != 400 {
			t.Errorf("%s keyless: %d", target, got.status)
		}
	}
	if r.up.total() != 0 {
		t.Fatalf("writes off made %d upstream calls", r.up.total())
	}
}
