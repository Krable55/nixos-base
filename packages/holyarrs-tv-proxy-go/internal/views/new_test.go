package views

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/contract"
)

func bnewNewPath(kind string, n int) string {
	return "/api/v1/explore/new?type=" + kind + "&page=" + bnewItoa(n)
}

func bnewNewFixtures(t testing.TB, kind string) *bnewFake {
	t.Helper()
	return bnewNewFake(map[string]any{bnewNewPath(kind, 0): bnewFixture(t, "new", "page0"), bnewNewPath(kind, 1): bnewFixture(t, "new", "page1")})
}

// bnewPage is an upstream explore/new body.
func bnewPage(building, more bool, hero string, rows ...string) string {
	b, _ := json.Marshal(building)
	m, _ := json.Marshal(more)
	return `{"building":` + string(b) + `,"more":` + string(m) + `,"hero":` + hero + `,"rows":[` + strings.Join(rows, ",") + `]}`
}

func bnewNPRow(id, title string, items ...string) string {
	return `{"id":"` + id + `","title":"` + title + `","items":[` + strings.Join(items, ",") + `]}`
}

func bnewNPItem(id int, kind string, extra string) string {
	if extra != "" {
		extra = "," + extra
	}
	return `{"tmdb_id":"` + bnewItoa(id) + `","kind":"` + kind + `","name":"Title ` + bnewItoa(id) + `"` + extra + `}`
}

func bnewPopularOK(t *testing.T, kind string, f *bnewFake) (*PopularResponse, []byte) {
	t.Helper()
	resp, body, err := NewPopular(kind, f.load)
	if err != nil {
		t.Fatalf("NewPopular(%q): %v", kind, err)
	}
	return resp, body
}

func bnewRowsOK(t *testing.T, kind string, n int, f *bnewFake) (*PopularPageResponse, []byte) {
	t.Helper()
	resp, body, err := NewPopularRows(kind, n, f.load)
	if err != nil {
		t.Fatalf("NewPopularRows(%q,%d): %v", kind, n, err)
	}
	return resp, body
}

func bnewRowIDs(rows []Row) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r.ID)
	}
	return out
}

func TestNewPopularSpecMatchesPython(t *testing.T) {
	s := PopularSpec("shows", 3)
	if s.Name != "explore new shows 3" || s.Path != "/api/v1/explore/new?type=shows&page=3" {
		t.Errorf("spec = %q %q", s.Name, s.Path)
	}
}

func TestNewPopularFixturePage0(t *testing.T) {
	f := bnewNewFixtures(t, "all")
	resp, body := bnewPopularOK(t, "all", f)
	if resp.SchemaVersion != 2 || resp.Type != "all" || resp.Source != "live" || resp.Building || resp.GeneratedAt != "2026-01-15T12:00:00Z" {
		t.Errorf("envelope = %+v", resp)
	}
	if !slices.Equal(bnewRowIDs(resp.Rows), []string{"np_watching", "np_acclaimed", "np_services", "np_episodes", "np_picks"}) || !resp.More {
		t.Errorf("rows = %v more=%v", bnewRowIDs(resp.Rows), resp.More)
	}
	type badge struct{ id, badge string }
	var heroes []badge
	for _, h := range resp.Hero {
		heroes = append(heroes, badge{h.ID, h.Badge})
	}
	want := []badge{{"show:100", "New season"}, {"movie:200", "#3 on Netflix"}, {"show:101", "#7 on Max"}, {"movie:201", ""}, {"show:102", "New this week"}, {"movie:202", "New this week"}}
	if !slices.Equal(heroes, want) {
		t.Errorf("hero = %v, want %v", heroes, want)
	}
	if resp.Hero[3].Fresh == nil || resp.Hero[3].Fresh.Kind != "coming" || resp.Hero[1].Fresh != nil {
		t.Errorf("hero fresh = %+v / %+v", resp.Hero[3].Fresh, resp.Hero[1].Fresh)
	}
	if !slices.Equal(f.calls[0], []string{"explore new all 0"}) || len(f.calls) != 1 {
		t.Errorf("calls = %v", f.calls)
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"schema_version", "generated_at", "source", "type", "building", "titles", "hero", "rows", "more"} {
		if _, ok := wire[key]; !ok {
			t.Errorf("body lacks %q", key)
		}
	}
	if len(wire) != 9 {
		t.Errorf("body keys = %d: %v", len(wire), wire)
	}
	if !resp.Kept() {
		t.Error("a live page with a hero is kept")
	}
}

