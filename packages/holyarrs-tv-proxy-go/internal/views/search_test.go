package views

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/contract"
	"holyarrs-tv-proxy-go/internal/text"
)

func TestSearchLabelIsKeyedCaseInsensitiveAndNeverTheTerm(t *testing.T) {
	label := srchLabel()
	a := label("movie", "Dune Part Two")
	if !strings.HasPrefix(a, "search movie ") || len(a) != len("search movie ")+16 {
		t.Fatalf("name %q is not 'search movie <16 hex>'", a)
	}
	for _, c := range a[len("search movie "):] {
		if !strings.ContainsRune("0123456789abcdef", c) {
			t.Fatalf("digest of %q is not lower-case hex", a)
		}
	}
	if strings.Contains(strings.ToLower(a), "dune") {
		t.Fatalf("name %q carries the term", a)
	}
	if label("movie", "DUNE PART TWO") != a {
		t.Error("the name is case sensitive")
	}
	if label("show", "Dune Part Two") == a {
		t.Error("kind is not part of the name")
	}
	if label("movie", "Dune Part Twp") == a {
		t.Error("different terms share a name")
	}
	if NewSearchLabeler([]byte("another key another key another!"))("movie", "Dune Part Two") == a {
		t.Error("the key does not change the name")
	}
	if label("movie", "Dune Part Two") != a {
		t.Error("the name is not stable")
	}
}

func TestSearchSpecsNamePathAndOrder(t *testing.T) {
	label := srchLabel()
	cases := []struct {
		kind, raw, term string
		paths           []string
		kinds           []string
	}{
		{"all", "Dune%202021", "Dune 2021", []string{"/api/v1/titles/lookup?term=Dune%202021", "/api/v1/shows/lookup?term=Dune%202021"}, []string{"movie", "show"}},
		{"movies", "dune", "dune", []string{"/api/v1/titles/lookup?term=dune"}, []string{"movie"}},
		{"shows", "a%26b%3Dc%2Fd", "a&b=c/d", []string{"/api/v1/shows/lookup?term=a%26b%3Dc%2Fd"}, []string{"show"}},
		{"all", "a-b_c.d~e!f*g'h(i)", "a-b_c.d~e!f*g'h(i)", []string{"/api/v1/titles/lookup?term=a-b_c.d~e%21f%2Ag%27h%28i%29", "/api/v1/shows/lookup?term=a-b_c.d~e%21f%2Ag%27h%28i%29"}, []string{"movie", "show"}},
		{"movies", "%E3%82%A2%E3%83%8B", "アニ", []string{"/api/v1/titles/lookup?term=%E3%82%A2%E3%83%8B"}, []string{"movie"}},
		{"shows", "%F0%9F%98%80%F0%9F%98%80", "😀😀", []string{"/api/v1/shows/lookup?term=%F0%9F%98%80%F0%9F%98%80"}, []string{"show"}},
		{"movies", "%20%20a%20%20b%20", "a b", []string{"/api/v1/titles/lookup?term=a%20b"}, []string{"movie"}},
	}
	for _, c := range cases {
		term, specs, err := SearchSpecs(c.kind, c.raw, label)
		if err != nil || term != c.term {
			t.Fatalf("%s %q: term %q, err %v; want %q", c.kind, c.raw, term, err, c.term)
		}
		if got := srchPaths(specs); !slices.Equal(got, c.paths) {
			t.Errorf("%s %q: paths %q, want %q", c.kind, c.raw, got, c.paths)
		}
		var names []string
		for _, k := range c.kinds {
			names = append(names, label(k, term))
		}
		if got := srchNames(specs); !slices.Equal(got, names) {
			t.Errorf("%s %q: names %q, want %q", c.kind, c.raw, got, names)
		}
	}
}

func TestSearchSpecsRefuseWhatPythonRefuses(t *testing.T) {
	label := srchLabel()
	for _, raw := range []string{"%C3%28", "%ED%A0%80%ED%A0%80", "%FF%FF", "%00%00", "%0A%0A", "%20%20", "a%20", "%20a",
		"%E2%80%8B%E2%80%8B", strings.Repeat("a", 65), strings.Repeat("%F0%9F%98%80", 33), "", "a"} {
		if _, specs, err := SearchSpecs("all", raw, label); !errors.Is(err, text.ErrBadTerm) || specs != nil {
			t.Errorf("%q: specs %v, err %v; want ErrBadTerm", raw, specs, err)
		}
	}
	if _, _, err := SearchSpecs("people", "dune", label); !errors.Is(err, ErrBadType) {
		t.Errorf("type people: %v, want ErrBadType", err)
	}
	if _, _, err := SearchSpecs("All", "dune", label); !errors.Is(err, ErrBadType) {
		t.Errorf("type All: %v, want ErrBadType", err)
	}
	if _, _, err := SearchSpecs("all", "dune", nil); !errors.Is(err, ErrNoLabeler) {
		t.Errorf("nil labeler: %v, want ErrNoLabeler", err)
	}
}

