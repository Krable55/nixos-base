package server

import (
	"encoding/json"
	"reflect"
	"testing"
)

const (
	movieFollow = "/api/v1/metadata/movie/438631/follow"
	showFollow  = "/api/v1/metadata/show/90228/follow"
)

// actions.v2 POST /tv/v2/title/follow: PUT to follow, DELETE to unfollow, no body; the answer's
// following comes from upstream.
func TestTitleFollowWrites(t *testing.T) {
	w := newWriteRig(t)
	w.up.set("PUT "+movieFollow, answer{status: 200, body: `{"following":true,"name":"Someone"}`})
	w.up.set("DELETE "+showFollow, answer{status: 200, body: `{"following":false}`})
	mark := len(w.up.sent())
	st := wantState(t, w.write("/tv/v2/title/follow", `{"title":"movie:438631","follow":true}`))
	if st["title"] != "movie:438631" || st["following"] != true || len(st) != 2 {
		t.Fatalf("state %v", st)
	}
	w.wantSent(t, mark, sentCall{"PUT", movieFollow, ""})
	mark = len(w.up.sent())
	st = wantState(t, w.write("/tv/v2/title/follow", `{"title":"show:90228","follow":false}`))
	if st["title"] != "show:90228" || st["following"] != false {
		t.Fatalf("state %v", st)
	}
	w.wantSent(t, mark, sentCall{"DELETE", showFollow, ""})
	for _, x := range []struct{ body, code string }{
		{`{"title":"movie:438631","follow":"yes"}`, "bad_request"},
		{`{"title":"movie:438631","follow":1}`, "bad_request"},
		{`{"title":"movie:0438631","follow":true}`, "bad_request"},
		{`{"title":"Example Movie","follow":true}`, "bad_request"},
	} {
		wantCode(t, w.write("/tv/v2/title/follow", x.body), x.code)
	}
	w.denied["title.unfollow"] = true
	wantCode(t, w.write("/tv/v2/title/follow", `{"title":"show:90228","follow":false}`), "not_allowed")
	for _, x := range []struct {
		answer answer
		code   string
	}{
		{answer{status: 400, body: `{}`}, "conflict"},
		{answer{status: 403, body: `{"error":"age limit"}`}, "not_allowed"},
		{answer{status: 500, body: `{}`}, "upstream_unavailable"},
	} {
		w.up.set("PUT "+movieFollow, x.answer)
		wantCode(t, w.write("/tv/v2/title/follow", `{"title":"movie:438631","follow":true}`), x.code)
	}
}

// actions.v2 POST /tv/v2/title/hide: a household hide with kind and tmdb_id only.
func TestTitleHideWrite(t *testing.T) {
	w := newWriteRig(t)
	for _, status := range []int{201, 200} {
		w.up.set("POST /api/v1/hidden", answer{status: status, body: `{"id":9,"name":"Example"}`})
		mark := len(w.up.sent())
		got := w.write("/tv/v2/title/hide", `{"title":"show:90228"}`)
		st := wantState(t, got)
		if st["title"] != "show:90228" || st["hidden"] != true || len(st) != 2 {
			t.Fatalf("state %v", st)
		}
		w.wantSent(t, mark, sentCall{"POST", "/api/v1/hidden", `{"kind":"show","tmdb_id":"90228"}`})
		noLeak(t, got.body, "Example")
	}
	w.up.set("POST /api/v1/hidden", answer{status: 400, body: `{}`})
	wantCode(t, w.write("/tv/v2/title/hide", `{"title":"show:90228"}`), "conflict")
	w.denied["title.hide"] = true
	wantCode(t, w.write("/tv/v2/title/hide", `{"title":"show:90228"}`), "not_allowed")
}