func TestNewPopularFixturePage1(t *testing.T) {
	f := bnewNewFixtures(t, "all")
	resp, body := bnewRowsOK(t, "all", 1, f)
	if !slices.Equal(bnewRowIDs(resp.Rows), []string{"np_series", "np_cinema", "np_genre", "np_world"}) || resp.More || resp.Page != 1 {
		t.Errorf("page = %+v", resp)
	}
	if !slices.Equal(f.calls[0], []string{"explore new all 0"}) || !slices.Equal(f.calls[1], []string{"explore new all 1"}) || len(f.calls) != 2 {
		t.Errorf("calls = %v (page 0 is read first so HolyArrs removes its duplicates)", f.calls)
	}
	var wire map[string]json.RawMessage
	_ = json.Unmarshal(body, &wire)
	if _, ok := wire["hero"]; ok {
		t.Error("a later page has no hero")
	}
	for _, key := range []string{"schema_version", "generated_at", "source", "type", "building", "page", "titles", "rows", "more"} {
		if _, ok := wire[key]; !ok {
			t.Errorf("body lacks %q", key)
		}
	}
	if len(wire) != 9 {
		t.Errorf("keys = %v", wire)
	}
}

func TestNewPopularNeverSendsUnlistedFields(t *testing.T) {
	item := `{"tmdb_id":"5","kind":"movie","name":"Five","following":true,"rail":"x","services_set":true,"trailer_key":"SECRETKEY123",
	  "title_id":9,"streaming":{"rank":2,"name":"Net","url":"https://x.test/watch"},"added_by":"someone","fresh":{"kind":"new_release","text":"New","extra":"zzz"},
	  "poster":"https://image.tmdb.org/t/p/w342/p.jpg","backdrop":"https://tracker.test/b.jpg?token=abc"}`
	body := `{"building":false,"more":false,"rail":[1],"services_set":true,"following":["a"],"hero":[` + item + `],"rows":[` + bnewNPRow("np_picks", "Picks", item) + `]}`
	f := bnewNewFake(map[string]any{bnewNewPath("movies", 0): bnewDecode(t, body)})
	_, out := bnewPopularOK(t, "movies", f)
	for _, leak := range []string{`"following"`, `"rail"`, `"services_set"`, "SECRETKEY123", "title_id", "streaming", "someone", "tracker.test", "x.test", "zzz", "token", `"extra"`, "added_by", "trailer_key"} {
		if strings.Contains(string(out), leak) {
			t.Errorf("answer leaks %q: %s", leak, out)
		}
	}
	if !strings.Contains(string(out), `"trailer":true`) || !strings.Contains(string(out), `"/img/t/w342/p.jpg"`) {
		t.Errorf("answer lost the allowlisted fields: %s", out)
	}
}

func TestNewPopularRowRules(t *testing.T) {
	items := func(first, n int, kind string) []string {
		var out []string
		for i := 0; i < n; i++ {
			out = append(out, bnewNPItem(first+i, kind, ""))
		}
		return out
	}
	rows := []string{
		bnewNPRow("np_watching", "Watching", items(1, 25, "movie")...),                 // 20 cap
		bnewNPRow("np_watching", "Watching again", items(100, 2, "movie")...),          // duplicate id
		bnewNPRow("np_empty", "Nothing", items(1, 0, "movie")...),                      // no items: not listed
		bnewNPRow("np_empty", "Second chance", items(200, 2, "movie")...),              // an unlisted row does not claim its id
		bnewNPRow("np_UPPER", "Upper", items(300, 1, "movie")...),                      // id syntax
		bnewNPRow("np_"+strings.Repeat("a", 41), "Long", items(310, 1, "movie")...),    // 41 chars after np_
		bnewNPRow("np_"+strings.Repeat("a", 40), "Longest", items(320, 1, "movie")...), // 40 is fine
		bnewNPRow("np_", "Bare", items(330, 1, "movie")...),                            // needs one char
		bnewNPRow("np_x\\n", "Newline", items(340, 1, "movie")...),                     // trailing newline refused
		bnewNPRow("xx_row", "Prefix", items(350, 1, "movie")...),                       // not np_
		bnewNPRow("np_blank", "   ", items(360, 1, "movie")...),                        // blank heading
		`{"id":7,"title":"Numeric id","items":[` + bnewNPItem(370, "movie", "") + `]}`, // id must be text
		`{"id":"np_sub","title":"Sub","subtitle":"  Sub  line ","items":[` + bnewNPItem(380, "movie", "") + `]}`,
	}
	f := bnewNewFake(map[string]any{bnewNewPath("all", 0): bnewDecode(t, bnewPage(false, false, `[]`, rows...))})
	resp, _, err := NewPopularRows("all", 0, f.load)
	if !errors.Is(err, ErrBadPage) || resp != nil {
		t.Errorf("page 0 is not a rows page: %v", err)
	}
	// Page 0 lists the first five rows.
	page0, _ := bnewPopularOK(t, "all", f)
	if got := bnewRowIDs(page0.Rows); !slices.Equal(got, []string{"np_watching", "np_empty", "np_" + strings.Repeat("a", 40), "np_sub"}) {
		t.Errorf("rows = %v", got)
	}
	if len(page0.Rows[0].Items) != 20 {
		t.Errorf("a row keeps %d items, want 20", len(page0.Rows[0].Items))
	}
	if page0.Rows[1].Heading != "Second chance" || len(page0.Rows[1].Items) != 2 {
		t.Errorf("np_empty = %+v", page0.Rows[1])
	}
	// With the later rows on a page of their own.
	f = bnewNewFake(map[string]any{bnewNewPath("all", 0): bnewDecode(t, bnewPage(false, true, `[]`)), bnewNewPath("all", 1): bnewDecode(t, bnewPage(false, false, `[]`, rows[4:]...))})
	later, _ := bnewRowsOK(t, "all", 1, f)
	if got := bnewRowIDs(later.Rows); !slices.Equal(got, []string{"np_" + strings.Repeat("a", 40), "np_sub"}) {
		t.Errorf("page rows = %v", got)
	}
	if later.Rows[1].Subtitle != "Sub line" {
		t.Errorf("subtitle = %q", later.Rows[1].Subtitle)
	}
	if later.Rows[0].Type != "np_"+strings.Repeat("a", 40) || later.Rows[0].Layout != "wide" {
		t.Errorf("meta = %+v", later.Rows[0].RowMeta)
	}
}