func TestSearchParserRefusesWhatIsNotALookupAnswer(t *testing.T) {
	for _, c := range []struct{ group, body string }{
		{"movie", `[]`}, {"movie", `"x"`}, {"movie", `null`}, {"movie", `3`}, {"movie", `{}`}, {"movie", `{"shows":[]}`},
		{"show", `{"movies":[]}`}, {"movie", `{"movies":{}}`}, {"movie", `{"movies":"x"}`}, {"movie", `{"movies":3}`},
		{"movie", `{"movies":true}`}, {"show", `{"shows":{"a":1}}`}, {"show", `{"shows":false}`},
	} {
		if got := srchParse(t, c.group, c.body); got != nil {
			t.Errorf("%s %s: parsed to %v, want unusable", c.group, c.body, got.Entries)
		}
	}
}

func TestSearchParserEmptyAnswersAreUsable(t *testing.T) {
	for _, c := range []struct{ group, body string }{
		{"movie", `{"movies":[]}`}, {"movie", `{"movies":null}`}, {"show", `{"shows":null}`}, {"show", `{"shows":[1,"x",null,[],true]}`},
		{"movie", `{"movies":[{"name":"No id"}]}`},
	} {
		got := srchParse(t, c.group, c.body)
		if got == nil || len(got.Entries) != 0 {
			t.Errorf("%s %s: %v, want usable and empty", c.group, c.body, got)
		}
	}
}

func TestSearchParserIDsKindAndOwnership(t *testing.T) {
	body := `{"movies":[
	  {"name":"A","ids":{"tmdb":603}},
	  {"name":"B","ids":{"tmdb":"604"}},
	  {"name":"C","ids":{"tmdb":605.0}},
	  {"name":"D","ids":{"tmdb":true}},
	  {"name":"E","ids":{"tmdb":0}},
	  {"name":"F","ids":{"tmdb":-7}},
	  {"name":"G","ids":{"tmdb":1000000000000000000}},
	  {"name":"H","ids":{"tmdb":999999999999999999}},
	  {"name":"I","ids":{}},
	  {"name":"J","ids":"x"},
	  {"name":"K"},
	  {"name":"L","ids":{"tmdb":null}},
	  {"name":"M","ids":{"tmdb":"0123"}},
	  {"name":"N","ids":{"tmdb":" 7"}},
	  {"name":"O","ids":{"tmdb":1e3}},
	  {"name":"P","ids":{"tmdb":610},"kind":"show"}
	]}`
	got := srchParse(t, "movie", body)
	want := []string{"movie:603", "movie:604", "movie:999999999999999999", "movie:610"}
	if got == nil || !slices.Equal(srchIDs(got), want) {
		t.Fatalf("ids %v, want %v", got, want)
	}
	for _, e := range got.Entries {
		if e.Title.Kind != "movie" {
			t.Errorf("%s: kind %q is not the group's", e.ID, e.Title.Kind)
		}
	}
	shows := srchParse(t, "show", `{"shows":[{"name":"S","ids":{"tmdb":1399}}]}`)
	if shows == nil || !slices.Equal(srchIDs(shows), []string{"show:1399"}) || shows.Entries[0].Title.Kind != "show" {
		t.Fatalf("show group: %v", shows)
	}
}

