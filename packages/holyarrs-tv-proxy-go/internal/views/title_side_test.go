package views

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func ttlSpecAt(t testing.TB, kind, ident string, i int) Spec {
	t.Helper()
	specs, err := TitleSpecs(kind, ident, ttlLabel())
	if err != nil {
		t.Fatal(err)
	}
	return specs[i]
}

func ttlSideParse(t testing.TB, kind, ident string, i int, raw any) any {
	t.Helper()
	spec := ttlSpecAt(t, kind, ident, i)
	if spec.Parse == nil {
		t.Fatalf("spec %q has no parser", spec.Name)
	}
	return spec.Parse(raw)
}

func ttlInt(n int) *int { return &n }

func TestTitleExtrasAreKnownSourcesOnTheirOwnScale(t *testing.T) {
	got, _ := ttlSideParse(t, "movie", "501", 1, ttlFixture(t, "extras")).(*titleScores)
	want := []TitleScore{{Source: "imdb", Value: 7.4, Max: 10}, {Source: "rt_critics", Value: 91, Max: 100}}
	if got == nil || !reflect.DeepEqual(got.list, want) {
		t.Errorf("extras %+v, want %+v", got, want)
	}
	parse := func(body string) *titleScores {
		s, _ := ttlSideParse(t, "movie", "501", 1, ttlRaw(t, body)).(*titleScores)
		return s
	}
	for _, c := range []struct {
		name, body string
		want       []TitleScore
	}{
		{"order is the table's, not the body's", `{"scores":[
		  {"source":"metacritic","value":80,"max":100},{"source":"rt_audience","value":70.55,"max":100},
		  {"source":"rt_critics","value":60,"max":100},{"source":"imdb","value":8,"max":10}]}`,
			[]TitleScore{{"imdb", 8, 10}, {"rt_critics", 60, 100}, {"rt_audience", 70.5, 100}, {"metacritic", 80, 100}}},
		{"a float max equal to the scale", `{"scores":[{"source":"imdb","value":8,"max":10.0}]}`, []TitleScore{{"imdb", 8, 10}}},
		{"a max of another scale", `{"scores":[{"source":"imdb","value":8,"max":100}]}`, nil},
		{"a missing max", `{"scores":[{"source":"imdb","value":8}]}`, nil},
		{"a string max", `{"scores":[{"source":"imdb","value":8,"max":"10"}]}`, nil},
		{"an unknown source", `{"scores":[{"source":"letterboxd","value":4,"max":5},{"source":"other","value":1,"max":10}]}`, nil},
		{"a source that is not a string", `{"scores":[{"source":5,"value":4,"max":10},{"source":null,"value":4,"max":10},{"source":["imdb"],"value":4,"max":10}]}`, nil},
		{"value above its scale", `{"scores":[{"source":"imdb","value":10.04,"max":10},{"source":"metacritic","value":101,"max":100}]}`, nil},
		{"value at its scale", `{"scores":[{"source":"imdb","value":10,"max":10},{"source":"metacritic","value":100,"max":100}]}`, []TitleScore{{"imdb", 10, 10}, {"metacritic", 100, 100}}},
		{"value zero or below", `{"scores":[{"source":"imdb","value":0,"max":10},{"source":"metacritic","value":-3,"max":100}]}`, nil},
		{"value that rounds to zero is no score", `{"scores":[{"source":"imdb","value":0.04,"max":10}]}`, nil},
		{"value not a number", `{"scores":[{"source":"imdb","value":"8","max":10},{"source":"metacritic","value":true,"max":100}]}`, nil},
		{"the first usable one of a source wins", `{"scores":[{"source":"imdb","value":0,"max":10},{"source":"imdb","value":6.04,"max":10},{"source":"imdb","value":9,"max":10}]}`, []TitleScore{{"imdb", 6, 10}}},
		{"scores that are not a list", `{"scores":{"source":"imdb","value":8,"max":10}}`, nil},
		{"no scores", `{}`, nil}, {"null scores", `{"scores":null}`, nil}, {"not objects", `{"scores":[1,"x",null,[]]}`, nil},
		{"leaked extras never travel", `{"logo":"https://assets.example.test/x.png","scores":[{"source":"imdb","value":8,"max":10,"votes":4,"url":"http://x.test/imdb"}]}`, []TitleScore{{"imdb", 8, 10}}},
	} {
		got := parse(c.body)
		if got == nil {
			t.Errorf("%s: an object is a usable answer, even without scores", c.name)
		} else if !reflect.DeepEqual(got.list, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got.list, c.want)
		}
	}
	for _, body := range []string{`[]`, `"x"`, `null`, `5`, `true`} {
		if got := ttlSideParse(t, "movie", "501", 1, ttlRaw(t, body)); got != nil {
			t.Errorf("%s: extras made %T, want nothing", body, got)
		}
	}
}