func TestNewPopularRankedRows(t *testing.T) {
	var shows, movies []string
	for i := 0; i < 14; i++ {
		shows = append(shows, bnewNPItem(500+i, "show", `"rank":99`))
		movies = append(movies, bnewNPItem(600+i, "movie", `"rank":3`))
	}
	mixed := append(append([]string{}, shows[:3]...), movies[:3]...)
	rows := []string{bnewNPRow("np_top_shows", "Top shows", mixed...), bnewNPRow("np_top_movies", "Top movies", movies...)}
	for kind, want := range map[string][]string{"all": {"np_top_shows", "np_top_movies"}, "shows": {"np_top_shows"}, "movies": {"np_top_movies"}} {
		f := bnewNewFake(map[string]any{bnewNewPath(kind, 0): bnewDecode(t, bnewPage(false, false, `[]`, rows...))})
		resp, _ := bnewPopularOK(t, kind, f)
		if !slices.Equal(bnewRowIDs(resp.Rows), want) {
			t.Errorf("%s: rows %v, want %v", kind, bnewRowIDs(resp.Rows), want)
		}
		for _, r := range resp.Rows {
			if r.Layout != "ranked" {
				t.Errorf("%s layout = %q", r.ID, r.Layout)
			}
			for n, it := range r.Items {
				if it.Rank != n+1 {
					t.Errorf("%s item %d rank = %d (ranked in order from 1, never the upstream rank)", r.ID, n, it.Rank)
				}
			}
			if r.ID == "np_top_shows" && len(r.Items) != 3 {
				t.Errorf("np_top_shows kept %d, want only its 3 shows", len(r.Items))
			}
			if r.ID == "np_top_movies" && len(r.Items) != RankedCap {
				t.Errorf("np_top_movies kept %d, want %d", len(r.Items), RankedCap)
			}
		}
	}
}

func TestNewPopularKindFilterAndHeroRules(t *testing.T) {
	var hero []string
	for i := 0; i < 9; i++ {
		kind := "movie"
		if i%2 == 1 {
			kind = "show"
		}
		hero = append(hero, bnewNPItem(10+i, kind, ""))
	}
	hero = append(hero[:1], append([]string{hero[0]}, hero[1:]...)...) // a duplicate of the first
	rows := bnewNPRow("np_picks", "Picks", bnewNPItem(1, "movie", ""), bnewNPItem(2, "show", ""))
	body := bnewPage(false, false, "["+strings.Join(hero, ",")+"]", rows)
	for _, tc := range []struct {
		kind  string
		first []string
		rows  int
	}{{"all", []string{"movie:10", "show:11", "movie:12", "show:13", "movie:14", "show:15"}, 2},
		{"movies", []string{"movie:10", "movie:12", "movie:14", "movie:16", "movie:18"}, 1},
		{"shows", []string{"show:11", "show:13", "show:15", "show:17"}, 1}} {
		f := bnewNewFake(map[string]any{bnewNewPath(tc.kind, 0): bnewDecode(t, body)})
		resp, _ := bnewPopularOK(t, tc.kind, f)
		var ids []string
		for _, h := range resp.Hero {
			ids = append(ids, h.ID)
		}
		if !slices.Equal(ids, tc.first) {
			t.Errorf("%s hero = %v, want %v", tc.kind, ids, tc.first)
		}
		if len(resp.Rows[0].Items) != tc.rows {
			t.Errorf("%s row items = %d, want %d", tc.kind, len(resp.Rows[0].Items), tc.rows)
		}
	}
}