func TestSearchParserOwnedAndHiddenItems(t *testing.T) {
	body := `{"movies":[
	  {"name":"hidden","ids":{"tmdb":1},"hidden":true},
	  {"name":"hidden-string","ids":{"tmdb":2},"hidden":"true"},
	  {"name":"hidden-one","ids":{"tmdb":3},"hidden":1},
	  {"name":"hidden-false","ids":{"tmdb":4},"hidden":false},
	  {"name":"own-int","ids":{"tmdb":5},"title_id":7},
	  {"name":"own-zero","ids":{"tmdb":6},"title_id":0},
	  {"name":"own-neg","ids":{"tmdb":7},"title_id":-3},
	  {"name":"own-bool","ids":{"tmdb":8},"title_id":true},
	  {"name":"own-str","ids":{"tmdb":9},"title_id":"abc"},
	  {"name":"own-empty","ids":{"tmdb":10},"title_id":""},
	  {"name":"own-float","ids":{"tmdb":11},"title_id":3.0},
	  {"name":"own-null","ids":{"tmdb":12},"title_id":null},
	  {"name":"owned-on","ids":{"tmdb":13},"owned_on":["plex"]},
	  {"name":"owned-on-empty","ids":{"tmdb":14},"owned_on":[]},
	  {"name":"asked","ids":{"tmdb":15},"ask":{"state":"asked"}},
	  {"name":"declined","ids":{"tmdb":16},"ask":{"state":"turned_down"}},
	  {"name":"ask-bad","ids":{"tmdb":17},"ask":{"state":"zzz"}}
	]}`
	got := srchParse(t, "movie", body)
	marks := map[string]string{}
	var ids []string
	if got != nil {
		for _, e := range got.Entries {
			marks[e.ID], ids = e.Title.Mark, append(ids, e.ID)
		}
	}
	wantIDs := []string{"movie:2", "movie:3", "movie:4", "movie:5", "movie:6", "movie:7", "movie:8", "movie:9", "movie:10", "movie:11",
		"movie:12", "movie:13", "movie:14", "movie:15", "movie:16", "movie:17"}
	if !slices.Equal(ids, wantIDs) {
		t.Fatalf("ids %v, want %v (only hidden:true is dropped)", ids, wantIDs)
	}
	wantMark := map[string]string{"movie:5": "available", "movie:9": "available", "movie:13": "available", "movie:15": "requested",
		"movie:16": "declined"}
	for _, id := range wantIDs {
		if marks[id] != wantMark[id] {
			t.Errorf("%s: mark %q, want %q", id, marks[id], wantMark[id])
		}
	}
}

