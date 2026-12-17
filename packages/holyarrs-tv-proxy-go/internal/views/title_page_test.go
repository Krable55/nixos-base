package views

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestTitleMovieFixtureIsParsedToItsAllowlistedFields(t *testing.T) {
	page := ttlPage(t, "movie", "501", ttlFixture(t, "movie"))
	want := TitleDetails{
		Title: Title{Title: "Example Film", Kind: "movie", Summary: "Example overview.", Year: 2016, Genres: []string{"Comedy", "Crime"},
			Poster: "/img/t/w342/p501.jpg", Backdrop: "/img/t/w1280/b501.jpg", Mark: "available"},
		Logo: "/img/t/w500/logo501.png", Tagline: "An example line.", Certification: "R", Runtime: 116, Status: "Released",
		Released: "2016-05-20", Backdrops: []string{"/img/t/w780/x1.jpg", "/img/t/w780/x2.jpg"}, Studios: []string{"Example Studio"},
		Countries: []string{"US"}, Language: "en",
		Trailers: []TitleTrailer{{Name: "Main Trailer", Type: "Trailer", Official: true}, {Name: "Example Teaser", Type: "Teaser"}},
		Cast: []TitleCredit{{Name: "Example Person 1", Role: "actor", ID: "person:1", Character: "Lead Part", Portrait: "/img/t/h632/f1.jpg"},
			{Name: "Example Person 2", Role: "actor", ID: "person:2", Portrait: "/img/t/h632/f2.jpg"}},
		Crew:   []TitleCredit{{Name: "Example Person 3", Role: "director", ID: "person:3", Portrait: "/img/t/h632/f3.jpg"}},
		Budget: 50000000, Revenue: 71300000, Members: &TitleMembers{Value: 7.1, Votes: 9200},
	}
	if !reflect.DeepEqual(page.answer, want) {
		t.Errorf("answer:\n got %+v\nwant %+v", page.answer, want)
	}
	if page.titleID != 71 || page.quality != "HD" {
		t.Errorf("title id %d, quality %q; want 71, HD", page.titleID, page.quality)
	}
	if want := (&titleLead{Number: "1", Name: "Example Person 1", Character: "Lead Part"}); !reflect.DeepEqual(page.lead, want) {
		t.Errorf("lead %+v, want %+v", page.lead, want)
	}
	var ids []string
	for _, e := range page.similar {
		ids = append(ids, e.ID)
	}
	if !reflect.DeepEqual(ids, []string{"movie:502", "show:603"}) {
		t.Errorf("similar %v: the title itself is left out", ids)
	}
	if page.similar[0].Title.Mark != "available" {
		t.Errorf("similar keeps the item's library mark: %+v", page.similar[0].Title)
	}
}

func TestTitleShowFixtureHasSeasonsAndTheEpisodeRuntime(t *testing.T) {
	page := ttlPage(t, "show", "601", ttlFixture(t, "show"))
	a := page.answer
	if a.Runtime != 55 || a.Released != "2026-11-24" || a.Ended != "2026-11-24" || a.Status != "Ended" || a.Tagline != "Another line." {
		t.Errorf("show fields: %+v", a)
	}
	if a.Seasons == nil || !reflect.DeepEqual(*a.Seasons, []TitleSeason{{Number: 0, Episodes: 1}, {Number: 1, Episodes: 3, Year: 2026}}) {
		t.Errorf("seasons: %+v", a.Seasons)
	}
	if a.Budget != 0 || a.Revenue != 0 {
		t.Errorf("a show has no budget or revenue: %+v", a)
	}
	if len(a.Crew) != 1 || a.Crew[0].Role != "creator" || a.Crew[0].ID != "person:5" {
		t.Errorf("crew: %+v", a.Crew)
	}
	if page.lead == nil || page.lead.Number != "4" || page.lead.Character != "Show Lead" || page.titleID != 72 {
		t.Errorf("lead %+v, title id %d", page.lead, page.titleID)
	}
	if a.Members != nil {
		t.Errorf("no score and votes, no members: %+v", a.Members)
	}
}