func TestNewPopularHeroBadgeRules(t *testing.T) {
	long := strings.Repeat("N", 40)
	cases := []struct {
		name, extra, kind string
		want              string
	}{
		{"new season of a show", `"fresh":{"kind":"new_season","text":"New"},"streaming":{"rank":1,"name":"Net"}`, "show", "New season"},
		{"new season of a movie is not one", `"fresh":{"kind":"new_season","text":"New"}`, "movie", "New this week"},
		{"rank beats fresh", `"fresh":{"kind":"new_release","text":"New"},"streaming":{"rank":10,"name":"Net"}`, "movie", "#10 on Net"},
		{"rank 0", `"fresh":{"kind":"coming","text":"Soon"},"streaming":{"rank":0,"name":"Net"}`, "movie", ""},
		{"rank 11", `"streaming":{"rank":11,"name":"Net"}`, "movie", ""},
		{"float rank", `"streaming":{"rank":2.0,"name":"Net"}`, "movie", ""},
		{"bool rank", `"streaming":{"rank":true,"name":"Net"}`, "movie", ""},
		{"string rank", `"streaming":{"rank":"2","name":"Net"}`, "movie", ""},
		{"name cut to 24 units", `"streaming":{"rank":2,"name":"` + long + `"}`, "movie", "#2 on " + strings.Repeat("N", 18)},
		{"two digit rank leaves 17", `"streaming":{"rank":10,"name":"` + long + `"}`, "movie", "#10 on " + strings.Repeat("N", 17)},
		{"cut leaves trailing space", `"streaming":{"rank":2,"name":"` + strings.Repeat("N", 17) + ` ` + long + `"}`, "movie", "#2 on " + strings.Repeat("N", 17)},
		{"no name", `"streaming":{"rank":2}`, "movie", ""},
		{"blank name", `"streaming":{"rank":2,"name":"  "},"fresh":{"kind":"new_episode","text":"E"}`, "movie", "New this week"},
		{"private name", `"streaming":{"rank":2,"name":"watch at www.net.test"},"fresh":{"kind":"coming","text":"Soon"}`, "movie", ""},
		{"markup name", `"streaming":{"rank":2,"name":"<b>Net</b>"}`, "movie", "#2 on Net"},
		{"entity markup name", `"streaming":{"rank":2,"name":"&lt;b&gt;Net&lt;/b&gt;"}`, "movie", "#2 on Net"},
		{"streaming not an object", `"streaming":[{"rank":2,"name":"Net"}]`, "movie", ""},
		{"coming only", `"fresh":{"kind":"coming","text":"Feb 3"}`, "movie", ""},
		{"season_coming", `"fresh":{"kind":"season_coming","text":"Soon"}`, "show", "New this week"},
		{"fresh with a blank text is none", `"fresh":{"kind":"new_release","text":"   "}`, "movie", ""},
		{"fresh with a bad kind is none", `"fresh":{"kind":"New Release","text":"New"}`, "movie", ""},
		{"fresh text private", `"fresh":{"kind":"new_release","text":"see http://x.test"}`, "movie", ""},
	}
	for _, c := range cases {
		body := bnewPage(false, false, `[`+bnewNPItem(1, c.kind, c.extra)+`]`, bnewNPRow("np_picks", "P", bnewNPItem(2, "movie", "")))
		f := bnewNewFake(map[string]any{bnewNewPath("all", 0): bnewDecode(t, body)})
		resp, _ := bnewPopularOK(t, "all", f)
		if len(resp.Hero) != 1 || resp.Hero[0].Badge != c.want {
			t.Errorf("%s: hero = %+v, want badge %q", c.name, resp.Hero, c.want)
		}
	}
}