func TestSearchParserKeepsTheFirstCopyAndTwentyTitles(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"shows":[{"name":"First","ids":{"tmdb":1}},{"name":"Copy","ids":{"tmdb":1}}`)
	for n := 2; n <= 40; n++ {
		b.WriteString(`,{"name":"Show ` + strings.Repeat("x", 1) + `","ids":{"tmdb":` + srchItoa(n) + `}}`)
		if n == 5 {
			b.WriteString(`,{"name":"Later copy","ids":{"tmdb":2}}`)
		}
	}
	b.WriteString(`]}`)
	got := srchParse(t, "show", b.String())
	if got == nil || len(got.Entries) != ItemCap {
		t.Fatalf("%v entries, want %d", got, ItemCap)
	}
	if got.Entries[0].Title.Title != "First" || got.Entries[1].ID != "show:2" || got.Entries[1].Title.Title != "Show x" {
		t.Errorf("first copies not kept: %q %q", got.Entries[0].Title.Title, got.Entries[1].Title.Title)
	}
	if last := got.Entries[ItemCap-1].ID; last != "show:20" {
		t.Errorf("last kept is %s, want show:20", last)
	}
}

func TestSearchParserCopiesOnlyAllowlistedFields(t *testing.T) {
	body := `{"movies":[{"name":"Dune","overview":"Spice.","year":2021,"genres":["SF","Drama","Epic","Four"],
	  "poster":"https://image.tmdb.org/t/p/w500/p1.jpg","backdrop":"/api/v1/artwork/tmdb/w780/b1.jpg",
	  "ids":{"tmdb":438631,"imdb":"tt1160419","tvdb":9},"title_id":4,
	  "card_art":"https://image.tmdb.org/t/p/w780/c.jpg","card_logo":"https://image.tmdb.org/t/p/w500/l.png","art_has_title":true,
	  "trailer_key":"YTKEY","fresh":{"kind":"new_season","text":"New"},"streaming":{"rank":1,"name":"Net"},
	  "path":"/data/media/dune","api_key":"hak_secret","url":"http://10.0.0.5:8989/x","download":{"client":"qb"}}]}`
	got := srchParse(t, "movie", body)
	if got == nil || len(got.Entries) != 1 {
		t.Fatalf("got %v", got)
	}
	e := got.Entries[0]
	want := Title{Title: "Dune", Kind: "movie", Summary: "Spice.", Year: 2021, Genres: []string{"SF", "Drama", "Epic"},
		Poster: "/img/t/w342/p1.jpg", Backdrop: "/img/t/w1280/b1.jpg", Mark: "available"}
	if e.ID != "movie:438631" || !srchSameTitle(e.Title, want) {
		t.Errorf("entry %s %+v, want %+v", e.ID, e.Title, want)
	}
	if e.Extra != (Extra{}) {
		t.Errorf("extra %+v, want none: a lookup carries no freshness, badge or rank", e.Extra)
	}
}

func TestSearchTopRanksExactNamesThenInterleaves(t *testing.T) {
	m := func(items ...string) []Entry {
		var out []Entry
		for i, name := range items {
			out = append(out, srchEntry("movie", i+1, name))
		}
		return out
	}
	s := func(items ...string) []Entry {
		var out []Entry
		for i, name := range items {
			out = append(out, srchEntry("show", i+1, name))
		}
		return out
	}
	many := func(kind string, n int) []Entry {
		var out []Entry
		for i := 1; i <= n; i++ {
			out = append(out, srchEntry(kind, i, "X"+srchItoa(i)))
		}
		return out
	}
	cases := []struct {
		name          string
		term          string
		movies, shows []Entry
		want          []string
	}{
		{"exact first, one per group, then interleave", "Dune", m("Dune Part Two", "DUNE", "Dune", "Dune 1984"), s("Dune: Prophecy", "dune", "Sandworms"),
			[]string{"movie:2", "show:2", "movie:1", "show:1", "movie:3", "show:3"}},
		{"without an exact name the groups alternate", "zzz", m("M1", "M2", "M3"), s("S1", "S2"),
			[]string{"movie:1", "show:1", "movie:2", "show:2", "movie:3"}},
		{"an exact hit does not cost its group a turn", "dune", m("Other", "Dune", "M3"), s("S4", "S5"),
			[]string{"movie:2", "movie:1", "show:1", "movie:3", "show:2"}},
		{"exact matching ignores case and surrounding space", "dUNE", m("Other", " Dune "), s("Z"), []string{"movie:2", "movie:1", "show:1"}},
		{"lowercase, not casefold", "strasse", m("x", "Straße"), s("y"), []string{"movie:1", "show:1", "movie:2"}},
		{"the term's own space is ignored", "  dune ", m("Other", "Dune"), s("Z"), []string{"movie:2", "movie:1", "show:1"}},
		{"a show may be the only exact hit", "dune", m("A", "B"), s("C", "Dune"), []string{"show:2", "movie:1", "show:1", "movie:2"}},
		{"both exact", "x", m("a", "x"), s("x", "b"), []string{"movie:2", "show:1", "movie:1", "show:2"}},
		{"six at most", "zzz", many("movie", 20), many("show", 20), []string{"movie:1", "show:1", "movie:2", "show:2", "movie:3", "show:3"}},
		{"an empty group", "zzz", m("A", "B", "C"), nil, []string{"movie:1", "movie:2", "movie:3"}},
		{"no groups", "zzz", nil, nil, []string{}},
		{"three letter lower-case i with dot", "i̇stanbul", m("İstanbul"), s("q"), []string{"movie:1", "show:1"}},
	}
	for _, c := range cases {
		got := searchTop(c.term, c.movies, c.shows)
		if !slices.Equal(srchEntryIDs(got), c.want) {
			t.Errorf("%s: %v, want %v", c.name, srchEntryIDs(got), c.want)
		}
	}
	// The inputs are not changed.
	movies := m("A", "Dune", "C")
	searchTop("dune", movies, nil)
	if got := srchEntryIDs(movies); !slices.Equal(got, []string{"movie:1", "movie:2", "movie:3"}) {
		t.Errorf("input reordered: %v", got)
	}
}

func srchRowIDs(r *SearchResponse) []string {
	out := []string{}
	for _, row := range r.Rows {
		out = append(out, row.ID)
	}
	return out
}

func srchRefIDs(row Row) []string {
	out := []string{}
	for _, it := range row.Items {
		out = append(out, it.ID)
	}
	return out
}

func TestSearchAllBuildsTopMoviesAndShowsRows(t *testing.T) {
	f := srchNewFake(t, map[string]string{
		"/api/v1/titles/lookup?term=Dune": srchLookup("movies", "Movie", 100, 4),
		"/api/v1/shows/lookup?term=Dune":  srchLookup("shows", "Show", 200, 3),
	})
	f.fetched["/api/v1/titles/lookup?term=Dune"] = srchBase.Add(-90 * time.Second)
	resp, body, err := Search("all", "Dune%20%20", srchLabel(), f.load)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 || len(f.calls[0]) != 2 {
		t.Fatalf("loader calls %v, want one call for both parts", f.calls)
	}
	label := srchLabel()
	if want := []string{label("movie", "Dune"), label("show", "Dune")}; !slices.Equal(f.calls[0], want) {
		t.Errorf("part names %v, want %v", f.calls[0], want)
	}
	if resp.SchemaVersion != 2 || resp.Type != "all" || resp.Q != "Dune" || resp.More || resp.Source != "live" ||
		resp.GeneratedAt != "2026-01-15T11:58:30Z" {
		t.Errorf("envelope %+v", resp)
	}
	if got := srchRowIDs(resp); len(got) != 3 {
		t.Fatalf("rows %v, want top, movies, shows", got)
	}
	top, movies, shows := resp.Rows[0], resp.Rows[1], resp.Rows[2]
	if top.Type != "search_top" || top.Layout != "poster" || top.Heading != "Top matches" ||
		movies.Type != "search_movies" || movies.Layout != "poster" || movies.Heading != "Movies" ||
		shows.Type != "search_shows" || shows.Layout != "poster" || shows.Heading != "TV Shows" {
		t.Errorf("row meta %+v %+v %+v", top.RowMeta, movies.RowMeta, shows.RowMeta)
	}
	if got := srchRefIDs(top); !slices.Equal(got, []string{"movie:100", "show:200", "movie:101", "show:201", "movie:102", "show:202"}) {
		t.Errorf("top %v", got)
	}
	if got := srchRefIDs(movies); !slices.Equal(got, []string{"movie:100", "movie:101", "movie:102", "movie:103"}) {
		t.Errorf("movies %v", got)
	}
	if got := srchRefIDs(shows); !slices.Equal(got, []string{"show:200", "show:201", "show:202"}) {
		t.Errorf("shows %v", got)
	}
	if len(resp.Titles) != 7 {
		t.Errorf("%d titles, want the 7 listed", len(resp.Titles))
	}
	if ids := []string{top.ID, movies.ID, shows.ID}; ids[0] == ids[1] || ids[1] == ids[2] || ids[0] == "" {
		t.Errorf("row ids %v", ids)
	}
	if !resp.NoStore() {
		t.Error("a search answer may be cached")
	}
	obj := srchObject(t, body)
	for _, key := range []string{"schema_version", "generated_at", "source", "type", "q", "titles", "rows", "more"} {
		if _, ok := obj[key]; !ok {
			t.Errorf("answer has no %q", key)
		}
	}
	if len(obj) != 8 {
		t.Errorf("answer has %d keys: %v", len(obj), obj)
	}
}

func TestSearchScopeSelectsTheGroupsAsked(t *testing.T) {
	bodies := map[string]string{srchMoviePath: srchLookup("movies", "Movie", 1, 2), srchShowPath: srchLookup("shows", "Show", 5, 2)}
	for _, c := range []struct {
		kind string
		rows []string
		call int
	}{{"movies", []string{"search_movies"}, 1}, {"shows", []string{"search_shows"}, 1}} {
		f := srchNewFake(t, bodies)
		resp, _, err := Search(c.kind, "dune", srchLabel(), f.load)
		if err != nil || len(f.calls) != 1 || len(f.calls[0]) != c.call {
			t.Fatalf("%s: err %v calls %v", c.kind, err, f.calls)
		}
		var types []string
		for _, r := range resp.Rows {
			types = append(types, r.Type)
		}
		if !slices.Equal(types, c.rows) || resp.Type != c.kind {
			t.Errorf("%s: rows %v type %q", c.kind, types, resp.Type)
		}
	}
	// The top row needs both groups to have a hit.
	f := srchNewFake(t, map[string]string{srchMoviePath: srchLookup("movies", "Movie", 1, 2), srchShowPath: `{"shows":[]}`})
	resp, _, err := Search("all", "dune", srchLabel(), f.load)
	if err != nil || len(resp.Rows) != 1 || resp.Rows[0].Type != "search_movies" || resp.Source != "live" {
		t.Errorf("movies only: %v %+v", err, resp)
	}
	f = srchNewFake(t, map[string]string{srchMoviePath: `{"movies":null}`, srchShowPath: srchLookup("shows", "Show", 5, 1)})
	resp, _, err = Search("all", "dune", srchLabel(), f.load)
	if err != nil || len(resp.Rows) != 1 || resp.Rows[0].Type != "search_shows" {
		t.Errorf("shows only: %v %+v", err, resp)
	}
}

func TestSearchNothingFoundIsAnAnswerWithEmptyCollections(t *testing.T) {
	f := srchNewFake(t, map[string]string{srchMoviePath: `{"movies":[]}`, srchShowPath: `{"shows":null}`})
	resp, body, err := Search("all", "dune", srchLabel(), f.load)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"rows":[]`) || !strings.Contains(string(body), `"titles":{}`) || resp.Source != "live" {
		t.Errorf("%s", body)
	}
}