// actions.v2 POST /tv/v2/title/delete: the Library id comes from the lookup; files says held, kept
// (hands-off) or none; a title outside the Library is gone before any write.
func TestTitleDeleteWrite(t *testing.T) {
	w := newWriteRig(t)
	w.up.set(movieLookup, answer{status: 200, body: `{"movies":[{"ids":{"tmdb":"438631"},"title_id":9}]}`})
	del := "POST /api/v1/titles/9/delete"
	delBody := `{"apply":true,"delete_files":true,"never_add":false,"acknowledge_protection":false}`
	for _, x := range []struct{ answer, files string }{
		{`{"held":[{"path":"/data/a.mkv"}],"kept":[{"path":"/data/b"}],"active_downloads":1}`, "held"},
		{`{"held":[],"kept":[{"path":"/data/b"}]}`, "kept"},
		{`{"held":[],"kept":[]}`, "none"},
	} {
		w.up.set(del, answer{status: 200, body: x.answer})
		mark := len(w.up.sent())
		got := w.write("/tv/v2/title/delete", `{"title":"movie:438631"}`)
		st := wantState(t, got)
		if st["title"] != "movie:438631" || st["mark"] != "none" || st["files"] != x.files {
			t.Fatalf("state %v", st)
		}
		w.wantSent(t, mark, sentCall{"POST", "/api/v1/titles/9/delete", delBody})
		noLeak(t, got.body, "/data")
	}
	for _, x := range []struct {
		answer answer
		code   string
	}{
		{answer{status: 404, body: `{}`}, "gone"},
		{answer{status: 409, body: `{"part":"library"}`}, "feature_off"},
		{answer{status: 409, body: `{"error":"protected"}`}, "conflict"},
		{answer{status: 400, body: `{}`}, "internal"},
		{answer{status: 503, body: `{}`}, "upstream_unavailable"},
	} {
		w.up.set(del, x.answer)
		wantCode(t, w.write("/tv/v2/title/delete", `{"title":"movie:438631"}`), x.code)
	}
	w.denied["title.delete"] = true
	wantCode(t, w.write("/tv/v2/title/delete", `{"title":"movie:438631"}`), "not_allowed")
	delete(w.denied, "title.delete")
	mark := len(w.up.sent())
	w.up.set(showLookup, answer{status: 200, body: `{"shows":[{"ids":{"tmdb":"90228"}}]}`})
	wantCode(t, w.write("/tv/v2/title/delete", `{"title":"show:90228"}`), "gone")
	w.up.set("/api/v1/titles/lookup?term=tmdb:5", answer{status: 200, body: `{"movies":[]}`})
	wantCode(t, w.write("/tv/v2/title/delete", `{"title":"movie:5"}`), "gone")
	w.wantSent(t, mark)
}

type titleActions struct {
	SchemaVersion int      `json:"schema_version"`
	GeneratedAt   string   `json:"generated_at"`
	ID            string   `json:"id"`
	InLibrary     bool     `json:"in_library"`
	Asked         *bool    `json:"asked"`
	Following     *bool    `json:"following"`
	Actions       []string `json:"actions"`
}