func TestNewPopularPlainTextStripsMarkupAndPrivateText(t *testing.T) {
	item := func(id int, name, overview string) string {
		n, _ := json.Marshal(name)
		o, _ := json.Marshal(overview)
		return `{"tmdb_id":"` + bnewItoa(id) + `","kind":"movie","name":` + string(n) + `,"overview":` + string(o) + `,"genres":["<i>Drama</i>","mail me@x.test","  ","Comedy","Action","Horror"]}`
	}
	rows := bnewNPRow("np_picks", "P &amp; <b>Q</b>",
		item(1, "A <script>x</script> B", "Fine &lt;b&gt;bold&lt;/b&gt; text"),
		item(2, "See http://evil.test/x", "ok"),
		item(3, "Fine name", "call bearer abc or api/v1 at host.internal"),
		item(4, "Email a@b.test", "ok"),
		item(5, "Ünï &#x1F600; name&nbsp;two", "tab\tand\nnewline   spaces"),
		item(6, "&amp;lt;i&amp;gt;double&amp;lt;/i&amp;gt;", "x"),
	)
	f := bnewNewFake(map[string]any{bnewNewPath("movies", 0): bnewDecode(t, bnewPage(false, false, `[]`, rows))})
	p := PopularSpec("movies", 0).Parse(f.raws[bnewNewPath("movies", 0)])
	if _, ok := p.(*PopularPending); !ok {
		t.Fatalf("hero-less page 0 with rows must be pending, got %T", p)
	}
	resp, _ := bnewPopularOK(t, "movies", f)
	if resp.Rows[0].Heading != "P & Q" {
		t.Errorf("heading = %q", resp.Rows[0].Heading)
	}
	if got := len(resp.Rows[0].Items); got != 4 {
		t.Fatalf("%d items, want 4 (a private name drops the title)", got)
	}
	a := resp.Titles["movie:1"]
	if a.Title != "A x B" || a.Summary != "Fine bold text" {
		t.Errorf("movie:1 = %q / %q", a.Title, a.Summary)
	}
	if !slices.Equal(a.Genres, []string{"Drama", "Comedy", "Action"}) {
		t.Errorf("genres = %v (private and blank genres go, three at most)", a.Genres)
	}
	if got := resp.Titles["movie:3"].Summary; got != "" {
		t.Errorf("a private overview is omitted whole, got %q", got)
	}
	if got := resp.Titles["movie:5"]; got.Title != "Ünï 😀 name two" || got.Summary != "tab and newline spaces" {
		t.Errorf("movie:5 = %q / %q", got.Title, got.Summary)
	}
	if got := resp.Titles["movie:6"].Title; got != "double" {
		t.Errorf("entities decode up to three times: %q", got)
	}
}

func TestNewPopularBuildingAndPendingPagesAreNeverKept(t *testing.T) {
	rows := bnewNPRow("np_picks", "P", bnewNPItem(2, "movie", ""))
	heroOne := `[` + bnewNPItem(1, "movie", "") + `]`
	for _, tc := range []struct {
		name, body string
		pending    bool
	}{
		{"building", bnewPage(true, true, heroOne, rows), true},
		{"building without hero", bnewPage(true, false, `[]`, rows), true},
		{"building without rows", bnewPage(true, false, `[]`), true},
		{"rows but no hero", bnewPage(false, true, `[]`, rows), true},
		{"hero but no rows", bnewPage(false, true, heroOne), false},
		{"nothing at all", bnewPage(false, false, `[]`), false},
		{"hero and rows", bnewPage(false, true, heroOne, rows), false},
		{"building flag must be true", strings.Replace(bnewPage(false, true, heroOne, rows), `"building":false`, `"building":"true"`, 1), false},
	} {
		v := PopularSpec("all", 0).Parse(bnewDecode(t, tc.body))
		_, isPending := v.(*PopularPending)
		if isPending != tc.pending {
			t.Errorf("%s: parsed to %T, pending want %v", tc.name, v, tc.pending)
		}
		if isPending {
			if _, ok := v.(Unkept); !ok {
				t.Errorf("%s: pending is not Unkept", tc.name)
			}
		}
		if v == nil {
			t.Errorf("%s: parsed to nothing", tc.name)
		}
	}
	// What the TV is sent for each, and whether a cache may keep it.
	f := bnewNewFake(map[string]any{bnewNewPath("all", 0): bnewDecode(t, bnewPage(true, true, heroOne, rows))})
	resp, _ := bnewPopularOK(t, "all", f)
	if !resp.Building || resp.Source != "partial" || resp.Kept() {
		t.Errorf("building: %+v kept=%v", resp, resp.Kept())
	}
	f = bnewNewFake(map[string]any{bnewNewPath("all", 0): bnewDecode(t, bnewPage(false, true, `[]`, rows))})
	resp, _ = bnewPopularOK(t, "all", f)
	if resp.Building || resp.Source != "partial" || resp.Kept() || len(resp.Hero) != 0 {
		t.Errorf("rows without a hero: %+v kept=%v", resp, resp.Kept())
	}
	f = bnewNewFake(map[string]any{bnewNewPath("all", 0): bnewDecode(t, bnewPage(false, false, `[]`))})
	resp, _ = bnewPopularOK(t, "all", f)
	if resp.Source != "live" || !resp.Kept() || resp.Hero == nil || resp.Rows == nil {
		t.Errorf("an empty page is kept and encodes lists: %+v", resp)
	}
}