func TestSearchMissingAndStaleParts(t *testing.T) {
	// One part missing: partial, dated by the one that came.
	f := srchNewFake(t, map[string]string{srchShowPath: srchLookup("shows", "Show", 5, 2)})
	f.fetched[srchShowPath] = srchBase.Add(time.Hour)
	resp, _, err := Search("all", "dune", srchLabel(), f.load)
	if err != nil || resp.Source != "partial" || resp.GeneratedAt != "2026-01-15T13:00:00Z" || len(resp.Rows) != 1 {
		t.Errorf("show only: %v %+v", err, resp)
	}
	// An unparseable body is a hole too.
	f = srchNewFake(t, map[string]string{srchMoviePath: `{"movies":"x"}`, srchShowPath: srchLookup("shows", "Show", 5, 2)})
	if resp, _, err = Search("all", "dune", srchLabel(), f.load); err != nil || resp.Source != "partial" {
		t.Errorf("hole: %v %+v", err, resp)
	}
	// Stale beats partial and live; the oldest part dates the answer.
	f = srchNewFake(t, map[string]string{srchMoviePath: srchLookup("movies", "M", 1, 1), srchShowPath: srchLookup("shows", "S", 5, 1)})
	f.stale[srchShowPath] = true
	f.fetched[srchShowPath] = srchBase.Add(-time.Hour)
	if resp, _, err = Search("all", "dune", srchLabel(), f.load); err != nil || resp.Source != "stale" || resp.GeneratedAt != "2026-01-15T11:00:00Z" {
		t.Errorf("stale: %v %+v", err, resp)
	}
	f = srchNewFake(t, map[string]string{srchMoviePath: srchLookup("movies", "M", 1, 1)})
	f.stale[srchMoviePath] = true
	if resp, _, err = Search("all", "dune", srchLabel(), f.load); err != nil || resp.Source != "stale" {
		t.Errorf("stale and partial: %v %+v", err, resp)
	}
	// Only the group asked for counts: movies alone is whole, not partial.
	f = srchNewFake(t, map[string]string{srchMoviePath: srchLookup("movies", "M", 1, 1)})
	if resp, _, err = Search("movies", "dune", srchLabel(), f.load); err != nil || resp.Source != "live" {
		t.Errorf("movies: %v %+v", err, resp)
	}
}