func TestTitleShowAlwaysCarriesASeasonListMovieNever(t *testing.T) {
	bare := func(kind string) map[string]any {
		return map[string]any{"kind": kind, "tmdb_id": "7", "name": "Bare"}
	}
	show := ttlPage(t, "show", "7", bare("show"))
	if show.answer.Seasons == nil || len(*show.answer.Seasons) != 0 {
		t.Errorf("a show without seasons has an empty list: %+v", show.answer.Seasons)
	}
	movie := ttlPage(t, "movie", "7", bare("movie"))
	if movie.answer.Seasons != nil {
		t.Errorf("a movie has no seasons: %+v", movie.answer.Seasons)
	}
	// Seasons in a movie's body are ignored, budget in a show's body is ignored.
	m := bare("movie")
	m["seasons"] = ttlRaw(t, `[{"number":1,"episode_count":2}]`)
	m["ended"] = "x"
	m["dates"] = ttlRaw(t, `{"last_air":"2020-01-01"}`)
	if got := ttlPage(t, "movie", "7", m); got.answer.Seasons != nil || got.answer.Ended != "" {
		t.Errorf("movie took show fields: %+v", got.answer)
	}
	s := bare("show")
	s["budget"], s["revenue"] = ttlRaw(t, `5`), ttlRaw(t, `6`)
	if got := ttlPage(t, "show", "7", s); got.answer.Budget != 0 || got.answer.Revenue != 0 {
		t.Errorf("show took movie fields: %+v", got.answer)
	}
}

func TestTitleMainIsUnusableUnlessItIsThatTitle(t *testing.T) {
	ok := func() map[string]any { return map[string]any{"kind": "movie", "tmdb_id": "7", "name": "N"} }
	for _, c := range []struct {
		name string
		raw  any
		kind string
		id   string
	}{
		{"not an object", ttlRaw(t, `[1]`), "movie", "7"}, {"null", nil, "movie", "7"}, {"string", "x", "movie", "7"},
		{"other kind", map[string]any{"kind": "show", "tmdb_id": "7", "name": "N"}, "movie", "7"},
		{"no kind", map[string]any{"tmdb_id": "7", "name": "N"}, "movie", "7"},
		{"other id", ok(), "movie", "8"}, {"id is a number", map[string]any{"kind": "movie", "tmdb_id": ttlNum("7"), "name": "N"}, "movie", "7"},
		{"no id", map[string]any{"kind": "movie", "name": "N"}, "movie", "7"},
		{"no name", map[string]any{"kind": "movie", "tmdb_id": "7"}, "movie", "7"},
		{"blank name", map[string]any{"kind": "movie", "tmdb_id": "7", "name": "  \t "}, "movie", "7"},
		{"private name", map[string]any{"kind": "movie", "tmdb_id": "7", "name": "see http://x.test/a"}, "movie", "7"},
		{"markup only name", map[string]any{"kind": "movie", "tmdb_id": "7", "name": "<b></b>"}, "movie", "7"},
		{"name is a number", map[string]any{"kind": "movie", "tmdb_id": "7", "name": ttlNum("5")}, "movie", "7"},
		{"hidden is not true, but the id is other", map[string]any{"kind": "movie", "tmdb_id": "8", "name": "N", "hidden": true}, "movie", "7"},
		{"hidden of another kind", map[string]any{"kind": "show", "tmdb_id": "7", "name": "N", "hidden": true}, "movie", "7"},
	} {
		if got := ttlMain(t, c.kind, c.id, c.raw); got != nil {
			t.Errorf("%s: parse made %T, want nothing", c.name, got)
		}
	}
	for _, hidden := range []any{false, "true", ttlNum("1"), nil, "yes", []any{true}} {
		m := ok()
		m["hidden"] = hidden
		if _, usable := ttlMain(t, "movie", "7", m).(*titleMain); !usable {
			t.Errorf("hidden %v hides the title: only true does", hidden)
		}
	}
}