func TestTitleMoreFromIsAPersonARoleAndTitles(t *testing.T) {
	got, _ := ttlSideParse(t, "movie", "501", 2, ttlFixture(t, "more_from")).(*titleMoreFrom)
	if got == nil || got.person != "Example Maker" || got.role != "director" || len(got.entries) != 4 || got.entries[0].ID != "movie:700" {
		t.Fatalf("more from %+v", got)
	}
	parse := func(body string) *titleMoreFrom {
		m, _ := ttlSideParse(t, "movie", "501", 2, ttlRaw(t, body)).(*titleMoreFrom)
		return m
	}
	if m := parse(`{"person":"P","role":"creator","items":[]}`); m == nil || m.role != "creator" || len(m.entries) != 0 {
		t.Errorf("an empty list is usable: %+v", m)
	}
	for _, c := range []struct{ body, person, role string }{
		{`{"person":"P","role":"writer","items":[]}`, "P", ""}, {`{"person":"P","role":"Director","items":[]}`, "P", ""},
		{`{"person":"P","role":5,"items":[]}`, "P", ""}, {`{"person":"P","items":[]}`, "P", ""},
		{`{"person":"  <b>Pat</b> Lee ","role":"director","items":[]}`, "Pat Lee", "director"},
		{`{"person":"see http://x.test","role":"director","items":[]}`, "", "director"}, {`{"person":5,"role":"director","items":[]}`, "", "director"},
		{`{"person":"` + strings.Repeat("a", 70) + `","role":"director","items":[]}`, strings.Repeat("a", 60), "director"},
	} {
		if m := parse(c.body); m == nil || m.person != c.person || m.role != c.role {
			t.Errorf("%s: %+v, want person %q role %q", c.body, m, c.person, c.role)
		}
	}
	for _, body := range []string{`{"person":"P","role":"director"}`, `{"person":"P","role":"director","items":null}`, `{"items":{}}`, `[]`, `"x"`, `null`} {
		if m := ttlSideParse(t, "movie", "501", 2, ttlRaw(t, body)); m != nil {
			t.Errorf("%s: made %T, want nothing", body, m)
		}
	}
	var items []string
	for i := 0; i < 25; i++ {
		id := 700 + i
		if i == 3 {
			id = 501 // the title itself
		}
		items = append(items, `{"tmdb_id":"`+strconv.Itoa(id)+`","kind":"movie","name":"M`+strconv.Itoa(i)+`"}`)
	}
	items = append(items, items[0]) // no duplicate filter
	m := parse(`{"person":"P","role":"director","items":[` + strings.Join(items, ",") + `]}`)
	if len(m.entries) != 18 {
		t.Errorf("%d entries, want 18", len(m.entries))
	}
	for _, e := range m.entries {
		if e.ID == "movie:501" {
			t.Errorf("the title itself is listed under more from")
		}
	}
	// The other kind with the same number is another title.
	if s := parse(`{"person":"P","role":"director","items":[{"tmdb_id":"501","kind":"show","name":"Show 501"}]}`); len(s.entries) != 1 {
		t.Errorf("show:501 is not movie:501: %+v", s.entries)
	}
}