func TestSearchWithoutAnyPartIsUnavailable(t *testing.T) {
	for _, bodies := range []map[string]string{{}, {srchMoviePath: `[]`, srchShowPath: `{"shows":{}}`}} {
		f := srchNewFake(t, bodies)
		resp, body, err := Search("all", "dune", srchLabel(), f.load)
		if !errors.Is(err, ErrUnavailable) || resp != nil || body != nil {
			t.Errorf("%v: %v %v %q", bodies, resp, err, body)
		}
	}
}

func TestSearchIgnoresPartsItCannotUse(t *testing.T) {
	label := srchLabel()
	bad := func(specs []Spec) map[string]Part {
		return map[string]Part{
			label("movie", "dune"): {Fetched: srchBase, Value: Absent{}},
			label("show", "dune"):  {Fetched: srchBase, Value: &Building{}},
			"search show other":    {Fetched: srchBase, Value: &SearchResult{}},
		}
	}
	if resp, _, err := Search("all", "dune", label, bad); !errors.Is(err, ErrUnavailable) {
		t.Errorf("%v %+v, want ErrUnavailable", err, resp)
	}
	typed := func(specs []Spec) map[string]Part {
		return map[string]Part{label("movie", "dune"): {Fetched: srchBase, Value: (*SearchResult)(nil)}}
	}
	if resp, _, err := Search("movies", "dune", label, typed); !errors.Is(err, ErrUnavailable) {
		t.Errorf("nil result: %v %+v, want ErrUnavailable", err, resp)
	}
	if resp, _, err := Search("movies", "dune", label, func([]Spec) map[string]Part { return nil }); !errors.Is(err, ErrUnavailable) {
		t.Errorf("nil map: %v %+v, want ErrUnavailable", err, resp)
	}
}

