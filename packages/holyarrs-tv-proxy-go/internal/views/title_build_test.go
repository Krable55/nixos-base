package views

import (
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

func ttlTitle(t testing.TB, kind, ident string, f *ttlFake) (*TitleResponse, []byte, error) {
	t.Helper()
	return TitlePage(kind, ident, ttlLabel(), f.load)
}

func ttlIDs(rows any) []string {
	var out []string
	for _, r := range rows.([]any) {
		out = append(out, ttlAt(r, "id").(string))
	}
	return out
}

func TestTitleMovieAnswerHasTheContractShape(t *testing.T) {
	f := ttlNewFake(ttlRoutes(t))
	resp, body, err := ttlTitle(t, "movie", "501", f)
	if err != nil {
		t.Fatal(err)
	}
	m := ttlBody(t, body)
	wantKeys := []string{"backdrops", "budget", "cast", "certification", "countries", "crew", "generated_at", "id", "language", "library", "logo",
		"members", "source", "tagline", "title", "released", "revenue", "reviews", "rows", "runtime", "schema_version", "scores", "status", "studios",
		"titles", "trailers", "type"}
	got := ttlKeys(m)
	want := append([]string(nil), wantKeys...)
	sortStrings(want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("keys %v, want %v", got, want)
	}
	if ttlAt(m, "schema_version").(interface{ String() string }).String() != "2" || m["source"] != "live" || m["type"] != "movie" || m["id"] != "movie:501" ||
		m["generated_at"] != "2026-01-15T12:00:00Z" {
		t.Errorf("envelope: %v %v %v %v %v", m["schema_version"], m["source"], m["type"], m["id"], m["generated_at"])
	}
	if ttlAt(m, "title", "title") != "Example Film" || ttlAt(m, "title", "kind") != "movie" || ttlAt(m, "title", "mark") != "available" {
		t.Errorf("title %v", m["title"])
	}
	if !reflect.DeepEqual(ttlIDs(m["rows"]), []string{"similar", "more_from", "more_with"}) {
		t.Errorf("rows %v", ttlIDs(m["rows"]))
	}
	for i, c := range []struct{ typ, layout, heading, subtitle string }{
		{"similar", "wide", "More like this", ""}, {"more_from", "wide", "More from Example Maker", "Director"},
		{"more_with", "wide", "More with Example Person 1", "Lead actor · plays Lead Part"}} {
		row := ttlAt(m, "rows", i)
		sub, _ := ttlAt(row, "subtitle").(string)
		if ttlAt(row, "type") != c.typ || ttlAt(row, "layout") != c.layout || ttlAt(row, "heading") != c.heading || sub != c.subtitle {
			t.Errorf("row %d: %v", i, row)
		}
	}
	var items [][]string
	for i := 0; i < 3; i++ {
		var ids []string
		for _, it := range ttlAt(m, "rows", i, "items").([]any) {
			ids = append(ids, ttlAt(it, "id").(string))
		}
		items = append(items, ids)
	}
	if want := [][]string{{"movie:502", "show:603"}, {"movie:700", "movie:701", "movie:702", "movie:703"}, {"movie:801"}}; !reflect.DeepEqual(items, want) {
		t.Errorf("row items %v, want %v", items, want)
	}
	if n := len(m["titles"].(map[string]any)); n != 7 {
		t.Errorf("%d titles, want the 7 listed: %v", n, ttlKeys(m["titles"].(map[string]any)))
	}
	if ttlAt(m, "scores", 0, "source") != "imdb" || ttlAt(m, "scores", 1, "source") != "rt_critics" {
		t.Errorf("scores %v", m["scores"])
	}
	if ttlAt(m, "members", "value").(interface{ String() string }).String() != "7.1" {
		t.Errorf("members %v", m["members"])
	}
	lib := m["library"].(map[string]any)
	if !reflect.DeepEqual(ttlKeys(lib), []string{"keep_up_to_date", "quality", "rules", "size_bytes"}) || lib["quality"] != "HD" || lib["rules"] != "Standard" || lib["keep_up_to_date"] != true {
		t.Errorf("library %v", lib)
	}
	if ttlAt(m, "reviews", 0, "author") != "Example Reviewer" || len(m["reviews"].([]any)) != 1 {
		t.Errorf("reviews %v", m["reviews"])
	}
	if resp.ID != "movie:501" || resp.Source != "live" {
		t.Errorf("typed answer %+v", resp.ID)
	}
	if _, has := m["seasons"]; has {
		t.Errorf("a movie has no seasons")
	}
	for _, leak := range []string{"SENTINEL", "yt1", "yt2", "folder", "never_add", "streaming", "state_label", "similar_note", "tmdb_id"} {
		if strings.Contains(string(body), leak) {
			t.Errorf("%q is in the answer", leak)
		}
	}
}

func TestTitleShowAnswerHasSeasonsAndTheLibraryCounts(t *testing.T) {
	f := ttlNewFake(ttlRoutes(t))
	_, body, err := ttlTitle(t, "show", "601", f)
	if err != nil {
		t.Fatal(err)
	}
	m := ttlBody(t, body)
	if m["id"] != "show:601" || m["type"] != "show" || ttlAt(m, "seasons", 1, "year").(interface{ String() string }).String() != "2026" {
		t.Errorf("show answer %v", m)
	}
	lib := m["library"].(map[string]any)
	if lib["network"] != "Example Network" || ttlAt(lib, "seasons", 0, "in_library").(interface{ String() string }).String() != "2" {
		t.Errorf("show library %v", lib)
	}
	// The show has nothing similar, so there is no first row.
	if !reflect.DeepEqual(ttlIDs(m["rows"]), []string{"more_from", "more_with"}) {
		t.Errorf("rows %v", ttlIDs(m["rows"]))
	}
	if ttlAt(m, "rows", 1, "heading") != "More with Example Person 4" || ttlAt(m, "rows", 1, "subtitle") != "Lead actor · plays Show Lead" {
		t.Errorf("more with %v", ttlAt(m, "rows", 1))
	}
	if ttlAt(m, "rows", 0, "subtitle") != "Director" {
		t.Errorf("more from uses the role the body names: %v", ttlAt(m, "rows", 0))
	}
	if ttlAt(m, "crew", 0, "role") != "creator" {
		t.Errorf("crew %v", m["crew"])
	}
}

func TestTitleAsksTheLoaderInTwoCallsInPythonsOrder(t *testing.T) {
	f := ttlNewFake(ttlRoutes(t))
	if _, _, err := ttlTitle(t, "movie", "501", f); err != nil {
		t.Fatal(err)
	}
	wantPaths := [][]string{{ttlMoviePath, "/api/v1/extras/movie/501", "/api/v1/metadata/movie/501/more-from", "/api/v1/metadata/movie/501/reviews"},
		{"/api/v1/people/1?role=actor&sort=popular&page_size=24&page=1", "/api/v1/titles/71"}}
	if !reflect.DeepEqual(f.paths, wantPaths) {
		t.Errorf("loader paths\n got %v\nwant %v", f.paths, wantPaths)
	}
	label := ttlLabel()
	wantNames := [][]string{{label("page", "movie", "501"), label("extras", "movie", "501"), label("more_from", "movie", "501"), label("reviews", "movie", "501")},
		{label("people", "movie", "501"), label("library", "movie", "501")}}
	if !reflect.DeepEqual(f.calls, wantNames) {
		t.Errorf("loader names %v, want %v", f.calls, wantNames)
	}
	for _, c := range []struct {
		name   string
		route  func(map[string]any)
		calls  int
		second []string
	}{
		{"no lead and no library id: one call", func(r map[string]any) {
			m := ttlObject(t, "movie", func(m map[string]any) { delete(m, "people"); delete(m, "title_id") })
			r[ttlMoviePath] = m
		}, 1, nil},
		{"only a lead", func(r map[string]any) {
			r[ttlMoviePath] = ttlObject(t, "movie", func(m map[string]any) { delete(m, "title_id") })
		}, 2, []string{"/api/v1/people/1?role=actor&sort=popular&page_size=24&page=1"}},
		{"only a library id", func(r map[string]any) {
			r[ttlMoviePath] = ttlObject(t, "movie", func(m map[string]any) { delete(m, "people") })
		}, 2, []string{"/api/v1/titles/71"}},
	} {
		routes := ttlRoutes(t)
		c.route(routes)
		f := ttlNewFake(routes)
		if _, _, err := ttlTitle(t, "movie", "501", f); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if len(f.calls) != c.calls || (c.calls == 2 && !reflect.DeepEqual(f.paths[1], c.second)) {
			t.Errorf("%s: calls %v", c.name, f.paths)
		}
	}
}

func TestTitleOnlyTheMainPartIsRequired(t *testing.T) {
	for _, drop := range []string{"/api/v1/extras/movie/501", "/api/v1/metadata/movie/501/more-from", "/api/v1/metadata/movie/501/reviews",
		"/api/v1/people/1?role=actor&sort=popular&page_size=24&page=1", "/api/v1/titles/71"} {
		routes := ttlRoutes(t)
		delete(routes, drop)
		_, body, err := ttlTitle(t, "movie", "501", ttlNewFake(routes))
		if err != nil {
			t.Fatalf("without %s: %v", drop, err)
		}
		if got := ttlBody(t, body)["source"]; got != "partial" {
			t.Errorf("without %s: source %v, want partial", drop, got)
		}
	}
	routes := ttlRoutes(t)
	for _, p := range []string{"/api/v1/extras/movie/501", "/api/v1/metadata/movie/501/more-from", "/api/v1/metadata/movie/501/reviews",
		"/api/v1/people/1?role=actor&sort=popular&page_size=24&page=1", "/api/v1/titles/71"} {
		delete(routes, p)
	}
	_, body, err := ttlTitle(t, "movie", "501", ttlNewFake(routes))
	if err != nil {
		t.Fatal(err)
	}
	m := ttlBody(t, body)
	if m["source"] != "partial" || len(m["rows"].([]any)) != 1 || ttlAt(m, "rows", 0, "id") != "similar" {
		t.Errorf("main alone: %v", m["source"])
	}
	for _, absent := range []string{"scores", "reviews"} {
		if _, has := m[absent]; has {
			t.Errorf("%s without its part", absent)
		}
	}
	// The page names a library id the Library did not answer for: the library is empty, with the page's quality.
	if lib, has := m["library"]; !has || !reflect.DeepEqual(lib, map[string]any{"quality": "HD"}) {
		t.Errorf("library %v, want only the page's quality", lib)
	}
	routes[ttlMoviePath] = ttlObject(t, "movie", func(m map[string]any) { delete(m, "quality") })
	_, body, _ = ttlTitle(t, "movie", "501", ttlNewFake(routes))
	if lib, has := ttlBody(t, body)["library"]; !has || !reflect.DeepEqual(lib, map[string]any{}) {
		t.Errorf("library %v, want {}", lib)
	}
	routes[ttlMoviePath] = ttlObject(t, "movie", func(m map[string]any) { delete(m, "title_id") })
	_, body, _ = ttlTitle(t, "movie", "501", ttlNewFake(routes))
	if _, has := ttlBody(t, body)["library"]; has {
		t.Errorf("no library id, no library")
	}
}

func TestTitleMissingUnavailableAndUnusableAreThreeAnswers(t *testing.T) {
	// 404: HolyArrs has no such title.
	f := ttlNewFake(ttlRoutes(t))
	f.missing[ttlMoviePath] = true
	if _, body, err := ttlTitle(t, "movie", "501", f); !errors.Is(err, ErrMissing) || body != nil {
		t.Errorf("missing: %v", err)
	}
	if len(f.calls) != 1 {
		t.Errorf("a missing page asks no more: %v", f.paths)
	}
	// Hidden by the key's owner: the same 404.
	routes := ttlRoutes(t)
	routes[ttlMoviePath] = ttlObject(t, "movie", func(m map[string]any) { m["hidden"] = true })
	if _, _, err := ttlTitle(t, "movie", "501", ttlNewFake(routes)); !errors.Is(err, ErrMissing) {
		t.Errorf("hidden: %v", err)
	}
	// An outage, an unusable body, the wrong title's body: 503.
	for name, mutate := range map[string]func(map[string]any){
		"no page": func(r map[string]any) { delete(r, ttlMoviePath) },
		"wrong kind": func(r map[string]any) {
			r[ttlMoviePath] = ttlObject(t, "movie", func(m map[string]any) { m["kind"] = "show" })
		},
		"wrong id": func(r map[string]any) {
			r[ttlMoviePath] = ttlObject(t, "movie", func(m map[string]any) { m["tmdb_id"] = "502" })
		},
		"no name": func(r map[string]any) {
			r[ttlMoviePath] = ttlObject(t, "movie", func(m map[string]any) { delete(m, "name") })
		},
		"not a page": func(r map[string]any) { r[ttlMoviePath] = ttlRaw(t, `[1,2]`) },
	} {
		routes := ttlRoutes(t)
		mutate(routes)
		if _, body, err := ttlTitle(t, "movie", "501", ttlNewFake(routes)); !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrMissing) || body != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A loader that answers the page with a value of another kind, or nothing, or an unkept one that is not Absent.
	for name, part := range map[string]Part{"building": {Fetched: ttlBase, Value: &Building{}}, "nil value": {Fetched: ttlBase},
		"scores as page": {Fetched: ttlBase, Value: &titleScores{}}, "typed nil page": {Fetched: ttlBase, Value: (*titleMain)(nil)}} {
		specs, _ := TitleSpecs("movie", "501", ttlLabel())
		load := func([]Spec) map[string]Part { return map[string]Part{specs[0].Name: part} }
		if _, _, err := TitlePage("movie", "501", ttlLabel(), load); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// 404 of an optional part is only a missing part.
	f = ttlNewFake(ttlRoutes(t))
	f.missing["/api/v1/extras/movie/501"] = true
	f.missing["/api/v1/titles/71"] = true
	if _, body, err := ttlTitle(t, "movie", "501", f); err != nil || ttlBody(t, body)["source"] != "partial" {
		t.Errorf("optional 404: %v", err)
	}
	// An Absent part of a loader that does not know TitleFinal: still only a missing part.
	specs, _ := TitleSpecs("movie", "501", ttlLabel())
	g := ttlNewFake(ttlRoutes(t))
	load := func(s []Spec) map[string]Part {
		out := g.load(s)
		out[specs[1].Name] = Part{Fetched: ttlBase, Value: Absent{}}
		return out
	}
	if _, body, err := TitlePage("movie", "501", ttlLabel(), load); err != nil || ttlBody(t, body)["source"] != "partial" || ttlBody(t, body)["scores"] != nil {
		t.Errorf("an Absent optional part: %v", err)
	}
	// Parts that are not what their spec makes are left out, and so is a part the loader invented.
	h := ttlNewFake(ttlRoutes(t))
	load = func(s []Spec) map[string]Part {
		out := h.load(s)
		for name, part := range out {
			if name == specs[2].Name {
				part.Value = &titleReviews{}
				out[name] = part
			}
		}
		out["invented"] = Part{Fetched: ttlBase.Add(-24 * time.Hour), Value: &titleScores{}, Stale: true}
		return out
	}
	if _, body, err := TitlePage("movie", "501", ttlLabel(), load); err != nil {
		t.Fatal(err)
	} else if m := ttlBody(t, body); m["source"] != "partial" || m["generated_at"] != "2026-01-15T12:00:00Z" {
		t.Errorf("a mistyped part counts as missing, an invented one is ignored: %v %v", m["source"], m["generated_at"])
	}
}

func TestTitleEnvelopeIsTheOldestPartAndStaleBeatsPartial(t *testing.T) {
	routes := ttlRoutes(t)
	f := ttlNewFake(routes)
	f.fetched["/api/v1/extras/movie/501"] = ttlBase.Add(-90 * time.Minute)
	f.fetched[ttlMoviePath] = ttlBase.Add(5 * time.Second)
	_, body, err := ttlTitle(t, "movie", "501", f)
	if err != nil {
		t.Fatal(err)
	}
	if m := ttlBody(t, body); m["generated_at"] != "2026-01-15T10:30:00Z" || m["source"] != "live" {
		t.Errorf("%v %v", m["generated_at"], m["source"])
	}
	f.stale["/api/v1/metadata/movie/501/reviews"] = true
	_, body, _ = ttlTitle(t, "movie", "501", f)
	if got := ttlBody(t, body)["source"]; got != "stale" {
		t.Errorf("source %v, want stale", got)
	}
	delete(routes, "/api/v1/titles/71")
	_, body, _ = ttlTitle(t, "movie", "501", f)
	if got := ttlBody(t, body)["source"]; got != "stale" {
		t.Errorf("stale and partial: %v, want stale", got)
	}
	// A part of the second call counts: the oldest of all of them stamps the answer.
	g := ttlNewFake(ttlRoutes(t))
	g.fetched["/api/v1/titles/71"] = ttlBase.Add(-time.Hour)
	g.stale["/api/v1/people/1?role=actor&sort=popular&page_size=24&page=1"] = true
	_, body, _ = ttlTitle(t, "movie", "501", g)
	if m := ttlBody(t, body); m["generated_at"] != "2026-01-15T11:00:00Z" || m["source"] != "stale" {
		t.Errorf("%v %v", m["generated_at"], m["source"])
	}
	// Whole seconds, in UTC, whatever the zone of the fetch time.
	h := ttlNewFake(ttlRoutes(t))
	for p := range h.raws {
		h.fetched[p] = time.Date(2026, 1, 15, 21, 0, 0, 999_000_000, time.FixedZone("x", 9*3600))
	}
	_, body, _ = ttlTitle(t, "movie", "501", h)
	if got := ttlBody(t, body)["generated_at"]; got != "2026-01-15T12:00:00Z" {
		t.Errorf("generated_at %v", got)
	}
}

func TestTitleRowsNeedTheirOwnConditions(t *testing.T) {
	rows := func(change func(map[string]any)) []string {
		routes := ttlRoutes(t)
		change(routes)
		_, body, err := ttlTitle(t, "movie", "501", ttlNewFake(routes))
		if err != nil {
			t.Fatal(err)
		}
		return ttlIDs(ttlBody(t, body)["rows"])
	}
	all := []string{"similar", "more_from", "more_with"}
	if got := rows(func(map[string]any) {}); !reflect.DeepEqual(got, all) {
		t.Fatalf("%v", got)
	}
	setMore := func(person, role string) func(map[string]any) {
		return func(r map[string]any) {
			r["/api/v1/metadata/movie/501/more-from"] = ttlObject(t, "more_from", func(m map[string]any) { m["person"], m["role"] = person, role })
		}
	}
	for _, c := range []struct {
		name   string
		change func(map[string]any)
		want   []string
	}{
		{"more from needs a person", setMore("", "director"), []string{"similar", "more_with"}},
		{"more from needs a role", setMore("P", "writer"), []string{"similar", "more_with"}},
		{"more from needs a private-free person", setMore("see http://x.test", "creator"), []string{"similar", "more_with"}},
		{"a creator", setMore("P", "creator"), all},
		{"more from needs titles", func(r map[string]any) {
			r["/api/v1/metadata/movie/501/more-from"] = ttlObject(t, "more_from", func(m map[string]any) { m["items"] = []any{} })
		}, []string{"similar", "more_with"}},
		{"more with needs people", func(r map[string]any) {
			r["/api/v1/people/1?role=actor&sort=popular&page_size=24&page=1"] = ttlObject(t, "people", func(m map[string]any) { m["known_for"], m["movies"] = []any{}, []any{} })
		}, []string{"similar", "more_from"}},
		{"similar is first and needs titles", func(r map[string]any) {
			r[ttlMoviePath] = ttlObject(t, "movie", func(m map[string]any) { m["similar"] = []any{} })
		}, []string{"more_from", "more_with"}},
		{"no lead, no more with", func(r map[string]any) {
			r[ttlMoviePath] = ttlObject(t, "movie", func(m map[string]any) {
				for _, p := range m["people"].([]any) {
					delete(p.(map[string]any), "id")
				}
			})
		}, []string{"similar", "more_from"}},
	} {
		if got := rows(c.change); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: rows %v, want %v", c.name, got, c.want)
		}
	}
	// A lead without a character is "Lead actor" alone.
	routes := ttlRoutes(t)
	routes[ttlMoviePath] = ttlObject(t, "movie", func(m map[string]any) {
		for _, p := range m["people"].([]any) {
			delete(p.(map[string]any), "character")
		}
	})
	_, body, _ := ttlTitle(t, "movie", "501", ttlNewFake(routes))
	if got := ttlAt(ttlBody(t, body), "rows", 2, "subtitle"); got != "Lead actor" {
		t.Errorf("subtitle %v", got)
	}
}

func TestTitleOwnTitleIsNeverInATitlesRowAndRowsShareTitles(t *testing.T) {
	routes := ttlRoutes(t)
	routes[ttlMoviePath] = ttlObject(t, "movie", func(m map[string]any) {
		m["similar"] = ttlRaw(t, `[{"tmdb_id":"700","kind":"movie","name":"Seven hundred","fresh":{"kind":"coming","text":"Soon"}},{"tmdb_id":"700","kind":"movie","name":"Again","overview":"later"}]`)
	})
	_, body, err := ttlTitle(t, "movie", "501", ttlNewFake(routes))
	if err != nil {
		t.Fatal(err)
	}
	m := ttlBody(t, body)
	if ttlAt(m, "titles", "movie:700", "title") != "Seven hundred" || ttlAt(m, "titles", "movie:700", "summary") != "later" {
		t.Errorf("a later copy fills only what the first lacked (an empty summary): %v", ttlAt(m, "titles", "movie:700"))
	}
	if ttlAt(m, "rows", 0, "items", 0, "fresh", "kind") != "coming" || ttlAt(m, "rows", 0, "items", 1, "fresh") != nil {
		t.Errorf("fresh stays with its listing: %v", ttlAt(m, "rows", 0, "items"))
	}
	if _, has := ttlAt(m, "titles").(map[string]any)["movie:501"]; has {
		t.Errorf("the title itself is not in titles")
	}
}

func TestTitleBoundaryRefusesBeforeTheLoaderIsAsked(t *testing.T) {
	hole := func(specs []Spec) map[string]Part { t.Fatalf("loader asked for %v", specs); return nil }
	for _, c := range []struct {
		kind, ident string
		want        error
	}{
		{"film", "501", ErrBadKind}, {"", "501", ErrBadKind}, {"Movie", "501", ErrBadKind}, {"movies", "501", ErrBadKind},
		{"movie", "", ErrBadID}, {"movie", "0", ErrBadID}, {"movie", "01", ErrBadID}, {"movie", "1234567890123456789", ErrBadID},
		{"movie", "501\n", ErrBadID}, {"show", "٥٠١", ErrBadID}, {"show", "5.0", ErrBadID},
	} {
		if _, body, err := TitlePage(c.kind, c.ident, ttlLabel(), hole); !errors.Is(err, c.want) || body != nil {
			t.Errorf("TitlePage(%q,%q): %v, want %v", c.kind, c.ident, err, c.want)
		}
	}
	if _, _, err := TitlePage("movie", "501", nil, hole); !errors.Is(err, ErrNoLabeler) {
		t.Errorf("nil labeler: %v", err)
	}
	if _, _, err := TitlePage("movie", "501", ttlLabel(), nil); !errors.Is(err, ErrUnavailable) {
		t.Errorf("nil loader: %v", err)
	}
}

func TestTitleBuildingDoesNotChangeTheCachedParts(t *testing.T) {
	f := ttlNewFake(ttlRoutes(t))
	kept := map[string]Part{}
	load := func(specs []Spec) map[string]Part {
		out := f.load(specs)
		for k, v := range out {
			kept[k] = v
		}
		return out
	}
	_, first, err := TitlePage("movie", "501", ttlLabel(), load)
	if err != nil {
		t.Fatal(err)
	}
	again := func(specs []Spec) map[string]Part {
		out := map[string]Part{}
		for _, s := range specs {
			if p, ok := kept[s.Name]; ok {
				out[s.Name] = p
			}
		}
		return out
	}
	for i := 0; i < 3; i++ {
		if _, body, err := TitlePage("movie", "501", ttlLabel(), again); err != nil || string(body) != string(first) {
			t.Fatalf("rebuild %d from the same parts differs (%v):\n%s\n%s", i, err, first, body)
		}
	}
	lib := kept[ttlLabel()("library", "movie", "501")].Value.(*TitleLibrary)
	if lib.Quality != "" {
		t.Errorf("the page's quality was written into the cached library: %+v", lib)
	}
}

func sortStrings(s []string) { sort.Strings(s) }