func (w *writeRig) titleActions(t *testing.T, title string) titleActions {
	t.Helper()
	got := w.get("/tv/v2/title-actions/"+title, "Origin: null")
	if got.status != 200 || got.header.Get("Cache-Control") != "no-store" ||
		got.header.Get("Access-Control-Allow-Origin") != "null" || len(got.body) > 2048 {
		t.Fatalf("title-actions %s: %d %q %s", title, got.status, got.head, got.body)
	}
	var v titleActions
	dec := json.NewDecoder(jsonReader(got.body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil || v.SchemaVersion != 2 || v.GeneratedAt == "" || v.ID != title {
		t.Fatalf("%v %s", err, got.body)
	}
	return v
}

// actions.v2 GET /tv/v2/title-actions: the actions a TV may offer, from the lookup, the follow read
// and the capability; following is left out when its read fails; writes off is absent.
func TestTitleActionsRead(t *testing.T) {
	off := newRig(t)
	if got := off.get("/tv/v2/title-actions/movie:438631"); got.status != 404 || off.up.total() != 0 {
		t.Fatalf("writes off: %d", got.status)
	}
	w := newWriteRig(t)
	w.up.set(movieLookup, answer{status: 200, body: `{"movies":[{"ids":{"tmdb":"438631"}}]}`})
	w.up.set(movieFollow, answer{status: 200, body: `{"following":false}`})
	v := w.titleActions(t, "movie:438631")
	if v.InLibrary || v.Asked != nil || v.Following == nil || *v.Following ||
		!reflect.DeepEqual(v.Actions, []string{"add", "follow", "hide"}) {
		t.Fatalf("open title: %+v", v)
	}
	// In the Library and followed: choose, unfollow, hide, delete.
	w.up.set(showLookup, answer{status: 200, body: `{"shows":[{"ids":{"tmdb":"90228"},"title_id":10}]}`})
	w.up.set(showFollow, answer{status: 200, body: `{"following":true}`})
	v = w.titleActions(t, "show:90228")
	if !v.InLibrary || v.Following == nil || !*v.Following ||
		!reflect.DeepEqual(v.Actions, []string{"choose", "unfollow", "hide", "delete"}) {
		t.Fatalf("library title: %+v", v)
	}
	// Ask only, already asked: nothing to add or ask; a failed follow read leaves following out.
	w.denied["request.add_movie"] = true
	w.up.set("/api/v1/titles/lookup?term=tmdb:7", answer{status: 200, body: `{"movies":[{"ids":{"tmdb":"7"},"ask":{"mine":true}}]}`})
	w.up.set("/api/v1/metadata/movie/7/follow", answer{status: 500, body: `{}`})
	v = w.titleActions(t, "movie:7")
	if v.Asked == nil || !*v.Asked || v.Following != nil || !reflect.DeepEqual(v.Actions, []string{"hide"}) {
		t.Fatalf("asked title: %+v", v)
	}
	// Ask only, not asked; never_add blocks add but not ask.
	w.up.set("/api/v1/titles/lookup?term=tmdb:8", answer{status: 200, body: `{"movies":[{"ids":{"tmdb":"8"}}]}`})
	w.up.set("/api/v1/metadata/movie/8/follow", answer{status: 200, body: `{"following":false}`})
	w.denied["title.hide"], w.denied["title.follow"] = true, true
	if v = w.titleActions(t, "movie:8"); !reflect.DeepEqual(v.Actions, []string{"ask"}) {
		t.Fatalf("ask title: %+v", v)
	}
	delete(w.denied, "request.add_movie")
	w.up.set("/api/v1/titles/lookup?term=tmdb:6", answer{status: 200, body: `{"movies":[{"ids":{"tmdb":"6"},"never_add":true}]}`})
	if v = w.titleActions(t, "movie:6"); !reflect.DeepEqual(v.Actions, []string{"ask"}) {
		t.Fatalf("never_add title: %+v", v)
	}
	// Nothing allowed: an empty list. No such title: 404.
	for _, e := range []string{"releases.search", "title.unfollow", "title.delete"} {
		w.denied[e] = true
	}
	if v = w.titleActions(t, "show:90228"); len(v.Actions) != 0 || v.Actions == nil {
		t.Fatalf("denied: %+v", v)
	}
	w.up.set("/api/v1/titles/lookup?term=tmdb:5", answer{status: 200, body: `{"movies":[]}`})
	if got := w.get("/tv/v2/title-actions/movie:5"); got.status != 404 {
		t.Fatalf("missing title: %d", got.status)
	}
}

// A follow write drops the title's cached follow read, so the next title-actions read is live.
func TestTitleFollowInvalidates(t *testing.T) {
	w := newWriteRig(t)
	w.up.set(movieLookup, answer{status: 200, body: `{"movies":[{"ids":{"tmdb":"438631"}}]}`})
	w.up.set(movieFollow, answer{status: 200, body: `{"following":false}`})
	w.clk.advance(11e9)
	w.titleActions(t, "movie:438631")
	n := w.up.count(movieFollow)
	w.up.set("PUT "+movieFollow, answer{status: 200, body: `{"following":true}`})
	wantState(t, w.writeNow("/tv/v2/title/follow", `{"title":"movie:438631","follow":true}`))
	w.up.set(movieFollow, answer{status: 200, body: `{"following":true}`})
	v := w.titleActions(t, "movie:438631")
	// count is by URI: the PUT itself, then the live GET.
	if w.up.count(movieFollow) != n+2 || v.Following == nil || !*v.Following {
		t.Fatalf("follow read not live after the write: %+v", v)
	}
}