func TestNewPopularStaleAndStamp(t *testing.T) {
	rows := bnewNPRow("np_picks", "P", bnewNPItem(2, "movie", ""))
	hero := `[` + bnewNPItem(1, "movie", "") + `]`
	f := bnewNewFake(map[string]any{bnewNewPath("all", 0): bnewDecode(t, bnewPage(false, false, hero, rows))})
	f.stale[bnewNewPath("all", 0)] = true
	f.fetched[bnewNewPath("all", 0)] = bnewBase.Add(-2 * time.Hour)
	resp, _ := bnewPopularOK(t, "all", f)
	if resp.Source != "stale" || resp.GeneratedAt != "2026-01-15T10:00:00Z" {
		t.Errorf("stale = %q %q", resp.Source, resp.GeneratedAt)
	}
	// A pending (unkept) page is stamped when it was fetched, and is never stale.
	f = bnewNewFake(map[string]any{bnewNewPath("all", 0): bnewDecode(t, bnewPage(false, false, `[]`, rows))})
	f.now = bnewBase.Add(33 * time.Second)
	f.stale[bnewNewPath("all", 0)] = true
	resp, _ = bnewPopularOK(t, "all", f)
	if resp.Source != "partial" || resp.GeneratedAt != "2026-01-15T12:00:33Z" {
		t.Errorf("pending = %q %q", resp.Source, resp.GeneratedAt)
	}
	// A building page is partial even when the cache says stale.
	f = bnewNewFake(map[string]any{bnewNewPath("all", 0): bnewDecode(t, bnewPage(true, false, hero, rows))})
	f.stale[bnewNewPath("all", 0)] = true
	if resp, _ = bnewPopularOK(t, "all", f); resp.Source != "partial" {
		t.Errorf("building = %q", resp.Source)
	}
}