func TestSearchRefusesBeforeAskingAnything(t *testing.T) {
	asked := false
	load := func([]Spec) map[string]Part { asked = true; return nil }
	for _, c := range []struct {
		kind, raw string
		label     SearchLabeler
		want      error
	}{
		{"all", "%C3%28", srchLabel(), text.ErrBadTerm}, {"all", "a", srchLabel(), text.ErrBadTerm}, {"all", "%20%20", srchLabel(), text.ErrBadTerm},
		{"people", "dune", srchLabel(), ErrBadType}, {"", "dune", srchLabel(), ErrBadType}, {"all", "dune", nil, ErrNoLabeler},
	} {
		if resp, body, err := Search(c.kind, c.raw, c.label, load); !errors.Is(err, c.want) || resp != nil || body != nil {
			t.Errorf("%s %q: %v %q", c.kind, c.raw, err, body)
		}
	}
	if asked {
		t.Error("the loader was asked for a request that is refused")
	}
}

// srchBig is a lookup of n titles whose summaries are long, so that the answer is large.
func srchBig(key, prefix string, first, n int) string {
	var b strings.Builder
	b.WriteString(`{"` + key + `":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"name":"%s %d","overview":"%s","year":2020,"genres":["A","B","C"],"poster":"https://image.tmdb.org/t/p/w500/p%d.jpg","ids":{"tmdb":%d}}`,
			prefix, i+1, strings.Repeat("word ", 70), first+i, first+i)
	}
	b.WriteString(`]}`)
	return b.String()
}

// srchTruncated is the response with count items per row and only their titles: what a limit that fits
// exactly count items per row must give.
func srchTruncated(r SearchResponse, count int) SearchResponse {
	rows := make([]Row, len(r.Rows))
	used := map[string]bool{}
	for i, row := range r.Rows {
		row.Items = row.Items[:min(count, len(row.Items))]
		for _, it := range row.Items {
			used[it.ID] = true
		}
		rows[i] = row
	}
	titles := Titles{}
	for id, title := range r.Titles {
		if used[id] {
			titles[id] = title
		}
	}
	r.Rows, r.Titles = rows, titles
	if r.Source == "live" {
		r.Source = "partial"
	}
	return r
}