// A title the key's owner hid is gone (404): home and search drop it too. It is not an outage.
func TestTitleHiddenIsAbsentEvenWithoutAUsableName(t *testing.T) {
	for _, m := range []map[string]any{
		{"kind": "movie", "tmdb_id": "7", "name": "N", "hidden": true},
		{"kind": "movie", "tmdb_id": "7", "hidden": true},
		{"kind": "movie", "tmdb_id": "7", "name": "http://x.test", "hidden": true},
	} {
		got := ttlMain(t, "movie", "7", m)
		if _, gone := got.(Absent); !gone {
			t.Errorf("%v: parse made %T, want Absent", m, got)
		}
		if _, kept := got.(Unkept); !kept {
			t.Errorf("Absent must be an Unkept value, so that no cache keeps it")
		}
	}
}

func TestTitleCapsAndOrdersHold(t *testing.T) {
	items := func(n int, make func(i int) string) []any {
		var out []any
		for i := 0; i < n; i++ {
			out = append(out, ttlRaw(t, make(i)))
		}
		return out
	}
	m := map[string]any{"kind": "show", "tmdb_id": "7", "name": "Capped"}
	m["backdrops"] = items(7, func(i int) string { return `"` + ttlTMDB + `w1280/b` + strconv.Itoa(i) + `.jpg"` })
	m["studios"] = items(6, func(i int) string { return `"Studio ` + strconv.Itoa(i) + `"` })
	m["origin_country"] = items(7, func(i int) string { return `"U` + string(rune('A'+i)) + `"` })
	m["videos"] = items(15, func(i int) string { return `{"name":"V` + strconv.Itoa(i) + `","type":"Clip"}` })
	m["seasons"] = items(104, func(i int) string { return `{"number":` + strconv.Itoa(i) + `,"episode_count":1}` })
	var people []any
	for i := 1; i <= 25; i++ {
		people = append(people, ttlRaw(t, `{"name":"A`+strconv.Itoa(i)+`","role":"actor","id":"`+strconv.Itoa(i)+`"}`))
	}
	for i := 1; i <= 4; i++ {
		people = append(people, ttlRaw(t, `{"name":"C`+strconv.Itoa(i)+`","role":"creator","id":"`+strconv.Itoa(100+i)+`"}`))
		people = append(people, ttlRaw(t, `{"name":"D`+strconv.Itoa(i)+`","role":"director","id":"`+strconv.Itoa(200+i)+`"}`))
	}
	m["people"] = people
	m["similar"] = items(25, func(i int) string {
		return `{"tmdb_id":"` + strconv.Itoa(1000+i) + `","kind":"movie","name":"S` + strconv.Itoa(i) + `"}`
	})
	a := ttlPage(t, "show", "7", m)
	if n := len(a.answer.Backdrops); n != 4 {
		t.Errorf("%d backdrops, want 4", n)
	}
	if n := len(a.answer.Studios); n != 3 {
		t.Errorf("%d studios, want 3", n)
	}
	if want := []string{"UA", "UB", "UC", "UD"}; !reflect.DeepEqual(a.answer.Countries, want) {
		t.Errorf("countries %v, want %v", a.answer.Countries, want)
	}
	if n := len(a.answer.Trailers); n != 12 {
		t.Errorf("%d trailers, want 12", n)
	}
	if n := len(*a.answer.Seasons); n != 100 {
		t.Errorf("%d seasons, want 100", n)
	}
	if n := len(a.answer.Cast); n != 20 || a.answer.Cast[19].Name != "A20" {
		t.Errorf("%d cast, want the first 20", n)
	}
	var crew []string
	for _, c := range a.answer.Crew {
		crew = append(crew, c.Name)
	}
	if want := []string{"D1", "D2", "C1", "C2"}; !reflect.DeepEqual(crew, want) {
		t.Errorf("crew %v, want the first two directors then the first two creators", crew)
	}
	if n := len(a.similar); n != 18 {
		t.Errorf("%d similar, want 18", n)
	}
}