func TestNewPopularRejectsBadInput(t *testing.T) {
	f := bnewNewFixtures(t, "all")
	for _, kind := range []string{"", "x", "ALL", "all ", "movie"} {
		if _, _, err := NewPopular(kind, f.load); !errors.Is(err, ErrBadType) {
			t.Errorf("type %q: %v", kind, err)
		}
		if _, _, err := NewPopularRows(kind, 1, f.load); !errors.Is(err, ErrBadType) {
			t.Errorf("rows type %q: %v", kind, err)
		}
	}
	for _, n := range []int{-1, 0, 6, 7, 100, 1 << 40} {
		if _, _, err := NewPopularRows("all", n, f.load); !errors.Is(err, ErrBadPage) {
			t.Errorf("page %d: %v", n, err)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("refused input loaded %v", f.calls)
	}
}

func TestNewPopularHolesAreUnavailable(t *testing.T) {
	rows := bnewNPRow("np_picks", "P", bnewNPItem(2, "movie", ""))
	hero := `[` + bnewNPItem(1, "movie", "") + `]`
	f := bnewNewFake(map[string]any{})
	if _, _, err := NewPopular("all", f.load); !errors.Is(err, ErrUnavailable) {
		t.Errorf("no page 0: %v", err)
	}
	f = bnewNewFake(map[string]any{})
	if _, _, err := NewPopularRows("all", 1, f.load); !errors.Is(err, ErrUnavailable) || len(f.calls) != 1 {
		t.Errorf("no page 0 for rows: %v after %v", err, f.calls)
	}
	// Page 0 only: the later page cannot be placed without page N.
	f = bnewNewFake(map[string]any{bnewNewPath("all", 0): bnewDecode(t, bnewPage(false, true, hero, rows))})
	if _, _, err := NewPopularRows("all", 2, f.load); !errors.Is(err, ErrUnavailable) || len(f.calls) != 2 {
		t.Errorf("no page 2: %v after %v", err, f.calls)
	}
	// An upstream 404 is an outage for this view, not a 404.
	f.missing[bnewNewPath("all", 2)] = true
	if _, _, err := NewPopularRows("all", 2, f.load); !errors.Is(err, ErrUnavailable) {
		t.Errorf("absent page: %v", err)
	}
	for _, v := range []any{42, nil, "x", (*PopularValue)(nil)} {
		odd := func(specs []Spec) map[string]Part {
			return map[string]Part{specs[0].Name: {Fetched: bnewBase, Value: v}}
		}
		if _, _, err := NewPopular("all", odd); !errors.Is(err, ErrUnavailable) {
			t.Errorf("odd part %T: %v", v, err)
		}
		if _, _, err := NewPopularRows("all", 1, odd); !errors.Is(err, ErrUnavailable) {
			t.Errorf("odd rows part %T: %v", v, err)
		}
	}
	if v := PopularSpec("all", 0).Parse(bnewDecode(t, `{"rows":{}}`)); v != nil {
		t.Errorf("rows must be a list: %v", v)
	}
	for _, body := range []string{`[]`, `null`, `"x"`, `{}`, `{"hero":[]}`} {
		if v := PopularSpec("all", 0).Parse(bnewDecode(t, body)); v != nil {
			t.Errorf("%s parsed to %v", body, v)
		}
	}
}

func TestNewPopularRowsBuildingPageZeroReadsNoMore(t *testing.T) {
	rows := bnewNPRow("np_picks", "P", bnewNPItem(2, "movie", ""))
	f := bnewNewFake(map[string]any{bnewNewPath("all", 0): bnewDecode(t, bnewPage(true, true, `[]`, rows)),
		bnewNewPath("all", 3): bnewDecode(t, bnewPage(false, true, `[]`, rows))})
	f.now = bnewBase.Add(7 * time.Second)
	resp, _ := bnewRowsOK(t, "all", 3, f)
	if len(f.calls) != 1 {
		t.Errorf("a building page 0 offers nothing to place page 3 after: calls %v", f.calls)
	}
	if !resp.Building || resp.More || resp.Page != 3 || len(resp.Rows) != 0 || resp.Source != "partial" || resp.GeneratedAt != "2026-01-15T12:00:07Z" || resp.Kept() {
		t.Errorf("resp = %+v", resp)
	}
	if resp.Titles == nil || resp.Rows == nil {
		t.Errorf("empty maps and lists must encode as {} and []: %+v", resp)
	}
}

func TestNewPopularRowsPendingPageZeroStillReadsPageN(t *testing.T) {
	rows := bnewNPRow("np_picks", "P", bnewNPItem(2, "movie", ""))
	f := bnewNewFake(map[string]any{bnewNewPath("all", 0): bnewDecode(t, bnewPage(false, true, `[]`, rows)),
		bnewNewPath("all", 2): bnewDecode(t, bnewPage(false, true, `[]`, rows))})
	f.fetched[bnewNewPath("all", 2)] = bnewBase.Add(-time.Hour)
	f.now = bnewBase.Add(5 * time.Second)
	resp, _ := bnewRowsOK(t, "all", 2, f)
	if len(f.calls) != 2 {
		t.Errorf("calls = %v", f.calls)
	}
	// The unkept page 0 is not in the stamp; page 2 alone is.
	if resp.GeneratedAt != "2026-01-15T11:00:00Z" || resp.Source != "live" || !resp.More || !resp.Kept() {
		t.Errorf("resp = %+v", resp)
	}
	// A kept page 0 is in the stamp, and its staleness shows.
	f = bnewNewFake(map[string]any{bnewNewPath("all", 0): bnewDecode(t, bnewPage(false, true, `[{"tmdb_id":"1","kind":"movie","name":"A"}]`, rows)),
		bnewNewPath("all", 2): bnewDecode(t, bnewPage(false, true, `[]`, rows))})
	f.fetched[bnewNewPath("all", 0)] = bnewBase.Add(-time.Hour)
	f.stale[bnewNewPath("all", 0)] = true
	resp, _ = bnewRowsOK(t, "all", 2, f)
	if resp.GeneratedAt != "2026-01-15T11:00:00Z" || resp.Source != "stale" {
		t.Errorf("stale page 0 must show: %+v", resp)
	}
}

func TestNewPopularRowsPageNPendingAndMore(t *testing.T) {
	rows := bnewNPRow("np_picks", "P", bnewNPItem(2, "movie", ""))
	hero := `[` + bnewNPItem(1, "movie", "") + `]`
	f := bnewNewFake(map[string]any{bnewNewPath("all", 0): bnewDecode(t, bnewPage(false, true, hero, rows)),
		bnewNewPath("all", 4): bnewDecode(t, bnewPage(true, true, `[]`, rows))})
	f.now = bnewBase.Add(9 * time.Second)
	resp, _ := bnewRowsOK(t, "all", 4, f)
	if !resp.Building || resp.Source != "partial" || resp.Kept() || resp.More == false {
		t.Errorf("building page 4: %+v", resp)
	}
	if resp.GeneratedAt != "2026-01-15T12:00:00Z" {
		t.Errorf("stamp = the oldest of page 0 and the pending page: %q", resp.GeneratedAt)
	}
	// More is false at the last page, whatever HolyArrs says.
	for n, want := range map[int]bool{4: true, 5: false} {
		f := bnewNewFake(map[string]any{bnewNewPath("all", 0): bnewDecode(t, bnewPage(false, true, hero, rows)), bnewNewPath("all", n): bnewDecode(t, bnewPage(false, true, `[]`, rows))})
		if got, _ := bnewRowsOK(t, "all", n, f); got.More != want {
			t.Errorf("page %d more = %v, want %v", n, got.More, want)
		}
	}
	// A page 0 of rows lists 5; a later page 4.
	var six []string
	for i := 0; i < 7; i++ {
		six = append(six, bnewNPRow("np_r"+bnewItoa(i), "R", bnewNPItem(10+i, "movie", "")))
	}
	f = bnewNewFake(map[string]any{bnewNewPath("all", 0): bnewDecode(t, bnewPage(false, true, hero, six...)), bnewNewPath("all", 1): bnewDecode(t, bnewPage(false, false, hero, six...))})
	p0, _ := bnewPopularOK(t, "all", f)
	p1, _ := bnewRowsOK(t, "all", 1, f)
	if len(p0.Rows) != 5 || len(p1.Rows) != 4 {
		t.Errorf("rows per page = %d, %d; want 5 and 4", len(p0.Rows), len(p1.Rows))
	}
}

func TestNewPopularFitDropsRowsFromTheEndThenUnusedTitles(t *testing.T) {
	var rs []Row
	titles := Titles{}
	var all []ParsedRow
	for i := 0; i < 5; i++ {
		e, ok := ParseTitle(bnewDecode(t, bnewNPItem(10+i, "movie", `"overview":"`+strings.Repeat("o", 200)+`"`)).(map[string]any))
		if !ok {
			t.Fatal("title")
		}
		all = append(all, ParsedRow{Upstream: "np_r" + bnewItoa(i), Meta: RowMeta{Type: "np_r", Layout: "wide", Heading: "R"}, Entries: []Entry{e}})
	}
	rs = Assemble(all, titles)
	hero := []Ref{titles.Reference("movie:10", titles["movie:10"], Extra{})}
	full := &PopularResponse{SchemaVersion: 2, GeneratedAt: "g", Source: "live", Type: "all", Titles: titles, Hero: hero, Rows: rs}
	size, _ := bnewSize(full)
	for _, tc := range []struct {
		name  string
		limit int
		rows  int
		src   string
	}{{"exact fit", size, 5, "live"}, {"one byte short", size - 1, 4, "partial"}} {
		got, body, err := fitPopular(full, tc.limit)
		if err != nil || len(body) > tc.limit || len(got.Rows) != tc.rows || got.Source != tc.src {
			t.Errorf("%s: %d rows, source %q, %d bytes, err %v", tc.name, len(got.Rows), got.Source, len(body), err)
		}
		for id := range got.Titles {
			used := id == "movie:10"
			for _, r := range got.Rows {
				for _, it := range r.Items {
					used = used || it.ID == id
				}
			}
			if !used {
				t.Errorf("%s: title %s is kept but unreferenced", tc.name, id)
			}
		}
	}
	// So small that no row fits: the hero and its title stay; the answer is not an error.
	got, body, err := fitPopular(full, 10)
	if err != nil || len(got.Rows) != 0 || len(got.Titles) != 1 || got.Source != "partial" || len(body) == 0 {
		t.Errorf("tiny limit: %v %v %d", got, err, len(body))
	}
	// A stale answer stays stale when rows are dropped.
	stale := *full
	stale.Source = "stale"
	if got, _, _ := fitPopular(&stale, size-1); got.Source != "stale" {
		t.Errorf("source = %q", got.Source)
	}
	page := &PopularPageResponse{SchemaVersion: 2, Type: "all", Page: 1, Source: "live", Titles: titles, Rows: rs}
	pagesize, _ := bnewSize(page)
	if got, _, _ := fitPopularPage(page, pagesize); len(got.Rows) != 5 || got.Source != "live" {
		t.Errorf("page exact fit: %d rows, %q", len(got.Rows), got.Source)
	}
	if got, _, _ := fitPopularPage(page, pagesize-1); len(got.Rows) != 4 || got.Source != "partial" {
		t.Errorf("page one byte short: %d rows, %q", len(got.Rows), got.Source)
	}
}

func bnewSize(v any) (int, error) { return contract.Size(v) }

// A loader may mark an unkept page stale; the answer must not say so: a pending page was just fetched.
func TestNewPopularPendingPartIsNeverStale(t *testing.T) {
	rows := bnewNPRow("np_picks", "P", bnewNPItem(2, "movie", ""))
	pending := PopularSpec("all", 0).Parse(bnewDecode(t, bnewPage(false, true, `[]`, rows)))
	if _, ok := pending.(*PopularPending); !ok {
		t.Fatalf("setup: %T", pending)
	}
	at := bnewBase.Add(-time.Minute)
	resp, _, err := NewPopular("all", func(s []Spec) map[string]Part {
		return map[string]Part{s[0].Name: {Fetched: at, Value: pending, Stale: true}}
	})
	if err != nil || resp.Source != "partial" || resp.GeneratedAt != "2026-01-15T11:59:00Z" {
		t.Errorf("page 0: %v %+v", err, resp)
	}
	kept := PopularSpec("all", 0).Parse(bnewDecode(t, bnewPage(false, true, `[`+bnewNPItem(1, "movie", "")+`]`, rows)))
	pageN := PopularSpec("all", 2).Parse(bnewDecode(t, bnewPage(true, true, `[]`, rows)))
	page, _, err := NewPopularRows("all", 2, func(s []Spec) map[string]Part {
		if s[0].Name == "explore new all 0" {
			return map[string]Part{s[0].Name: {Fetched: bnewBase, Value: kept}}
		}
		return map[string]Part{s[0].Name: {Fetched: bnewBase, Value: pageN, Stale: true}}
	})
	if err != nil || page.Source != "partial" {
		t.Errorf("page 2: %v %+v", err, page)
	}
}