func TestSearchTrimsItemsPerRowToTheLimitAndKeepsEveryRow(t *testing.T) {
	bodies := map[string]string{srchMoviePath: srchBig("movies", "Movie", 1000, 20), srchShowPath: srchBig("shows", "Show", 2000, 20)}
	full, fullBody, err := searchWithin("all", "dune", srchLabel(), srchNewFake(t, bodies).load, 1<<30)
	if err != nil || full.Source != "live" || len(fullBody) < 15000 {
		t.Fatalf("full answer: %v %d bytes %s", err, len(fullBody), full.Source)
	}
	// Exactly at the limit nothing is dropped; one byte under, the answer is trimmed and partial.
	same, sameBody, err := searchWithin("all", "dune", srchLabel(), srchNewFake(t, bodies).load, len(fullBody))
	if err != nil || same.Source != "live" || !bytes.Equal(sameBody, fullBody) {
		t.Errorf("limit = size: %v %s", err, same.Source)
	}
	for _, limit := range []int{len(fullBody) - 1, len(fullBody) * 9 / 10, len(fullBody) / 2, len(fullBody) / 4, len(fullBody) / 10} {
		got, body, err := searchWithin("all", "dune", srchLabel(), srchNewFake(t, bodies).load, limit)
		if err != nil || len(body) > limit {
			t.Fatalf("limit %d: %v, %d bytes", limit, err, len(body))
		}
		if got.Source != "partial" || len(got.Rows) != 3 {
			t.Errorf("limit %d: source %s, %d rows", limit, got.Source, len(got.Rows))
		}
		count := len(got.Rows[1].Items)
		for _, row := range got.Rows {
			if len(row.Items) != min(count, len(srchRefsOf(full, row.ID))) || len(row.Items) == 0 {
				t.Errorf("limit %d: row %s keeps %d items, want %d", limit, row.Type, len(row.Items), count)
			}
		}
		// Maximal: one more item per row would not fit.
		if count < ItemCap-1 {
			more := srchTruncated(*full, count+1)
			if n, _ := contract.Size(&more); n <= limit {
				t.Errorf("limit %d: %d items per row kept, but %d fit (%d bytes)", limit, count, count+1, n)
			}
		}
		want := srchTruncated(*full, count)
		if wantBody, _ := contract.Encode(&want); !bytes.Equal(body, wantBody) {
			t.Errorf("limit %d: trimmed answer is not the first %d items of each row with only their titles", limit, count)
		}
		ids := map[string]bool{}
		for _, row := range got.Rows {
			for _, it := range row.Items {
				ids[it.ID] = true
			}
		}
		if len(got.Titles) != len(ids) {
			t.Errorf("limit %d: %d titles for %d listed", limit, len(got.Titles), len(ids))
		}
	}
	// A limit nothing fits in still keeps one item of each row.
	tiny, body, err := searchWithin("all", "dune", srchLabel(), srchNewFake(t, bodies).load, 10)
	if err != nil || tiny.Source != "partial" || len(tiny.Rows) != 3 || len(tiny.Rows[0].Items) != 1 || len(tiny.Rows[2].Items) != 1 || len(body) <= 10 {
		t.Errorf("tiny limit: %v %v %d", err, tiny, len(body))
	}
	// Stale and partial answers keep their source when trimmed; a trimmed live one becomes partial.
	f := srchNewFake(t, bodies)
	f.stale[srchShowPath] = true
	if got, _, err := searchWithin("all", "dune", srchLabel(), f.load, len(fullBody)/2); err != nil || got.Source != "stale" {
		t.Errorf("trimmed stale: %v %v", err, got)
	}
	f = srchNewFake(t, map[string]string{srchMoviePath: bodies[srchMoviePath]})
	if got, _, err := searchWithin("all", "dune", srchLabel(), f.load, 5000); err != nil || got.Source != "partial" {
		t.Errorf("trimmed partial: %v %v", err, got)
	}
}

func srchRefsOf(r *SearchResponse, id string) []Ref {
	for _, row := range r.Rows {
		if row.ID == id {
			return row.Items
		}
	}
	return nil
}

func TestSearchNeverSendsMoreThanTheCapEvenWithEscapedText(t *testing.T) {
	// U+2028 is six bytes once escaped. These 40 titles are over 90 KiB as Go writes them, though each text
	// is within the unit caps.
	spaced := func(pairs int) string { return strings.Repeat(`x\u2028`, pairs) }
	build := func(key string, first int) string {
		var b strings.Builder
		b.WriteString(`{"` + key + `":[`)
		for i := 0; i < 20; i++ {
			if i > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, `{"name":"%s","overview":"%s","genres":["%s","%s","%s"],"poster":"https://image.tmdb.org/t/p/w500/%s.jpg",`+
				`"backdrop":"https://image.tmdb.org/t/p/w500/%s.jpg","ids":{"tmdb":%d}}`,
				spaced(100), spaced(160), spaced(12), spaced(12), spaced(12), strings.Repeat("p", 70), strings.Repeat("b", 70), first+i)
		}
		b.WriteString(`]}`)
		return b.String()
	}
	bodies := map[string]string{srchMoviePath: build("movies", 1), srchShowPath: build("shows", 100)}
	_, whole, err := searchWithin("all", "dune", srchLabel(), srchNewFake(t, bodies).load, 1<<30)
	if err != nil || len(whole) <= SearchBytes {
		t.Fatalf("the untrimmed answer is %d bytes: not over the %d cap", len(whole), SearchBytes)
	}
	resp, body, err := Search("all", "dune", srchLabel(), srchNewFake(t, bodies).load)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) > SearchBytes || len(body) < SearchBytes*3/4 || resp.Source != "partial" || len(resp.Rows) != 3 {
		t.Errorf("%d bytes (cap %d), source %s, %d rows", len(body), SearchBytes, resp.Source, len(resp.Rows))
	}
	if SearchBytes != 92160 {
		t.Errorf("SearchBytes = %d, want 92160", SearchBytes)
	}
}