func TestTitleSecondSpecsFollowTheLeadAndTheLibraryId(t *testing.T) {
	label := ttlLabel()
	page := &titleMain{lead: &titleLead{Number: "42", Name: "Lead", Character: "Boss"}, titleID: 71}
	specs := titleSecond("movie", "501", label, page)
	if len(specs) != 2 {
		t.Fatalf("%d specs, want 2", len(specs))
	}
	if specs[0].Name != label("people", "movie", "501") || specs[0].Path != "/api/v1/people/42?role=actor&sort=popular&page_size=24&page=1" {
		t.Errorf("people spec %+v", specs[0])
	}
	if specs[1].Name != label("library", "movie", "501") || specs[1].Path != "/api/v1/titles/71" {
		t.Errorf("library spec %+v", specs[1])
	}
	if got := titleSecond("show", "601", label, &titleMain{titleID: 72}); len(got) != 1 || got[0].Path != "/api/v1/titles/72" {
		t.Errorf("no lead, only the library: %+v", got)
	}
	if got := titleSecond("show", "601", label, &titleMain{lead: page.lead}); len(got) != 1 || !strings.HasPrefix(got[0].Path, "/api/v1/people/42?") {
		t.Errorf("no library id, only the lead: %+v", got)
	}
	if got := titleSecond("show", "601", label, &titleMain{}); len(got) != 0 {
		t.Errorf("neither: %+v", got)
	}
	for _, s := range specs {
		if s.Parse == nil {
			t.Errorf("spec %q has no parser", s.Name)
		}
	}
}

func ttlKnown(t testing.TB, kind, ident string, raw any) *titleKnown {
	t.Helper()
	specs := titleSecond(kind, ident, ttlLabel(), &titleMain{lead: &titleLead{Number: "1"}})
	got, _ := specs[0].Parse(raw).(*titleKnown)
	return got
}

func ttlKnownIDs(k *titleKnown) []string {
	out := []string{}
	for _, e := range k.entries {
		out = append(out, e.ID)
	}
	return out
}

