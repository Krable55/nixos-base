package views

import (
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func ttlSeasonSpecs(t testing.TB, ident string, wanted int, titleID int64) (Spec, *Spec) {
	t.Helper()
	season := seasonSpec(ident, wanted, ttlLabel())
	if titleID == 0 {
		return season, nil
	}
	files := seasonFilesSpec(ident, wanted, titleID, ttlLabel())
	return season, &files
}

func TestSeasonSpecsAreTheSeasonAndItsFiles(t *testing.T) {
	label := ttlLabel()
	season, files := ttlSeasonSpecs(t, "601", 1, 72)
	if season.Name != label("season 1", "show", "601") || season.Path != "/api/v1/metadata/show/601/seasons/1" {
		t.Errorf("season spec %+v", season)
	}
	if files.Name != label("files 1", "show", "601") || files.Path != "/api/v1/titles/72/episodes?season=1&files=1" {
		t.Errorf("files spec %+v", files)
	}
	s0, f0 := ttlSeasonSpecs(t, "123456789012345678", 0, 1000000000000000)
	if s0.Name != label("season 0", "show", "123456789012345678") || s0.Path != "/api/v1/metadata/show/123456789012345678/seasons/0" ||
		f0.Path != "/api/v1/titles/1000000000000000/episodes?season=0&files=1" {
		t.Errorf("season 0 specs %+v %+v", s0, f0)
	}
	if !TitleFinal(season.Path) || TitleFinal(files.Path) {
		t.Errorf("the season is final; the files are not")
	}
	if season.Parse == nil || files.Parse == nil {
		t.Errorf("specs need parsers")
	}
}

func ttlEpisodes(t testing.TB, wanted int, raw any) *seasonEpisodes {
	t.Helper()
	season, _ := ttlSeasonSpecs(t, "601", wanted, 0)
	got, _ := season.Parse(raw).(*seasonEpisodes)
	return got
}

func ttlFiles(t testing.TB, wanted int, raw any) *seasonFiles {
	t.Helper()
	_, files := ttlSeasonSpecs(t, "601", wanted, 72)
	got, _ := files.Parse(raw).(*seasonFiles)
	return got
}

func TestSeasonEpisodesAreAllowlistedAndInUpstreamOrder(t *testing.T) {
	got := ttlEpisodes(t, 1, ttlFixture(t, "season"))
	if got == nil || len(got.list) != 3 {
		t.Fatalf("episodes %+v", got)
	}
	want := SeasonEpisode{Number: 2, Title: "Example Episode 2", Runtime: 52, Aired: "2026-11-24", Still: "/img/t/w780/s2.jpg", Summary: "Example."}
	if got.list[1] != want {
		t.Errorf("episode 2 %+v, want %+v", got.list[1], want)
	}
	parse := func(body string) []SeasonEpisode {
		e := ttlEpisodes(t, 1, ttlRaw(t, body))
		if e == nil {
			return nil
		}
		return append([]SeasonEpisode{}, e.list...)
	}
	if got := parse(`{"season":1,"episodes":[
	  {"number":5,"name":"Five"},{"number":2,"name":"Two"},{"number":5,"name":"Five again"},{"number":0,"name":"Zero"},{"number":9999,"name":"Last"},
	  {"number":10000,"name":"Past"},{"number":-1,"name":"Neg"},{"number":"3","name":"Str"},{"number":3.0,"name":"Float"},{"number":true,"name":"Bool"},
	  {"name":"None"},"x",null,7,[]]}`); !reflect.DeepEqual(got, []SeasonEpisode{{Number: 5, Title: "Five"}, {Number: 2, Title: "Two"}, {Number: 0, Title: "Zero"}, {Number: 9999, Title: "Last"}}) {
		t.Errorf("numbers and duplicates: %+v", got)
	}
	var many []string
	for i := 0; i < 210; i++ {
		many = append(many, `{"number":`+strconv.Itoa(i)+`}`)
	}
	if got := parse(`{"season":1,"episodes":[` + strings.Join(many, ",") + `]}`); len(got) != 200 || got[199].Number != 199 {
		t.Errorf("%d episodes, want the first 200", len(got))
	}
	// A repeat of a number that came before the cap is dropped as a repeat, and the cap counts distinct numbers.
	if got := parse(`{"season":1,"episodes":[` + strings.Join(many[:200], ",") + `,{"number":3,"name":"late"},{"number":500}]}`); len(got) != 200 || got[3].Title != "" {
		t.Errorf("at the cap: %d episodes, number 3 is %+v", len(got), got[3])
	}
	for _, c := range []struct {
		fields string
		check  func(SeasonEpisode) bool
		name   string
	}{
		{`"runtime":1`, func(e SeasonEpisode) bool { return e.Runtime == 1 }, "runtime 1"},
		{`"runtime":2000`, func(e SeasonEpisode) bool { return e.Runtime == 2000 }, "runtime 2000"},
		{`"runtime":2001`, func(e SeasonEpisode) bool { return e.Runtime == 0 }, "runtime 2001"},
		{`"runtime":0`, func(e SeasonEpisode) bool { return e.Runtime == 0 }, "runtime 0"},
		{`"runtime":45.0`, func(e SeasonEpisode) bool { return e.Runtime == 0 }, "runtime float"},
		{`"air_day":"2026-02-03T10:00:00Z"`, func(e SeasonEpisode) bool { return e.Aired == "2026-02-03" }, "air day cut at ten"},
		{`"air_day":"soon"`, func(e SeasonEpisode) bool { return e.Aired == "" }, "air day not a date"},
		{`"still":"` + ttlTMDB + `w300/s.jpg"`, func(e SeasonEpisode) bool { return e.Still == "/img/t/w780/s.jpg" }, "still at w780"},
		{`"still":"https://evil.test/s.jpg"`, func(e SeasonEpisode) bool { return e.Still == "" }, "foreign still"},
		{`"name":"<i>Pilot</i> &amp; more"`, func(e SeasonEpisode) bool { return e.Title == "Pilot & more" }, "title is plain"},
		{`"name":"` + strings.Repeat("n", 130) + `"`, func(e SeasonEpisode) bool { return e.Title == strings.Repeat("n", 120) }, "title cut at 120"},
		{`"name":"see http://x.test"`, func(e SeasonEpisode) bool { return e.Title == "" }, "private title"},
		{`"overview":"` + strings.Repeat("word ", 100) + `"`, func(e SeasonEpisode) bool {
			return strings.HasSuffix(e.Summary, "word…") && len([]rune(e.Summary)) <= SummaryCap
		}, "summary cut between words"},
		{`"overview":"mail me@x.test"`, func(e SeasonEpisode) bool { return e.Summary == "" }, "private summary"},
		{`"file":"x","state":"available","size_bytes":5,"folder":"/data"`, func(e SeasonEpisode) bool { return e == SeasonEpisode{Number: 1} }, "other fields are not read"},
	} {
		if got := parse(`{"season":1,"episodes":[{"number":1,` + c.fields + `}]}`); len(got) != 1 || !c.check(got[0]) {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
}

// Python compares the season with ==: 1.0 and true equal 1.
func TestSeasonEpisodesMustBeTheSeasonAsked(t *testing.T) {
	ok := func(season string, wanted int) bool {
		return ttlEpisodes(t, wanted, ttlRaw(t, `{"season":`+season+`,"episodes":[{"number":1}]}`)) != nil
	}
	for _, c := range []struct {
		season string
		wanted int
		want   bool
	}{
		{"1", 1, true}, {"1.0", 1, true}, {"true", 1, true}, {"2", 1, false}, {"0", 1, false}, {"false", 1, false}, {"null", 1, false}, {`"1"`, 1, false},
		{"0", 0, true}, {"false", 0, true}, {"0.0", 0, true}, {"true", 0, false}, {"1", 0, false}, {`[]`, 1, false}, {`{}`, 0, false}, {"1.5", 1, false},
		{"999", 999, true}, {"1e0", 1, true},
	} {
		if got := ok(c.season, c.wanted); got != c.want {
			t.Errorf("season %s asked %d: usable %v, want %v", c.season, c.wanted, got, c.want)
		}
	}
	if ttlEpisodes(t, 1, ttlRaw(t, `{"episodes":[]}`)) != nil {
		t.Errorf("no season in the body")
	}
	for _, body := range []string{`[]`, `"x"`, `null`, `5`, `{"season":1,"episodes":"x"}`, `{"season":1,"episodes":{}}`, `{"season":1,"episodes":5}`} {
		if got := ttlEpisodes(t, 1, ttlRaw(t, body)); got != nil {
			t.Errorf("%s: made episodes", body)
		}
	}
	for _, body := range []string{`{"season":1}`, `{"season":1,"episodes":null}`, `{"season":1,"episodes":[]}`, `{"season":1,"episodes":[1,"x"]}`} {
		if got := ttlEpisodes(t, 1, ttlRaw(t, body)); got == nil || len(got.list) != 0 {
			t.Errorf("%s: want a usable empty season, got %+v", body, got)
		}
	}
}

func TestSeasonFilesAreStateAndFileFactsNeverNamesOrPaths(t *testing.T) {
	got := ttlFiles(t, 1, ttlFixture(t, "episodes"))
	want := map[int]seasonFile{
		1: {State: "available", SizeBytes: 4400000000, Resolution: 1080, Origin: "WEB-DL"},
		2: {State: "available", SizeBytes: 4400000000, Resolution: 1080, Origin: "WEB-DL"},
		3: {State: "missing"},
	}
	if got == nil || !reflect.DeepEqual(got.byNumber, want) {
		t.Errorf("files %+v, want %+v", got, want)
	}
	if body := ttlJSON(t, got.byNumber); strings.Contains(body, "SENTINEL") {
		t.Errorf("a name leaked: %s", body)
	}
	for _, c := range []struct{ upstream, want string }{
		{"in_library", "available"}, {"better_wanted", "available"}, {"chosen", "downloading"}, {"downloading", "downloading"},
		{"stalled", "downloading"}, {"importing", "downloading"}, {"wanted", "missing"}, {"searching", "missing"}, {"held", "missing"},
		{"rejected", "missing"}, {"failed", "attention"}, {"needs_a_decision", "attention"}, {"not_out_yet", "upcoming"},
		{"IN_LIBRARY", ""}, {"in_library ", ""}, {"unknown", ""}, {"", ""},
	} {
		f := ttlFiles(t, 1, ttlRaw(t, `{"episodes":[{"season":1,"episode":1,"slots":[{"state":"`+c.upstream+`"}]}]}`))
		if f == nil || f.byNumber[1].State != c.want {
			t.Errorf("state %q: %+v, want %q", c.upstream, f, c.want)
		}
	}
	one := func(episode string) (map[int]seasonFile, bool) {
		f := ttlFiles(t, 1, ttlRaw(t, `{"episodes":[`+episode+`]}`))
		if f == nil {
			return nil, false
		}
		return f.byNumber, true
	}
	// Both the season and the number come from the TMDB fields when the key is there, even null.
	for _, c := range []struct {
		name, episode string
		want          map[int]seasonFile
	}{
		{"plain keys", `{"season":1,"episode":4,"slots":[{"state":"wanted"}]}`, map[int]seasonFile{4: {State: "missing"}}},
		{"tmdb keys win", `{"season":9,"episode":9,"tmdb_season":1,"tmdb_episode":4,"slots":[{"state":"wanted"}]}`, map[int]seasonFile{4: {State: "missing"}}},
		{"tmdb season of another season", `{"season":1,"episode":4,"tmdb_season":2,"tmdb_episode":4,"slots":[{"state":"wanted"}]}`, map[int]seasonFile{}},
		{"a null tmdb season is the season", `{"season":1,"episode":4,"tmdb_season":null,"slots":[{"state":"wanted"}]}`, map[int]seasonFile{}},
		{"a null tmdb episode is no episode", `{"season":1,"episode":4,"tmdb_episode":null,"slots":[{"state":"wanted"}]}`, map[int]seasonFile{}},
		{"float season", `{"season":1.0,"episode":4,"slots":[{"state":"wanted"}]}`, map[int]seasonFile{4: {State: "missing"}}},
		{"bool season", `{"season":true,"episode":4,"slots":[{"state":"wanted"}]}`, map[int]seasonFile{4: {State: "missing"}}},
		{"string season", `{"season":"1","episode":4,"slots":[{"state":"wanted"}]}`, map[int]seasonFile{}},
		{"no season", `{"episode":4,"slots":[{"state":"wanted"}]}`, map[int]seasonFile{}},
		{"float episode", `{"season":1,"episode":4.0,"slots":[{"state":"wanted"}]}`, map[int]seasonFile{}},
		{"episode zero", `{"season":1,"episode":0,"slots":[{"state":"wanted"}]}`, map[int]seasonFile{0: {State: "missing"}}},
		{"episode past 9999", `{"season":1,"episode":10000,"slots":[{"state":"wanted"}]}`, map[int]seasonFile{}},
		{"no slots", `{"season":1,"episode":4,"slots":[]}`, map[int]seasonFile{}},
		{"slots null", `{"season":1,"episode":4,"slots":null}`, map[int]seasonFile{}},
		{"slots of non-objects", `{"season":1,"episode":4,"slots":[1,"x",null]}`, map[int]seasonFile{}},
		{"no state is an empty entry", `{"season":1,"episode":4,"slots":[{}]}`, map[int]seasonFile{4: {}}},
		{"the slot with a file wins", `{"season":1,"episode":4,"slots":[{"state":"wanted"},{"state":"in_library","file":{"Size":7}},{"state":"failed","file":{"Size":8}}]}`,
			map[int]seasonFile{4: {State: "available", SizeBytes: 7}}},
		{"no slot with a file: the first", `{"season":1,"episode":4,"slots":[{"state":"failed"},{"state":"wanted"}]}`, map[int]seasonFile{4: {State: "attention"}}},
		{"a file that is not an object is no file", `{"season":1,"episode":4,"slots":[{"state":"failed","file":5},{"state":"wanted","file":{"Size":3}}]}`,
			map[int]seasonFile{4: {State: "missing", SizeBytes: 3}}},
		{"the first episode of a number wins", `{"season":1,"episode":4,"slots":[{"state":"wanted"}]},{"season":1,"episode":4,"slots":[{"state":"failed"}]}`,
			map[int]seasonFile{4: {State: "missing"}}},
		{"file facts", `{"season":1,"episode":4,"slots":[{"file":{"Size":1,"Quality":{"resolution":100,"source":"<b>Blu</b>Ray"}}}]}`,
			map[int]seasonFile{4: {SizeBytes: 1, Resolution: 100, Origin: "Blu Ray"}}},
		{"file facts out of range", `{"season":1,"episode":4,"slots":[{"file":{"Size":0,"Quality":{"resolution":99,"source":"` + strings.Repeat("s", 20) + `"}}}]}`,
			map[int]seasonFile{4: {Origin: strings.Repeat("s", 16)}}},
		{"file facts at the limits", `{"season":1,"episode":4,"slots":[{"file":{"Size":1000000000000000,"Quality":{"resolution":9999}}}]}`,
			map[int]seasonFile{4: {SizeBytes: 1e15, Resolution: 9999}}},
		{"file facts past the limits", `{"season":1,"episode":4,"slots":[{"file":{"Size":1000000000000001,"Quality":{"resolution":10000}}}]}`, map[int]seasonFile{4: {}}},
		{"file facts of the wrong type", `{"season":1,"episode":4,"slots":[{"file":{"Size":"5","Quality":{"resolution":1080.0,"source":5}}}]}`, map[int]seasonFile{4: {}}},
		{"lower case file keys are not the upstream's", `{"season":1,"episode":4,"slots":[{"file":{"size":5,"quality":{"resolution":1080}}}]}`, map[int]seasonFile{4: {}}},
		{"a quality that is not an object", `{"season":1,"episode":4,"slots":[{"file":{"Size":5,"Quality":"HD"}}]}`, map[int]seasonFile{4: {SizeBytes: 5}}},
		{"private origin", `{"season":1,"episode":4,"slots":[{"file":{"Quality":{"source":"http://x.test"}}}]}`, map[int]seasonFile{4: {}}},
	} {
		got, ok := one(c.episode)
		if !ok || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
	for _, body := range []string{`[]`, `"x"`, `null`, `{"episodes":"x"}`, `{"episodes":{}}`, `{"episodes":5}`} {
		if got := ttlFiles(t, 1, ttlRaw(t, body)); got != nil {
			t.Errorf("%s: made files", body)
		}
	}
	for _, body := range []string{`{}`, `{"episodes":null}`, `{"episodes":[]}`} {
		if got := ttlFiles(t, 1, ttlRaw(t, body)); got == nil || len(got.byNumber) != 0 {
			t.Errorf("%s: want usable empty files, got %+v", body, got)
		}
	}
	// Season 0 asks for episodes of season 0 only.
	if f := ttlFiles(t, 0, ttlRaw(t, `{"episodes":[{"season":0,"episode":1,"slots":[{"state":"wanted"}]},{"season":1,"episode":2,"slots":[{"state":"wanted"}]}]}`)); len(f.byNumber) != 1 {
		t.Errorf("season 0 files %+v", f)
	}
}

func ttlSeason(t testing.TB, season string, f *ttlFake) (*SeasonResponse, []byte, error) {
	t.Helper()
	return SeasonPage("601", season, ttlLabel(), f.load)
}

func TestSeasonAnswerMergesEpisodesWithTheirFiles(t *testing.T) {
	f := ttlNewFake(ttlRoutes(t))
	resp, body, err := ttlSeason(t, "1", f)
	if err != nil {
		t.Fatal(err)
	}
	m := ttlBody(t, body)
	if want := []string{"available", "count", "episodes", "generated_at", "id", "schema_version", "season", "source", "type"}; !reflect.DeepEqual(ttlKeys(m), want) {
		t.Errorf("keys %v, want %v", ttlKeys(m), want)
	}
	if m["id"] != "show:601" || m["type"] != "show" || m["source"] != "live" || m["generated_at"] != "2026-01-15T12:00:00Z" ||
		ttlAt(m, "season").(interface{ String() string }).String() != "1" || ttlAt(m, "count").(interface{ String() string }).String() != "3" ||
		ttlAt(m, "available").(interface{ String() string }).String() != "2" {
		t.Errorf("answer %v", m)
	}
	e1 := ttlAt(m, "episodes", 0).(map[string]any)
	if want := []string{"aired", "number", "origin", "resolution", "runtime", "size_bytes", "state", "still", "summary", "title"}; !reflect.DeepEqual(ttlKeys(e1), want) {
		t.Errorf("episode keys %v, want %v", ttlKeys(e1), want)
	}
	if ttlAt(m, "episodes", 2, "state") != "missing" || ttlAt(m, "episodes", 2, "size_bytes") != nil || resp.Season != 1 || resp.Count != 3 {
		t.Errorf("episode 3 %v", ttlAt(m, "episodes", 2))
	}
	for _, leak := range []string{"SENTINEL", "RelativePath", "ReleaseName", "Group", "reason"} {
		if strings.Contains(string(body), leak) {
			t.Errorf("%q in the answer", leak)
		}
	}
	wantPaths := [][]string{{ttlShowPath}, {ttlSeasonURL, ttlFilesURL}}
	if !reflect.DeepEqual(f.paths, wantPaths) {
		t.Errorf("loader paths %v, want %v", f.paths, wantPaths)
	}
	label := ttlLabel()
	if want := [][]string{{label("page", "show", "601")}, {label("season 1", "show", "601"), label("files 1", "show", "601")}}; !reflect.DeepEqual(f.calls, want) {
		t.Errorf("loader names %v, want %v", f.calls, want)
	}
}

func TestSeasonWithoutALibraryTitleAsksNoFilesAndSendsNoAvailableCount(t *testing.T) {
	routes := ttlRoutes(t)
	routes[ttlShowPath] = ttlObject(t, "show", func(m map[string]any) { delete(m, "title_id") })
	f := ttlNewFake(routes)
	_, body, err := ttlSeason(t, "1", f)
	if err != nil {
		t.Fatal(err)
	}
	m := ttlBody(t, body)
	if _, has := m["available"]; has || m["source"] != "live" || ttlAt(m, "episodes", 0, "state") != nil {
		t.Errorf("answer %v", m)
	}
	if !reflect.DeepEqual(f.paths, [][]string{{ttlShowPath}, {ttlSeasonURL}}) {
		t.Errorf("loader paths %v", f.paths)
	}
}

func TestSeasonFilesAreOptionalButMissingFilesMakeItPartial(t *testing.T) {
	routes := ttlRoutes(t)
	delete(routes, ttlFilesURL)
	_, body, err := ttlSeason(t, "1", ttlNewFake(routes))
	if err != nil {
		t.Fatal(err)
	}
	m := ttlBody(t, body)
	if m["source"] != "partial" || m["available"] != nil || ttlAt(m, "episodes", 0, "state") != nil || ttlAt(m, "count").(interface{ String() string }).String() != "3" {
		t.Errorf("%v", m)
	}
	// The 404 of the files is only a missing part.
	f := ttlNewFake(ttlRoutes(t))
	f.missing[ttlFilesURL] = true
	if _, body, err := ttlSeason(t, "1", f); err != nil || ttlBody(t, body)["source"] != "partial" {
		t.Errorf("files 404: %v", err)
	}
	// Files nobody can use (the wrong shape) are a missing part, empty files are a usable part.
	g := ttlNewFake(ttlRoutes(t))
	g.raws[ttlFilesURL] = ttlRaw(t, `{"episodes":"x"}`)
	if _, body, err := ttlSeason(t, "1", g); err != nil || ttlBody(t, body)["source"] != "partial" {
		t.Errorf("unusable files: %v", err)
	}
	h := ttlNewFake(ttlRoutes(t))
	h.raws[ttlFilesURL] = ttlRaw(t, `{"episodes":[]}`)
	if _, body, err := ttlSeason(t, "1", h); err != nil || ttlBody(t, body)["source"] != "live" || ttlAt(ttlBody(t, body), "available").(interface{ String() string }).String() != "0" {
		t.Errorf("empty files: %v %s", err, body)
	}
}

func TestSeasonMissingUnavailableAndTheCallsThatFollow(t *testing.T) {
	f := ttlNewFake(ttlRoutes(t))
	f.missing[ttlShowPath] = true
	if _, body, err := ttlSeason(t, "1", f); !errors.Is(err, ErrMissing) || body != nil || len(f.calls) != 1 {
		t.Errorf("the show is missing: %v, %d calls", err, len(f.calls))
	}
	routes := ttlRoutes(t)
	routes[ttlShowPath] = ttlObject(t, "show", func(m map[string]any) { m["hidden"] = true })
	if _, _, err := ttlSeason(t, "1", ttlNewFake(routes)); !errors.Is(err, ErrMissing) {
		t.Errorf("hidden show: %v", err)
	}
	g := ttlNewFake(ttlRoutes(t))
	delete(g.raws, ttlShowPath)
	if _, _, err := ttlSeason(t, "1", g); !errors.Is(err, ErrUnavailable) || len(g.calls) != 1 {
		t.Errorf("no page: %v, %d calls", err, len(g.calls))
	}
	h := ttlNewFake(ttlRoutes(t))
	h.missing[ttlSeasonURL] = true
	if _, body, err := ttlSeason(t, "1", h); !errors.Is(err, ErrMissing) || body != nil {
		t.Errorf("no such season: %v", err)
	}
	k := ttlNewFake(ttlRoutes(t))
	delete(k.raws, ttlSeasonURL)
	if _, _, err := ttlSeason(t, "1", k); !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrMissing) {
		t.Errorf("season outage: %v", err)
	}
	for name, body := range map[string]string{"another season": `{"season":2,"episodes":[]}`, "not a season": `[1]`, "bad episodes": `{"season":1,"episodes":"x"}`} {
		l := ttlNewFake(ttlRoutes(t))
		l.raws[ttlSeasonURL] = ttlRaw(t, body)
		if _, _, err := ttlSeason(t, "1", l); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A season of another number asks for its own paths.
	m := ttlNewFake(ttlRoutes(t))
	if _, _, err := ttlSeason(t, "3", m); !errors.Is(err, ErrUnavailable) || !reflect.DeepEqual(m.paths[1], []string{"/api/v1/metadata/show/601/seasons/3", "/api/v1/titles/72/episodes?season=3&files=1"}) {
		t.Errorf("season 3: %v %v", err, m.paths)
	}
	// A part of the wrong type is not a part.
	season := seasonSpec("601", 1, ttlLabel())
	for name, part := range map[string]Part{"nil": {Fetched: ttlBase}, "typed nil": {Fetched: ttlBase, Value: (*seasonEpisodes)(nil)}, "files for episodes": {Fetched: ttlBase, Value: &seasonFiles{}},
		"building": {Fetched: ttlBase, Value: &Building{}}} {
		n := ttlNewFake(ttlRoutes(t))
		load := func(specs []Spec) map[string]Part {
			out := n.load(specs)
			if _, asked := out[season.Name]; asked {
				out[season.Name] = part
			}
			return out
		}
		if _, _, err := SeasonPage("601", "1", ttlLabel(), load); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSeasonBoundaryRefusesBeforeTheLoaderIsAsked(t *testing.T) {
	hole := func(specs []Spec) map[string]Part { t.Fatalf("loader asked for %v", specs); return nil }
	for _, c := range []struct {
		ident, season string
		want          error
	}{
		{"0", "1", ErrBadID}, {"01", "1", ErrBadID}, {"", "1", ErrBadID}, {"601\n", "1", ErrBadID}, {"1234567890123456789", "1", ErrBadID}, {"٦٠١", "1", ErrBadID},
		{"601", "", ErrBadSeason}, {"601", "00", ErrBadSeason}, {"601", "01", ErrBadSeason}, {"601", "1000", ErrBadSeason}, {"601", "-1", ErrBadSeason},
		{"601", "1.0", ErrBadSeason}, {"601", "1\n", ErrBadSeason}, {"601", "١", ErrBadSeason}, {"601", " 1", ErrBadSeason}, {"601", "+1", ErrBadSeason},
	} {
		if _, body, err := SeasonPage(c.ident, c.season, ttlLabel(), hole); !errors.Is(err, c.want) || body != nil {
			t.Errorf("SeasonPage(%q,%q): %v, want %v", c.ident, c.season, err, c.want)
		}
	}
	if _, _, err := SeasonPage("601", "1", nil, hole); !errors.Is(err, ErrNoLabeler) {
		t.Errorf("nil labeler: %v", err)
	}
	if _, _, err := SeasonPage("601", "1", ttlLabel(), nil); !errors.Is(err, ErrUnavailable) {
		t.Errorf("nil loader: %v", err)
	}
	for _, season := range []string{"0", "1", "9", "10", "99", "100", "999"} {
		f := ttlNewFake(ttlRoutes(t))
		if _, _, err := ttlSeason(t, season, f); errors.Is(err, ErrBadSeason) || errors.Is(err, ErrBadID) {
			t.Errorf("season %s refused: %v", season, err)
		}
	}
}

func TestSeasonEnvelopeIsTheOldestPartOfBothCalls(t *testing.T) {
	f := ttlNewFake(ttlRoutes(t))
	f.fetched[ttlFilesURL] = ttlBase.Add(-2 * time.Hour)
	f.stale[ttlShowPath] = true
	_, body, err := ttlSeason(t, "1", f)
	if err != nil {
		t.Fatal(err)
	}
	if m := ttlBody(t, body); m["generated_at"] != "2026-01-15T10:00:00Z" || m["source"] != "stale" {
		t.Errorf("%v %v", m["generated_at"], m["source"])
	}
}

func TestSeasonTrimsTrailingEpisodesByThreeQuarters(t *testing.T) {
	var episodes []any
	for i := 1; i <= 40; i++ {
		episodes = append(episodes, map[string]any{"number": ttlNum(strconv.Itoa(i)), "name": "Episode " + strconv.Itoa(i), "overview": strings.Repeat("An episode summary. ", 8),
			"still": ttlTMDB + "w780/s" + strconv.Itoa(i) + ".jpg", "air_day": "2026-01-01", "runtime": ttlNum("45")})
	}
	routes := func() map[string]any {
		r := ttlRoutes(t)
		r[ttlSeasonURL] = map[string]any{"season": ttlNum("1"), "episodes": episodes}
		return r
	}
	full, fullBody, err := seasonWithin("601", "1", ttlLabel(), ttlNewFake(routes()).load, 1<<30)
	if err != nil || len(full.Episodes) != 40 || full.Source != "live" {
		t.Fatalf("%v %d %s", err, len(full.Episodes), full.Source)
	}
	whole := len(fullBody)
	for _, c := range []struct {
		limit int
		kept  int
	}{{whole, 40}, {whole - 1, 30}, {whole * 3 / 4, 30}, {whole / 2, 22}, {whole / 4, 12}, {whole / 8, 6}} {
		resp, body, err := seasonWithin("601", "1", ttlLabel(), ttlNewFake(routes()).load, c.limit)
		if err != nil {
			t.Fatalf("limit %d: %v", c.limit, err)
		}
		if len(body) > c.limit {
			t.Errorf("limit %d: %d bytes", c.limit, len(body))
		}
		if len(resp.Episodes) > c.kept || len(resp.Episodes) < 1 {
			t.Errorf("limit %d: %d episodes, want at most %d", c.limit, len(resp.Episodes), c.kept)
		}
		// The count and the available number are those of the whole season: only episodes are dropped.
		if resp.Count != 40 || (c.limit < whole && resp.Source != "partial") || (c.limit >= whole && resp.Source != "live") {
			t.Errorf("limit %d: count %d source %s", c.limit, resp.Count, resp.Source)
		}
		// Each step keeps three quarters of what the step before it kept, so only 40, 30, 22, 16, 12, 9, 6, 4, 3, 2, 1, 0 can remain.
		sizes := map[int]bool{40: true, 30: true, 22: true, 16: true, 12: true, 9: true, 6: true, 4: true, 3: true, 2: true, 1: true}
		if !sizes[len(resp.Episodes)] {
			t.Errorf("limit %d: %d episodes is not on the 3/4 ladder", c.limit, len(resp.Episodes))
		}
		for i, e := range resp.Episodes {
			if e.Number != i+1 {
				t.Errorf("limit %d: episode %d is number %d: the trailing ones go", c.limit, i, e.Number)
			}
		}
	}
	// A limit that not even an empty season fits is not answered (Python would loop for ever).
	if _, body, err := seasonWithin("601", "1", ttlLabel(), ttlNewFake(routes()).load, 10); !errors.Is(err, ErrUnavailable) || body != nil {
		t.Errorf("an impossible limit: %v", err)
	}
	if SeasonBytes != 120*1024 {
		t.Errorf("SeasonBytes = %d", SeasonBytes)
	}
}

func TestSeasonKeepsStaleSourceWhenTrimmedAndAvailableIsOfTheWholeSeason(t *testing.T) {
	f := ttlNewFake(ttlRoutes(t))
	f.stale[ttlSeasonURL] = true
	_, body, _ := seasonWithin("601", "1", ttlLabel(), f.load, 1<<30)
	resp, small, err := seasonWithin("601", "1", ttlLabel(), f.load, len(body)-1)
	if err != nil || resp.Source != "stale" || len(small) >= len(body) {
		t.Fatalf("%v %s", err, resp.Source)
	}
	if resp.Count != 3 || resp.Available == nil || *resp.Available != 2 || len(resp.Episodes) >= 3 {
		t.Errorf("count %d available %v episodes %d", resp.Count, resp.Available, len(resp.Episodes))
	}
}