func TestTitleCreditsKeepOnlyNamedPeopleOfTheRole(t *testing.T) {
	m := map[string]any{"kind": "movie", "tmdb_id": "7", "name": "Cred"}
	m["people"] = ttlRaw(t, `[
	 {"name":"Ok One","role":"actor","id":"11","character":"Part","profile":"`+ttlTMDB+`w185/f.jpg"},
	 {"name":"Prefixed","role":"actor","id":"tmdb:12"},
	 {"name":"Zero","role":"actor","id":"0"},
	 {"name":"Leading","role":"actor","id":"012"},
	 {"name":"Letters","role":"actor","id":"abc"},
	 {"name":"Number","role":"actor","id":13},
	 {"name":"Null","role":"actor","id":null},
	 {"name":"Long","role":"actor","id":"1234567890123456789"},
	 {"name":"Eighteen","role":"actor","id":"123456789012345678"},
	 {"name":"Twice","role":"actor","id":"tmdb:tmdb:5"},
	 {"name":"Upper","role":"actor","id":"TMDB:5"},
	 {"name":"Newline","role":"actor","id":"5\n"},
	 {"name":"Wrong role","role":"writer","id":"14"},
	 {"name":"Role number","role":5,"id":"14"},
	 {"name":"","role":"actor","id":"15"},
	 {"name":"http://x.test","role":"actor","id":"16"},
	 {"role":"actor","id":"17"},
	 {"name":"Private char","role":"actor","id":"18","character":"mail me@x.test","profile":"https://evil.test/t/p/w185/f.jpg"},
	 "not an object", null, 7]`)
	got := ttlPage(t, "movie", "7", m).answer.Cast
	want := []TitleCredit{
		{Name: "Ok One", Role: "actor", ID: "person:11", Character: "Part", Portrait: "/img/t/h632/f.jpg"},
		{Name: "Prefixed", Role: "actor", ID: "person:12"}, {Name: "Zero", Role: "actor"}, {Name: "Leading", Role: "actor"},
		{Name: "Letters", Role: "actor"}, {Name: "Number", Role: "actor"}, {Name: "Null", Role: "actor"}, {Name: "Long", Role: "actor"},
		{Name: "Eighteen", Role: "actor", ID: "person:123456789012345678"}, {Name: "Twice", Role: "actor"}, {Name: "Upper", Role: "actor"},
		{Name: "Newline", Role: "actor"}, {Name: "Private char", Role: "actor", ID: "person:18"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("cast:\n got %+v\nwant %+v", got, want)
	}
}

func TestTitleLeadIsTheFirstActorWithATMDBId(t *testing.T) {
	m := func(people string) map[string]any {
		return map[string]any{"kind": "movie", "tmdb_id": "7", "name": "L", "people": ttlRaw(t, people)}
	}
	got := ttlPage(t, "movie", "7", m(`[{"name":"No Id","role":"actor"},{"name":"Has Id","role":"actor","id":"tmdb:9","character":"Boss"}]`)).lead
	if want := (&titleLead{Number: "9", Name: "Has Id", Character: "Boss"}); !reflect.DeepEqual(got, want) {
		t.Errorf("lead %+v, want %+v", got, want)
	}
	if got := ttlPage(t, "movie", "7", m(`[{"name":"No Id","role":"actor"},{"name":"Dir","role":"director","id":"9"}]`)).lead; got != nil {
		t.Errorf("only actors lead: %+v", got)
	}
	if got := ttlPage(t, "movie", "7", m(`[{"name":"Has Id","role":"actor","id":"9"}]`)).lead; got == nil || got.Character != "" {
		t.Errorf("a lead without a character has none: %+v", got)
	}
	// The lead is one of the first twenty actors shown, not any actor.
	var many []any
	for i := 1; i <= 20; i++ {
		many = append(many, map[string]any{"name": "A" + strconv.Itoa(i), "role": "actor"})
	}
	many = append(many, map[string]any{"name": "Late", "role": "actor", "id": "99"})
	if got := ttlPage(t, "movie", "7", map[string]any{"kind": "movie", "tmdb_id": "7", "name": "L", "people": many}).lead; got != nil {
		t.Errorf("an actor past the cast cap leads: %+v", got)
	}
	// A nameless first actor is skipped, as in the cast.
	if got := ttlPage(t, "movie", "7", m(`[{"role":"actor","id":"5"},{"name":"Second","role":"actor","id":"6"}]`)).lead; got == nil || got.Number != "6" {
		t.Errorf("lead %+v, want the second actor", got)
	}
}

func TestTitleScalarFieldsFollowPythonsRules(t *testing.T) {
	page := func(extra string) TitleDetails {
		m := map[string]any{"kind": "show", "tmdb_id": "7", "name": "Scalars"}
		for k, v := range ttlRaw(t, extra).(map[string]any) {
			m[k] = v
		}
		return ttlPage(t, "show", "7", m).answer
	}
	for _, c := range []struct {
		extra string
		check func(TitleDetails) bool
		name  string
	}{
		{`{"runtime_minutes":90,"episode_runtime":45}`, func(a TitleDetails) bool { return a.Runtime == 90 }, "runtime first"},
		{`{"runtime_minutes":0,"episode_runtime":45}`, func(a TitleDetails) bool { return a.Runtime == 45 }, "runtime 0 falls to the episode runtime"},
		{`{"runtime_minutes":2001,"episode_runtime":2000}`, func(a TitleDetails) bool { return a.Runtime == 2000 }, "runtime past 2000 falls through"},
		{`{"runtime_minutes":90.0}`, func(a TitleDetails) bool { return a.Runtime == 0 }, "a float runtime"},
		{`{"runtime_minutes":"90"}`, func(a TitleDetails) bool { return a.Runtime == 0 }, "a string runtime"},
		{`{"runtime_minutes":true}`, func(a TitleDetails) bool { return a.Runtime == 0 }, "a bool runtime"},
		{`{"dates":{"theaters":"2020-01-01","first_air":"2021-01-01","digital":"2022-01-01"}}`, func(a TitleDetails) bool { return a.Released == "2020-01-01" }, "theaters first"},
		{`{"dates":{"theaters":"nope","first_air":"2021-01-01","digital":"2022-01-01"}}`, func(a TitleDetails) bool { return a.Released == "2021-01-01" }, "an invalid theaters date falls through"},
		{`{"dates":{"first_air":5,"digital":"2022-01-01T05:00"}}`, func(a TitleDetails) bool { return a.Released == "2022-01-01" }, "digital last"},
		{`{"dates":{"last_air":"2023-05-06 x"}}`, func(a TitleDetails) bool { return a.Ended == "2023-05-06" && a.Released == "" }, "ended"},
		{`{"dates":"2020-01-01"}`, func(a TitleDetails) bool { return a.Released == "" && a.Ended == "" }, "dates is not an object"},
		{`{"dates":[]}`, func(a TitleDetails) bool { return a.Released == "" }, "dates is a list"},
		{`{"original_language":"en"}`, func(a TitleDetails) bool { return a.Language == "en" }, "language"},
		{`{"original_language":"fil"}`, func(a TitleDetails) bool { return a.Language == "fil" }, "three letter language"},
		{`{"original_language":"EN"}`, func(a TitleDetails) bool { return a.Language == "" }, "upper case language"},
		{`{"original_language":"e"}`, func(a TitleDetails) bool { return a.Language == "" }, "one letter language"},
		{`{"original_language":"engl"}`, func(a TitleDetails) bool { return a.Language == "" }, "four letter language"},
		{`{"original_language":"en\n"}`, func(a TitleDetails) bool { return a.Language == "" }, "language with a newline"},
		{`{"origin_country":["US","usa","U","gb","DE",5,null,"FR","JP","KR"]}`, func(a TitleDetails) bool { return reflect.DeepEqual(a.Countries, []string{"US", "DE", "FR", "JP"}) }, "countries"},
		{`{"origin_country":"US"}`, func(a TitleDetails) bool { return a.Countries == nil }, "countries not a list"},
		{`{"studios":["  A  ",5,"","B",null,"http://x.test","C","D"]}`, func(a TitleDetails) bool { return reflect.DeepEqual(a.Studios, []string{"A", "B", "C"}) }, "studios"},
		{`{"tagline":"Hi <b>there</b>","rating":"PG-13","status":"Returning Series"}`, func(a TitleDetails) bool {
			return a.Tagline == "Hi there" && a.Certification == "PG-13" && a.Status == "Returning Series"
		}, "plain text fields"},
		{`{"rating":"` + "ABCDEFGHIJKLM" + `"}`, func(a TitleDetails) bool { return a.Certification == "ABCDEFGHIJKL" }, "certification cut at 12"},
		{`{"score":7.25,"votes":10}`, func(a TitleDetails) bool { return a.Members != nil && a.Members.Value == 7.2 && a.Members.Votes == 10 }, "members round half to even"},
		{`{"score":7,"votes":1000000000}`, func(a TitleDetails) bool { return a.Members != nil && a.Members.Value == 7 }, "members at the vote cap"},
		{`{"score":7,"votes":1000000001}`, func(a TitleDetails) bool { return a.Members == nil }, "votes past the cap"},
		{`{"score":7,"votes":0}`, func(a TitleDetails) bool { return a.Members == nil }, "no votes, no members"},
		{`{"score":0.04,"votes":5}`, func(a TitleDetails) bool { return a.Members == nil }, "a score that rounds to 0 is none"},
		{`{"score":10.04,"votes":5}`, func(a TitleDetails) bool { return a.Members == nil }, "score past 10"},
		{`{"score":"7","votes":5}`, func(a TitleDetails) bool { return a.Members == nil }, "a string score"},
		{`{"score":7,"votes":5.0}`, func(a TitleDetails) bool { return a.Members == nil }, "a float vote count"},
		{`{"logo":"` + ttlTMDB + `w500/l.png"}`, func(a TitleDetails) bool { return a.Logo == "/img/t/w500/l.png" }, "logo"},
		{`{"logo":"` + ttlTMDB + `original/l.png"}`, func(a TitleDetails) bool { return a.Logo == "/img/t/w500/l.png" }, "logo is resized to w500"},
		{`{"logo":"https://assets.example.test/x.png"}`, func(a TitleDetails) bool { return a.Logo == "" }, "a foreign logo"},
		{`{"backdrops":["` + ttlTMDB + `w1280/a.jpg","https://evil.test/a.jpg",5,"/api/v1/artwork/tmdb/original/c.png","/api/v1/artwork/cacheart.jpg"]}`, func(a TitleDetails) bool {
			return reflect.DeepEqual(a.Backdrops, []string{"/img/t/w780/a.jpg", "/img/t/w780/c.png", "/img/c/cacheart.jpg"})
		}, "backdrops are art only, at w780"},
	} {
		if a := page(c.extra); !c.check(a) {
			t.Errorf("%s: %+v", c.name, a)
		}
	}
	movie := func(extra string) TitleDetails {
		m := map[string]any{"kind": "movie", "tmdb_id": "7", "name": "Money"}
		for k, v := range ttlRaw(t, extra).(map[string]any) {
			m[k] = v
		}
		return ttlPage(t, "movie", "7", m).answer
	}
	for _, c := range []struct {
		extra          string
		budget, revnue int64
	}{
		{`{"budget":1,"revenue":1}`, 1, 1}, {`{"budget":1000000000000,"revenue":10000000000000}`, 1e12, 1e13},
		{`{"budget":1000000000001,"revenue":10000000000001}`, 0, 0}, {`{"budget":0,"revenue":0}`, 0, 0}, {`{"budget":-5}`, 0, 0},
		{`{"budget":5.0}`, 0, 0}, {`{"budget":"5"}`, 0, 0}, {`{"budget":true}`, 0, 0},
	} {
		if a := movie(c.extra); a.Budget != c.budget || a.Revenue != c.revnue {
			t.Errorf("%s: budget %d revenue %d", c.extra, a.Budget, a.Revenue)
		}
	}
}

func TestTitleTrailersAreNamesAndKindsNeverKeys(t *testing.T) {
	m := map[string]any{"kind": "movie", "tmdb_id": "7", "name": "Clips"}
	m["videos"] = ttlRaw(t, `[
	 {"key":"SECRETKEY1","name":"Main","type":"Trailer","official":true},
	 {"key":"SECRETKEY2","name":"Teaser","type":"Teaser","official":"true"},
	 {"key":"SECRETKEY3","name":"","type":"Clip"},
	 {"key":"SECRETKEY4","name":"No type"},
	 {"key":"SECRETKEY5","name":"Link http://x.test/v","type":"Clip"},
	 {"key":"SECRETKEY6","name":"<i>Tagged</i>","type":"Featurette","official":false},
	 {"key":"SECRETKEY7","name":"`+string(make([]byte, 0))+`Long name that goes on and on and on and on and on and on and on and on and on and on and on and ends","type":"A very long type name that is cut"},
	 "x", null]`)
	got := ttlPage(t, "movie", "7", m).answer.Trailers
	if len(got) != 4 {
		t.Fatalf("%d trailers: %+v", len(got), got)
	}
	if got[0] != (TitleTrailer{Name: "Main", Type: "Trailer", Official: true}) {
		t.Errorf("first %+v", got[0])
	}
	if got[1].Official {
		t.Errorf("official is true only for a JSON true: %+v", got[1])
	}
	if got[2] != (TitleTrailer{Name: "Tagged", Type: "Featurette"}) {
		t.Errorf("third %+v", got[2])
	}
	if len(got[3].Name) > 80 || len(got[3].Type) > 24 || got[3].Name == "" || got[3].Type == "" {
		t.Errorf("fourth is cut to 80 and 24 units: %+v", got[3])
	}
	body := ttlJSON(t, got)
	for i := 1; i <= 7; i++ {
		if contains(body, "SECRETKEY"+strconv.Itoa(i)) {
			t.Errorf("a YouTube key is in the trailers: %s", body)
		}
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
func TestTitleQualityAndLibraryIdAreChecked(t *testing.T) {
	page := func(extra string) *titleMain {
		m := map[string]any{"kind": "movie", "tmdb_id": "7", "name": "Q"}
		for k, v := range ttlRaw(t, extra).(map[string]any) {
			m[k] = v
		}
		return ttlPage(t, "movie", "7", m)
	}
	for _, c := range []struct {
		extra   string
		quality string
		id      int64
	}{
		{`{"quality":"HD","title_id":1}`, "HD", 1}, {`{"quality":"4K","title_id":1000000000000000}`, "4K", 1e15},
		{`{"quality":"hd","title_id":0}`, "", 0}, {`{"quality":"SD","title_id":1000000000000001}`, "", 0}, {`{"quality":["HD"],"title_id":-4}`, "", 0},
		{`{"quality":"HD ","title_id":"71"}`, "", 0}, {`{"quality":4,"title_id":71.0}`, "", 0}, {`{"quality":null,"title_id":true}`, "", 0},
		{`{"quality":"4k"}`, "", 0}, {`{"title_id":5}`, "", 5},
	} {
		if got := page(c.extra); got.quality != c.quality || got.titleID != c.id {
			t.Errorf("%s: quality %q id %d", c.extra, got.quality, got.titleID)
		}
	}
}

func TestTitleSimilarHasNoDuplicateFilterAndKeepsFreshness(t *testing.T) {
	m := map[string]any{"kind": "movie", "tmdb_id": "7", "name": "Sim"}
	m["similar"] = ttlRaw(t, `[
	 {"tmdb_id":"8","kind":"movie","name":"Eight","fresh":{"kind":"new_release","text":"Out now"}},
	 {"tmdb_id":"8","kind":"movie","name":"Eight again"},
	 {"tmdb_id":"7","kind":"movie","name":"Itself"},
	 {"tmdb_id":"7","kind":"show","name":"Same number, a show"},
	 {"tmdb_id":"9","kind":"movie","name":"http://x.test"},
	 {"tmdb_id":"10","kind":"movie","name":"<b>Ten</b> &amp; co"}]`)
	got := ttlPage(t, "movie", "7", m).similar
	var names []string
	for _, e := range got {
		names = append(names, e.ID+"="+e.Title.Title)
	}
	if want := []string{"movie:8=Eight", "movie:8=Eight again", "show:7=Same number, a show", "movie:10=Ten & co"}; !reflect.DeepEqual(names, want) {
		t.Errorf("similar %v, want %v", names, want)
	}
	if got[0].Extra.Fresh == nil || got[0].Extra.Fresh.Text != "Out now" {
		t.Errorf("the freshness strip stays with the listing: %+v", got[0].Extra)
	}
}

func TestTitleMainBodyIsNotChangedByParsing(t *testing.T) {
	raw := ttlFixture(t, "movie")
	before := ttlJSON(t, raw)
	ttlMain(t, "movie", "501", raw)
	if after := ttlJSON(t, raw); after != before {
		t.Errorf("parsing changed the upstream body")
	}
}