func TestTitleKnownForIsTheLeadsBestKnownMoviesNothingElse(t *testing.T) {
	got := ttlKnown(t, "movie", "501", ttlFixture(t, "people"))
	if got == nil || !reflect.DeepEqual(ttlKnownIDs(got), []string{"movie:801"}) {
		t.Fatalf("known for %+v", got)
	}
	if e := got.entries[0]; e.Title.Title != "Example Known" || e.Title.Kind != "movie" || e.Title.Year != 2000 || e.Title.Mark != "available" ||
		e.Title.Backdrop != "/img/t/w1280/b801.jpg" || e.Title.Summary != "Example." {
		t.Errorf("entry %+v", e)
	}
	body := ttlJSON(t, got.entries)
	for _, leak := range []string{"SENTINELBIO", "1970-01-01", "birthday", "biography"} {
		if strings.Contains(body, leak) {
			t.Errorf("%q reached the entries", leak)
		}
	}
	parse := func(body string) []string {
		k := ttlKnown(t, "movie", "501", ttlRaw(t, body))
		if k == nil {
			return nil
		}
		return ttlKnownIDs(k)
	}
	movie := func(id string, extra string) string {
		return `{"name":"M` + id + `","ids":{"tmdb":` + id + `}` + extra + `}`
	}
	for _, c := range []struct {
		name, body string
		want       []string
	}{
		{"known_for first", `{"known_for":[` + movie("1", "") + `],"movies":[` + movie("2", "") + `]}`, []string{"movie:1"}},
		{"movies when known_for is empty", `{"known_for":[],"movies":[` + movie("2", "") + `]}`, []string{"movie:2"}},
		{"movies when known_for is null", `{"known_for":null,"movies":[` + movie("2", "") + `]}`, []string{"movie:2"}},
		{"movies when known_for is false or zero", `{"known_for":0,"movies":[` + movie("2", "") + `]}`, []string{"movie:2"}},
		{"movies when known_for is an empty string or object", `{"known_for":"","movies":[` + movie("2", "") + `]}`, []string{"movie:2"}},
		{"a truthy known_for that is not a list shows nothing", `{"known_for":"x","movies":[` + movie("2", "") + `]}`, []string{}},
		{"a truthy object known_for shows nothing", `{"known_for":{"a":1},"movies":[` + movie("2", "") + `]}`, []string{}},
		{"neither list", `{"person":{}}`, []string{}},
		{"the title itself is left out", `{"known_for":[` + movie("501", "") + `,` + movie("5", "") + `]}`, []string{"movie:5"}},
		{"the first copy of an id wins", `{"known_for":[` + movie("5", "") + `,` + movie("6", "") + `,` + movie("5", ",\"year\":2001") + `]}`, []string{"movie:5", "movie:6"}},
		{"hidden items are dropped", `{"known_for":[` + movie("5", `,"hidden":true`) + `,` + movie("6", `,"hidden":false`) + `]}`, []string{"movie:6"}},
		{"a string tmdb id", `{"known_for":[{"name":"S","ids":{"tmdb":"7"}}]}`, []string{"movie:7"}},
		{"a float or null tmdb id", `{"known_for":[{"name":"S","ids":{"tmdb":7.0}},{"name":"S","ids":{"tmdb":null}},{"name":"S","ids":5},{"name":"S"}]}`, []string{}},
		{"a zero tmdb id", `{"known_for":[{"name":"S","ids":{"tmdb":0}},{"name":"S","ids":{"tmdb":"0"}},{"name":"S","ids":{"tmdb":-4}}]}`, []string{}},
		{"no name", `{"known_for":[{"ids":{"tmdb":7}},{"name":"  ","ids":{"tmdb":8}}]}`, []string{}},
		{"not objects", `{"known_for":[1,"x",null,[],` + movie("9", "") + `]}`, []string{"movie:9"}},
	} {
		got := parse(c.body)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	for _, body := range []string{`[]`, `"x"`, `null`, `5`} {
		if k := ttlKnown(t, "movie", "501", ttlRaw(t, body)); k != nil {
			t.Errorf("%s: made an answer", body)
		}
	}
	var many []string
	for i := 1; i <= 25; i++ {
		many = append(many, movie(strconv.Itoa(i), ""))
	}
	if got := parse(`{"known_for":[` + strings.Join(many, ",") + `]}`); len(got) != 18 {
		t.Errorf("%d known titles, want 18", len(got))
	}
}

// Ownership comes from title_id, as search reads it, and the text rules are those of the New & Popular view.
func TestTitleKnownForReadsOwnershipAndPrivacyLikeTheOtherLists(t *testing.T) {
	one := func(extra string) Title {
		k := ttlKnown(t, "movie", "501", ttlRaw(t, `{"known_for":[{"name":"K","ids":{"tmdb":7}`+extra+`}]}`))
		if k == nil || len(k.entries) != 1 {
			t.Fatalf("%s: %+v", extra, k)
		}
		return k.entries[0].Title
	}
	for _, c := range []struct {
		extra, mark string
	}{
		{`,"title_id":5`, "available"}, {`,"title_id":0`, ""}, {`,"title_id":-1`, ""}, {`,"title_id":"x"`, "available"}, {`,"title_id":""`, ""},
		{`,"title_id":5.0`, ""}, {`,"title_id":true`, ""}, {`,"title_id":null`, ""}, {`,"owned_on":["plex"]`, "available"}, {`,"ask":{"state":"approved"}`, "requested"},
		{`,"in_library":true`, ""}, // the lookup's own in_library is not read
	} {
		if got := one(c.extra).Mark; got != c.mark {
			t.Errorf("%s: mark %q, want %q", c.extra, got, c.mark)
		}
	}
	k := ttlKnown(t, "movie", "501", ttlRaw(t, `{"known_for":[
	  {"name":"Link http://x.test/a","ids":{"tmdb":1}},
	  {"name":"<b>Marked</b> up","overview":"mail a@b.test","ids":{"tmdb":2},"trailer_key":"SECRETKEY","poster":"https://evil.test/p.jpg"}]}`))
	if len(k.entries) != 1 || k.entries[0].Title.Title != "Marked up" || k.entries[0].Title.Summary != "" || k.entries[0].Title.Poster != "" {
		t.Errorf("entries %+v", k.entries)
	}
	if body := ttlJSON(t, k.entries); strings.Contains(body, "SECRETKEY") {
		t.Errorf("trailer key leaked: %s", body)
	}
}

func TestTitleReviewsAreFewFreeOfSpoilersAndCutBetweenWords(t *testing.T) {
	got, _ := ttlSideParse(t, "movie", "501", 3, ttlFixture(t, "reviews")).(*titleReviews)
	rating := 9.0
	want := []TitleReview{{Author: "Example Reviewer", Text: "A fine example.", Rating: &rating, Date: "2026-05-02"}}
	if got == nil || !reflect.DeepEqual(got.list, want) {
		t.Fatalf("reviews %+v, want %+v", got, want)
	}
	parse := func(body string) []TitleReview {
		r, _ := ttlSideParse(t, "movie", "501", 3, ttlRaw(t, body)).(*titleReviews)
		if r == nil {
			return nil
		}
		return append([]TitleReview{}, r.list...)
	}
	each := func(n int) string {
		var rs []string
		for i := 1; i <= n; i++ {
			rs = append(rs, `{"author":"A`+strconv.Itoa(i)+`","text":"T`+strconv.Itoa(i)+`"}`)
		}
		return `{"reviews":[` + strings.Join(rs, ",") + `]}`
	}
	if got := parse(each(5)); len(got) != 3 || got[2].Author != "A3" {
		t.Errorf("at most three reviews: %+v", got)
	}
	if got := parse(`{"reviews":[{"author":"S1","text":"x","spoiler":true},{"author":"S2","text":"x","spoiler":"true"},{"author":"A","text":"ok"},{"author":"B","text":"ok"},{"author":"C","text":"ok"}]}`); len(got) != 3 || got[0].Author != "S2" || got[2].Author != "B" {
		t.Errorf("a spoiler is only a JSON true, and the cap counts kept reviews: %+v", got)
	}
	for _, c := range []struct{ name, body string }{
		{"no author", `{"reviews":[{"text":"x"},{"author":"  ","text":"x"},{"author":"http://x.test","text":"x"},{"author":5,"text":"x"}]}`},
		{"no text", `{"reviews":[{"author":"A"},{"author":"A","text":"  "},{"author":"A","text":"mail me@x.test"},{"author":"A","text":5}]}`},
		{"not objects", `{"reviews":[1,"x",null]}`}, {"no reviews", `{}`}, {"null reviews", `{"reviews":null}`}, {"empty reviews", `{"reviews":[]}`},
	} {
		if got := parse(c.body); len(got) != 0 {
			t.Errorf("%s: %+v", c.name, got)
		}
		if r, _ := ttlSideParse(t, "movie", "501", 3, ttlRaw(t, c.body)).(*titleReviews); r == nil {
			t.Errorf("%s: an answer without usable reviews is still usable", c.name)
		}
	}
	for _, body := range []string{`{"reviews":"x"}`, `{"reviews":{}}`, `{"reviews":5}`, `{"reviews":true}`, `[]`, `"x"`, `null`} {
		if r := ttlSideParse(t, "movie", "501", 3, ttlRaw(t, body)); r != nil {
			t.Errorf("%s: made %T, want nothing", body, r)
		}
	}
	for _, c := range []struct {
		extra  string
		rating *float64
		date   string
	}{
		{`"rating":7.25`, ttlF(7.2), ""}, {`"rating":0.04`, ttlF(0), ""}, {`"rating":0`, nil, ""}, {`"rating":10.04`, nil, ""}, {`"rating":"9"`, nil, ""},
		{`"rating":10`, ttlF(10), ""}, {`"date":"2020-01-02T03:04"`, nil, "2020-01-02"}, {`"date":"soon"`, nil, ""}, {`"date":5`, nil, ""},
	} {
		got := parse(`{"reviews":[{"author":"A","text":"t",` + c.extra + `}]}`)
		if len(got) != 1 || !reflect.DeepEqual(got[0].Rating, c.rating) || got[0].Date != c.date {
			t.Errorf("%s: %+v", c.extra, got)
		}
	}
	// Author cut at 40, text at the summary cap: between words, with an ellipsis.
	long := strings.Repeat("word ", 100)
	got = nil
	if r := parse(`{"reviews":[{"author":"` + strings.Repeat("n", 45) + `","text":"` + long + `"}]}`); len(r) == 1 {
		if len(r[0].Author) != 40 {
			t.Errorf("author %q", r[0].Author)
		}
		if !strings.HasSuffix(r[0].Text, "word…") || len([]rune(r[0].Text)) > SummaryCap {
			t.Errorf("text is cut between words: %q (%d)", r[0].Text, len([]rune(r[0].Text)))
		}
	} else {
		t.Errorf("long review: %+v", r)
	}
}

func ttlF(f float64) *float64 { return &f }

func TestTitleLibraryIsWordsAndCountsNeverPathsFilesTagsOrPeople(t *testing.T) {
	label := ttlLabel()
	parse := func(kind string, raw any) *TitleLibrary {
		p := &titleMain{titleID: 71}
		specs := titleSecond(kind, "1", label, p)
		l, _ := specs[len(specs)-1].Parse(raw).(*TitleLibrary)
		return l
	}
	yes := true
	movie := parse("movie", ttlFixture(t, "library_movie"))
	if want := (&TitleLibrary{SizeBytes: 5500000000, Rules: "Standard", KeepUpToDate: &yes}); !reflect.DeepEqual(movie, want) {
		t.Errorf("movie library %+v, want %+v", movie, want)
	}
	seasons := []TitleLibrarySeason{{Number: 1, Episodes: 3, InLibrary: 2}}
	show := parse("show", ttlFixture(t, "library_show"))
	want := &TitleLibrary{SizeBytes: 5500000000, Rules: "Standard", KeepUpToDate: &yes, Network: "Example Network", Status: "Ended",
		SeasonChoice: "all", NewSeasons: "all", EpisodeOrder: "aired", Episodes: ttlInt(3), InLibrary: ttlInt(2), Missing: ttlInt(1), Downloading: ttlInt(0), Seasons: &seasons}
	if !reflect.DeepEqual(show, want) {
		t.Errorf("show library %+v, want %+v", show, want)
	}
	body := ttlJSON(t, show) + ttlJSON(t, movie)
	for _, leak := range []string{"SENTINEL", "folder", "path", "tags", "why_added", "asks", "slots", "RelativePath"} {
		if strings.Contains(body, leak) {
			t.Errorf("%q is in the library: %s", leak, body)
		}
	}
	// A show body for a movie page, and the other way round.
	if got := parse("movie", ttlFixture(t, "library_show")); got != nil {
		t.Errorf("a show's library for a movie page: %+v", got)
	}
	if got := parse("show", ttlFixture(t, "library_movie")); got != nil {
		t.Errorf("a movie's library for a show page: %+v", got)
	}
	if got := parse("movie", ttlObject(t, "library_show", func(m map[string]any) { m["kind"] = "movie" })); got == nil || got.Seasons != nil || got.Network != "" {
		t.Errorf("a movie page never reads the show: %+v", got)
	}
	for _, body := range []string{`[]`, `"x"`, `null`, `5`} {
		if got := parse("movie", ttlRaw(t, body)); got != nil {
			t.Errorf("%s: made a library", body)
		}
	}
	lib := func(kind, extra string) *TitleLibrary {
		return parse(kind, ttlRaw(t, `{"kind":"`+kind+`"`+extra+`}`))
	}
	if got := lib("movie", ``); got == nil || got.KeepUpToDate == nil || *got.KeepUpToDate || got.SizeBytes != 0 || got.Rules != "" {
		t.Errorf("an empty library: keep_up_to_date is always sent, as false: %+v", got)
	}
	for _, c := range []struct {
		extra string
		keep  bool
		size  int64
		rules string
	}{
		{`,"keep_up_to_date":true`, true, 0, ""}, {`,"keep_up_to_date":"true"`, false, 0, ""}, {`,"keep_up_to_date":1`, false, 0, ""},
		{`,"size_bytes":1`, false, 1, ""}, {`,"size_bytes":10000000000000000`, false, 1e16, ""}, {`,"size_bytes":10000000000000001`, false, 0, ""},
		{`,"size_bytes":0`, false, 0, ""}, {`,"size_bytes":5.0`, false, 0, ""}, {`,"size_bytes":"5"`, false, 0, ""},
		{`,"pick_rules_name":"<b>Std</b> rules"`, false, 0, "Std rules"}, {`,"pick_rules_name":"see http://x.test"`, false, 0, ""},
		{`,"pick_rules_name":"` + strings.Repeat("r", 45) + `"`, false, 0, strings.Repeat("r", 40)}, {`,"pick_rules_name":5`, false, 0, ""},
	} {
		got := lib("movie", c.extra)
		if got == nil || *got.KeepUpToDate != c.keep || got.SizeBytes != c.size || got.Rules != c.rules {
			t.Errorf("%s: %+v", c.extra, got)
		}
	}
	showLib := func(extra string) *TitleLibrary { return lib("show", `,"show":`+extra) }
	for _, c := range []struct {
		name, show string
		check      func(*TitleLibrary) bool
	}{
		{"tokens", `{"season_choice":"all","new_seasons":"latest_only","episode_order":"aired"}`, func(l *TitleLibrary) bool {
			return l.SeasonChoice == "all" && l.NewSeasons == "latest_only" && l.EpisodeOrder == "aired"
		}},
		{"a token is lower case letters and underscores", `{"season_choice":"All","new_seasons":"a-b","episode_order":"` + strings.Repeat("a", 33) + `"}`, func(l *TitleLibrary) bool {
			return l.SeasonChoice == "" && l.NewSeasons == "" && l.EpisodeOrder == ""
		}},
		{"a token with a newline", `{"season_choice":"all\n"}`, func(l *TitleLibrary) bool { return l.SeasonChoice == "" }},
		{"network and status", `{"network":"  Net <b>Work</b> ","status":"Returning"}`, func(l *TitleLibrary) bool { return l.Network == "Net Work" && l.Status == "Returning" }},
		{"private network", `{"network":"http://x.test","status":"a@b.test"}`, func(l *TitleLibrary) bool { return l.Network == "" && l.Status == "" }},
		{"counts of zero are sent", `{"episodes":0,"in_library":0,"missing":0,"downloading":0}`, func(l *TitleLibrary) bool {
			return l.Episodes != nil && *l.Episodes == 0 && l.InLibrary != nil && l.Missing != nil && l.Downloading != nil
		}},
		{"counts at the cap", `{"episodes":99999,"in_library":99999}`, func(l *TitleLibrary) bool { return *l.Episodes == 99999 && *l.InLibrary == 99999 && l.Missing == nil }},
		{"counts past it or not integers", `{"episodes":100000,"in_library":-1,"missing":2.0,"downloading":"3"}`, func(l *TitleLibrary) bool {
			return l.Episodes == nil && l.InLibrary == nil && l.Missing == nil && l.Downloading == nil
		}},
		{"seasons need all three counts", `{"seasons":[{"number":1,"episodes":2,"in_library":1},{"number":2,"episodes":2},{"number":3,"in_library":1},{"episodes":1,"in_library":1},
		  {"number":1000,"episodes":2,"in_library":1},{"number":4,"episodes":10000,"in_library":1},{"number":5,"episodes":2,"in_library":10000},{"number":0,"episodes":0,"in_library":0}]}`, func(l *TitleLibrary) bool {
			return l.Seasons != nil && reflect.DeepEqual(*l.Seasons, []TitleLibrarySeason{{1, 2, 1}, {0, 0, 0}})
		}},
		{"a show without seasons has an empty list", `{}`, func(l *TitleLibrary) bool { return l.Seasons != nil && len(*l.Seasons) == 0 }},
		{"seasons that are not a list", `{"seasons":{"number":1}}`, func(l *TitleLibrary) bool { return l.Seasons != nil && len(*l.Seasons) == 0 }},
	} {
		if got := showLib(c.show); got == nil || !c.check(got) {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	if got := lib("show", `,"show":"x"`); got == nil || got.Seasons != nil {
		t.Errorf("a show that is not an object has no season list: %+v", got)
	}
	if got := lib("show", ``); got == nil || got.Seasons != nil {
		t.Errorf("no show object, no season list: %+v", got)
	}
	var many []string
	for i := 0; i < 104; i++ {
		many = append(many, `{"number":`+strconv.Itoa(i)+`,"episodes":1,"in_library":1}`)
	}
	if got := showLib(`{"seasons":[` + strings.Join(many, ",") + `]}`); len(*got.Seasons) != 100 {
		t.Errorf("%d seasons, want 100", len(*got.Seasons))
	}
}
