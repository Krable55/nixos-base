package views

import (
	"fmt"
	"strings"
	"testing"
)

func obj(t testing.TB, s string) map[string]any { t.Helper(); return mustDecode(t, s).(map[string]any) }

const basicItem = `{"tmdb_id":"101","kind":"show","name":"Example","year":2020,"overview":"Plot.","genres":["Drama","","Mystery","Comedy","Extra"],
"poster":"https://image.tmdb.org/t/p/w154/p.jpg","backdrop":"https://image.tmdb.org/t/p/original/b.jpg",
"card_art":"https://image.tmdb.org/t/p/w1280/c.jpg","card_logo":"/api/v1/artwork/tmdb/w92/l.png","art_has_title":true,
"in_library":false,"ask":{"state":"asked"},"trailer_key":"SENTINELTRAILER","fresh":{"kind":"new_season","text":"Season 2"}}`

func TestParseTitleCopiesOnlyAllowlistedFields(t *testing.T) {
	e, ok := ParseTitle(obj(t, basicItem))
	if !ok || e.ID != "show:101" {
		t.Fatalf("entry = %#v, %v", e, ok)
	}
	yes := true
	want := Title{Title: "Example", Kind: "show", Summary: "Plot.", Year: 2020, Genres: []string{"Drama", "Mystery", "Comedy"},
		Poster: "/img/t/w342/p.jpg", Backdrop: "/img/t/w1280/b.jpg", CardArt: "/img/t/w780/c.jpg", CardLogo: "/img/t/w500/l.png",
		ArtHasTitle: &yes, Mark: "requested", Trailer: true}
	if encoded(t, e.Title) != encoded(t, want) {
		t.Errorf("title = %s\nwant  = %s", encoded(t, e.Title), encoded(t, want))
	}
	if e.Extra.Fresh == nil || *e.Extra.Fresh != (Fresh{"new_season", "Season 2"}) {
		t.Errorf("extra = %#v", e.Extra)
	}
	for _, leak := range []string{"SENTINELTRAILER", "trailer_key", "in_library", "owned_on", "tmdb_id", "ask", "state"} {
		if strings.Contains(encoded(t, e), leak) {
			t.Errorf("leaks %q: %s", leak, encoded(t, e))
		}
	}
}

func TestParseTitleRejectsUnusableItems(t *testing.T) {
	bad := []string{
		`{}`, `{"kind":"movie","name":"A"}`, `{"kind":"movie","tmdb_id":"1"}`, `{"kind":"movie","tmdb_id":"1","name":"  \u0000 "}`,
		`{"kind":"person","tmdb_id":"1","name":"A"}`, `{"kind":["movie"],"tmdb_id":"1","name":"A"}`, `{"kind":"Movie","tmdb_id":"1","name":"A"}`,
		`{"kind":"movie","tmdb_id":1,"name":"A"}`, `{"kind":"movie","tmdb_id":"0","name":"A"}`, `{"kind":"movie","tmdb_id":"01","name":"A"}`,
		`{"kind":"movie","tmdb_id":"","name":"A"}`, `{"kind":"movie","tmdb_id":"1 ","name":"A"}`, `{"kind":"movie","tmdb_id":"1\n","name":"A"}`,
		`{"kind":"movie","tmdb_id":"٣","name":"A"}`, `{"kind":"movie","tmdb_id":"1234567890123456789","name":"A"}`,
		`{"kind":"movie","tmdb_id":"1e5","name":"A"}`, `{"kind":"movie","tmdb_id":"-1","name":"A"}`, `{"kind":"movie","tmdb_id":null,"name":7}`,
	}
	for _, in := range bad {
		if e, ok := ParseTitle(obj(t, in)); ok {
			t.Errorf("accepted %s as %#v", in, e)
		}
	}
	if e, ok := ParseTitle(obj(t, `{"kind":"movie","tmdb_id":"123456789012345678","name":"A"}`)); !ok || e.ID != "movie:123456789012345678" {
		t.Errorf("18 digits = %#v, %v", e, ok)
	}
}

func TestParseTitleFieldBoundaries(t *testing.T) {
	item := func(extra string) Title {
		t.Helper()
		e, ok := ParseTitle(obj(t, `{"kind":"movie","tmdb_id":"7","name":"A"`+extra+`}`))
		if !ok {
			t.Fatalf("rejected %s", extra)
		}
		return e.Title
	}
	for in, want := range map[string]int{`,"year":1870`: 1870, `,"year":2100`: 2100, `,"year":1869`: 0, `,"year":2101`: 0,
		`,"year":2020.0`: 0, `,"year":"2020"`: 0, `,"year":true`: 0, `,"year":null`: 0, `,"year":2e3`: 0, `,"year":-0`: 0} {
		if got := item(in).Year; got != want {
			t.Errorf("%s year = %d, want %d", in, got, want)
		}
	}
	if got := item(`,"genres":["","  "]`).Genres; got != nil {
		t.Errorf("empty genres = %#v", got)
	}
	if got := item(`,"genres":[1,null,"Drama",["x"],{"a":1},"Sci-Fi"]`).Genres; fmt.Sprint(got) != "[Drama Sci-Fi]" {
		t.Errorf("mixed genres = %#v", got)
	}
	if got := item(`,"genres":"Drama"`).Genres; got != nil {
		t.Errorf("string genres = %#v", got)
	}
	long := strings.Repeat("g", 30)
	if got := item(`,"genres":["` + long + `"]`).Genres; got[0] != strings.Repeat("g", 24) {
		t.Errorf("genre cap = %q", got[0])
	}
	if got := item(`,"name":"` + strings.Repeat("n", 250) + `"`).Title; len(got) != 200 {
		t.Errorf("name cap = %d", len(got))
	}
	// art_has_title exists only with card_art, and false is kept.
	if tt := item(`,"art_has_title":true`); tt.ArtHasTitle != nil {
		t.Error("art_has_title without card_art")
	}
	if tt := item(`,"card_art":"https://image.tmdb.org/t/p/w780/c.jpg"`); tt.ArtHasTitle == nil || *tt.ArtHasTitle {
		t.Errorf("art_has_title default = %v", tt.ArtHasTitle)
	}
	if tt := item(`,"card_art":"https://image.tmdb.org/t/p/w780/c.jpg","art_has_title":"true"`); *tt.ArtHasTitle {
		t.Error("string true accepted")
	}
	if tt := item(`,"card_art":"https://evil.example/c.jpg","art_has_title":true`); tt.CardArt != "" || tt.ArtHasTitle != nil {
		t.Errorf("hostile card_art kept: %#v", tt)
	}
	for in, want := range map[string]bool{`,"trailer_key":"k"`: true, `,"trailer_key":""`: false, `,"trailer_key":5`: false, `,"trailer_key":null`: false} {
		if got := item(in).Trailer; got != want {
			t.Errorf("%s trailer = %v", in, got)
		}
	}
	for in, want := range map[string]string{`,"owned_on":["x"]`: "available", `,"in_library":true`: "available", `,"ask":{"state":"turned_down"}`: "declined"} {
		if got := item(in).Mark; got != want {
			t.Errorf("%s mark = %q", in, got)
		}
	}
}

func TestParseTitleFresh(t *testing.T) {
	fresh := func(f string) *Fresh {
		e, ok := ParseTitle(obj(t, `{"kind":"movie","tmdb_id":"7","name":"A","fresh":`+f+`}`))
		if !ok {
			t.Fatal("rejected")
		}
		return e.Extra.Fresh
	}
	if f := fresh(`{"kind":"new_season","text":"S2"}`); f == nil || f.Text != "S2" {
		t.Errorf("fresh = %#v", f)
	}
	if f := fresh(`{"kind":"new_season","text":"` + strings.Repeat("t", 30) + `"}`); len(f.Text) != 24 {
		t.Errorf("fresh text cap = %d", len(f.Text))
	}
	for _, bad := range []string{`{"kind":"New Season","text":"S2"}`, `{"kind":"new_season","text":" "}`, `{"kind":"new_season"}`, `{"text":"S2"}`,
		`"new_season"`, `[]`, `null`, `{"kind":5,"text":"x"}`, `{"kind":"new_season","text":5}`} {
		if f := fresh(bad); f != nil {
			t.Errorf("fresh %s = %#v", bad, f)
		}
	}
}

func TestParseTitleSummaryIsBoundedAndPlain(t *testing.T) {
	e, _ := ParseTitle(obj(t, `{"kind":"movie","tmdb_id":"7","name":"A","overview":"`+strings.Repeat("w ", 400)+`"}`))
	if n := len([]rune(e.Title.Summary)); n > SummaryCap || !strings.HasSuffix(e.Title.Summary, "…") {
		t.Errorf("summary runes = %d", n)
	}
	e, _ = ParseTitle(obj(t, `{"kind":"movie","tmdb_id":"7","name":"A","overview":5}`))
	if e.Title.Summary != "" {
		t.Errorf("summary = %q", e.Title.Summary)
	}
}

const rowJSON = `{"id":"trending","type":"trending","title":"Trending","subtitle":"Now","items":[
 {"tmdb_id":"1","kind":"movie","name":"One"},{"tmdb_id":"1","kind":"movie","name":"One again"},{"tmdb_id":"2","kind":"movie","name":"Two"},{"bad":1}]}`

func TestParseRows(t *testing.T) {
	rows := ParseRows(mustDecode(t, `[`+rowJSON+`,
 {"id":"gone","type":"hidden","title":"H","items":[{"tmdb_id":"3","kind":"movie","name":"Three"}]},
 {"id":"x","type":"Trending","title":"Upper","items":[{"tmdb_id":"3","kind":"movie","name":"Three"}]},
 {"id":"x","type":"","title":"Empty type","items":[{"tmdb_id":"3","kind":"movie","name":"Three"}]},
 {"id":5,"type":"best","title":"Int id","items":[{"tmdb_id":"3","kind":"movie","name":"Three"}]},
 {"id":"n","type":"best","title":"  ","items":[{"tmdb_id":"3","kind":"movie","name":"Three"}]},
 {"id":"e","type":"best","title":"No items","items":[]},
 {"id":"b","type":"best","title":"All bad","items":[{"x":1}]},
 {"id":"s","type":"top_services","title":"Where to watch"},
 "string", 7, null]`))
	if len(rows) != 2 {
		t.Fatalf("rows = %d: %#v", len(rows), rows)
	}
	r := rows[0]
	if r.Upstream != "trending" || r.Marker || r.Meta != (RowMeta{Type: "trending", Layout: "wide", Heading: "Trending", Subtitle: "Now"}) {
		t.Errorf("row 0 = %#v", r)
	}
	if len(r.Entries) != 2 || r.Entries[0].Title.Title != "One" || r.Entries[1].ID != "movie:2" {
		t.Errorf("entries = %#v", r.Entries)
	}
	if m := rows[1]; !m.Marker || m.Entries != nil || m.Upstream != "s" || m.Meta.Type != "top_services" {
		t.Errorf("marker = %#v", m)
	}
}

func TestParseRowsCapsItemsAndHeadings(t *testing.T) {
	var items []string
	for n := 1; n <= 30; n++ {
		items = append(items, fmt.Sprintf(`{"tmdb_id":"%d","kind":"show","name":"T%d"}`, n, n))
	}
	rows := ParseRows(mustDecode(t, `[{"id":"a","type":"x","title":"`+strings.Repeat("h", 70)+`","subtitle":"`+strings.Repeat("s", 90)+
		`","items":[`+strings.Join(items, ",")+`]}]`))
	if len(rows) != 1 || len(rows[0].Entries) != ItemCap || len(rows[0].Meta.Heading) != 60 || len(rows[0].Meta.Subtitle) != 80 {
		t.Fatalf("rows = %#v", rows)
	}
	if rows[0].Entries[19].ID != "show:20" {
		t.Errorf("last = %s", rows[0].Entries[19].ID)
	}
}

func TestUniqueSkipsMarkersAndRepeatedUpstreamIDs(t *testing.T) {
	e := []Entry{{ID: "movie:1"}}
	rows := []ParsedRow{{Upstream: "a", Entries: e}, {Upstream: "m", Marker: true}, {Upstream: "a", Entries: e}, {Upstream: "b", Entries: e}}
	seen := map[string]bool{}
	got := Unique(rows, seen)
	if len(got) != 2 || got[0].Upstream != "a" || got[1].Upstream != "b" || !seen["a"] || seen["m"] {
		t.Errorf("got = %#v, seen = %v", got, seen)
	}
	if more := Unique(rows, seen); len(more) != 0 {
		t.Errorf("second pass = %#v", more)
	}
}

func TestParseHead(t *testing.T) {
	head := ParseHead(mustDecode(t, `{"tail_rows":8,"building":true,"taste":["Drama","Comedy"],
"hero":[{"tmdb_id":"1","kind":"show","name":"A","genres":["Drama","Comedy"]}],"head":[`+rowJSON+`]}`))
	if head == nil || head.TailRows != 8 || !head.Building || len(head.Rows) != 1 || len(head.Hero) != 1 {
		t.Fatalf("head = %#v", head)
	}
	if head.Hero[0].Extra.Badge != "Picked for you" {
		t.Errorf("badge = %q", head.Hero[0].Extra.Badge)
	}
	for _, bad := range []string{`null`, `[]`, `"x"`, `{}`, `{"head":{}}`, `{"head":null}`, `{"head":"x"}`} {
		if ParseHead(mustDecode(t, bad)) != nil {
			t.Errorf("accepted %s", bad)
		}
	}
	for in, want := range map[string]int64{`8`: 8, `0`: 0, `-1`: 0, `1.5`: 0, `"8"`: 0, `true`: 0, `null`: 0, `99999999999999999999`: 1<<63 - 1, `-99999999999999999999`: 0} {
		h := ParseHead(mustDecode(t, `{"head":[],"tail_rows":`+in+`}`))
		if h == nil || h.TailRows != want {
			t.Errorf("tail_rows %s = %#v", in, h)
		}
	}
	for in, want := range map[string]bool{`true`: true, `1`: false, `"true"`: false, `false`: false} {
		if h := ParseHead(mustDecode(t, `{"head":[],"building":`+in+`}`)); h.Building != want {
			t.Errorf("building %s = %v", in, h.Building)
		}
	}
}

func TestParseHeroCapsDedupsAndGivesBadges(t *testing.T) {
	var items []string
	for n := 1; n <= 9; n++ {
		items = append(items, fmt.Sprintf(`{"tmdb_id":"%d","kind":"show","name":"T%d","genres":["Drama","Comedy"]}`, n, n))
	}
	// A duplicate of the first, and a bad item, are skipped without using a slot.
	raw := `{"head":[],"taste":["Drama","Comedy"],"hero":[` + items[0] + `,{"bad":1},` + items[0] + `,` + strings.Join(items[1:], ",") + `]}`
	head := ParseHead(mustDecode(t, raw))
	if len(head.Hero) != HeroCap || head.Hero[5].ID != "show:6" {
		t.Fatalf("hero = %d", len(head.Hero))
	}
	badge := func(taste, genres, extra, kind string) string {
		h := ParseHead(mustDecode(t, `{"head":[],"taste":`+taste+`,"hero":[{"tmdb_id":"1","kind":"`+kind+`","name":"A","genres":`+genres+extra+`}]}`))
		return h.Hero[0].Extra.Badge
	}
	cases := []struct{ taste, genres, extra, kind, want string }{
		{`["Drama","Comedy"]`, `["Drama","Comedy"]`, ``, "movie", "Picked for you"},
		{`["Drama","Comedy"]`, `["Drama"]`, ``, "movie", ""},
		{`["Drama"]`, `["Drama"]`, ``, "movie", "Picked for you"}, // a short taste needs one
		{`[]`, `["Drama"]`, ``, "movie", ""},
		{`null`, `["Drama"]`, ``, "movie", ""},
		{`[5,"Drama"]`, `["Drama"]`, ``, "movie", "Picked for you"},
		{`["Drama","Drama"]`, `["Drama"]`, ``, "movie", "Picked for you"}, // each taste entry counts
		{`["Drama","Comedy"]`, `"Drama"`, ``, "movie", ""},
		{`[]`, `[]`, `,"fresh":{"kind":"new_season","text":"S3"}`, "show", "New season"},
		{`[]`, `[]`, `,"fresh":{"kind":"new_season","text":"S3"}`, "movie", ""},
		{`[]`, `[]`, `,"fresh":{"kind":"new_episode","text":"E3"}`, "show", ""},
		{`["Drama","Comedy"]`, `["Drama","Comedy"]`, `,"fresh":{"kind":"new_season","text":"S3"}`, "show", "New season"},
	}
	for _, c := range cases {
		if got := badge(c.taste, c.genres, c.extra, c.kind); got != c.want {
			t.Errorf("badge(%+v) = %q", c, got)
		}
	}
}

func TestParseTail(t *testing.T) {
	tail := ParseTail(mustDecode(t, `{"more":true,"rows":[`+rowJSON+`]}`))
	if tail == nil || !tail.More || len(tail.Rows) != 1 {
		t.Fatalf("tail = %#v", tail)
	}
	for _, bad := range []string{`null`, `{}`, `{"rows":null}`, `{"rows":{}}`, `[]`, `5`} {
		if ParseTail(mustDecode(t, bad)) != nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if tail := ParseTail(mustDecode(t, `{"rows":[],"more":"true"}`)); tail == nil || tail.More {
		t.Errorf("string more = %#v", tail)
	}
}

func TestParseStrip(t *testing.T) {
	raw := `{"partial":true,"tiles":[
 {"name":"Cozy","backdrop":"https://image.tmdb.org/t/p/w1280/t.jpg","category":"cozy","section":"moods","genre":1,"kind":"show"},
 {"name":"Cozy","category":"cozy","section":"moods"},
 {"name":"Family","genre":2,"kind":"show"},
 {"name":"","category":"x"},
 {"name":"Odd","section":"unknown"},
 {"name":"Ünï","category":"???","section":5},
 "x", null]}`
	strip := ParseStrip("shows", mustDecode(t, raw))
	if strip == nil || !strip.Partial || len(strip.Tiles) != 5 {
		t.Fatalf("strip = %#v", strip)
	}
	got := encoded(t, strip.Tiles)
	want := `[{"id":"mood:cozy","kicker":"Mood","label":"Cozy","art":"/img/t/w780/t.jpg","to":{"type":"shows","cat":"cozy"}},` +
		`{"id":"mood:cozy-2","kicker":"Mood","label":"Cozy","to":{"type":"shows","cat":"cozy"}},` +
		`{"id":"browse:family","kicker":"Browse","label":"Family","to":{"type":"shows","genre":2}},` +
		`{"id":"browse:odd","kicker":"Browse","label":"Odd"},` +
		`{"id":"browse","kicker":"Browse","label":"Ünï"}]`
	if got != want {
		t.Errorf("tiles = %s\nwant  = %s", got, want)
	}
	for _, bad := range []string{`null`, `{}`, `{"tiles":null}`, `{"tiles":{}}`, `[]`} {
		if ParseStrip("all", mustDecode(t, bad)) != nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestParseStripCapsAtTwelveTiles(t *testing.T) {
	var tiles []string
	for n := 0; n < 20; n++ {
		tiles = append(tiles, fmt.Sprintf(`{"name":"T%d","genre":%d,"kind":"movie"}`, n, n+1))
	}
	strip := ParseStrip("all", mustDecode(t, `{"tiles":[`+strings.Join(tiles, ",")+`]}`))
	if len(strip.Tiles) != StripCap || strip.Tiles[11].Label != "T11" {
		t.Errorf("tiles = %d", len(strip.Tiles))
	}
	// An unnamed tile does not take a slot.
	strip = ParseStrip("all", mustDecode(t, `{"tiles":[{"name":""},{"name":"A"}]}`))
	if len(strip.Tiles) != 1 {
		t.Errorf("tiles = %d", len(strip.Tiles))
	}
}

const topItems = `[{"tmdb_id":"1","kind":"show","name":"A","rank":2},{"tmdb_id":"2","kind":"movie","name":"B"},{"tmdb_id":"1","kind":"show","name":"A again","rank":1},
{"tmdb_id":"3","kind":"show","name":"C","rank":0},{"tmdb_id":"4","kind":"show","name":"D","rank":11},{"tmdb_id":"5","kind":"show","name":"E","rank":"3"}]`

func TestParseTopRankedService(t *testing.T) {
	top := ParseTop(mustDecode(t, `{"attribution":"Credit line","services":[
 {"service":0,"name":"Zero","items":`+topItems+`},
 {"service":9,"name":"","items":`+topItems+`},
 {"service":10,"name":"Empty","items":[{"bad":1}]},
 {"service":8,"name":"Netflix","source":"streaming-availability","age_seconds":3600,"ranked":true,"items":`+topItems+`},
 {"service":11,"name":"Later","ranked":true,"items":`+topItems+`}]}`))
	if top == nil || top.Row == nil {
		t.Fatalf("top = %#v", top)
	}
	wantMeta := RowMeta{Layout: "ranked", Subtitle: "Trending now on Netflix", Service: &Service{ID: "8", Name: "Netflix"}, Attribution: "Credit line"}
	if top.Row.Meta.Layout != wantMeta.Layout || top.Row.Meta.Subtitle != wantMeta.Subtitle || *top.Row.Meta.Service != *wantMeta.Service ||
		top.Row.Meta.Attribution != "Credit line" {
		t.Errorf("meta = %#v", top.Row.Meta)
	}
	var got []string
	for _, e := range top.Row.Entries {
		got = append(got, fmt.Sprintf("%s=%d", e.ID, e.Extra.Rank))
	}
	// Rank is the upstream rank in 1..10, else the place in the list (so far).
	if fmt.Sprint(got) != "[show:1=2 movie:2=2 show:3=3 show:4=4 show:5=5]" {
		t.Errorf("entries = %v", got)
	}
}

func TestParseTopWordsAndPlainRows(t *testing.T) {
	words := func(service string) (string, int) {
		top := ParseTop(mustDecode(t, `{"services":[{"service":8,"name":"Max",`+service+`"items":[{"tmdb_id":"1","kind":"show","name":"A"}]}]}`))
		return top.Row.Meta.Subtitle, top.Row.Entries[0].Extra.Rank
	}
	cases := map[string]string{
		`"ranked":true,"source":"streaming-availability","age_seconds":0,`:     "Trending now on Max",
		`"ranked":true,"source":"streaming-availability","age_seconds":86399,`: "Trending now on Max",
		`"ranked":true,"source":"streaming-availability","age_seconds":86400,`: "Trending on Max",
		`"ranked":true,"source":"streaming-availability","age_seconds":-1,`:    "Trending on Max",
		`"ranked":true,"source":"streaming-availability","age_seconds":1.5,`:   "Trending on Max",
		`"ranked":true,"source":"other","age_seconds":5,`:                      "Trending on Max",
		`"ranked":"true",`: "Popular on Max",
		``:                 "Popular on Max",
	}
	for service, want := range cases {
		if got, _ := words(service); got != want {
			t.Errorf("%s = %q, want %q", service, got, want)
		}
	}
	if _, rank := words(`"ranked":false,`); rank != 0 {
		t.Errorf("unranked rank = %d", rank)
	}
	top := ParseTop(mustDecode(t, `{"services":[{"service":8,"name":"Max","items":[{"tmdb_id":"1","kind":"show","name":"A"}]}]}`))
	if top.Row.Meta.Layout != "poster" || top.Row.Meta.Attribution != "" {
		t.Errorf("meta = %#v", top.Row.Meta)
	}
}

func TestParseTopCapsAtTenAndFailsClosedOnPrivateText(t *testing.T) {
	var items []string
	for n := 1; n <= 15; n++ {
		items = append(items, fmt.Sprintf(`{"tmdb_id":"%d","kind":"show","name":"T%d"}`, n, n))
	}
	list := `[` + strings.Join(items, ",") + `]`
	top := ParseTop(mustDecode(t, `{"services":[{"service":8,"name":"Max","ranked":true,"items":`+list+`}]}`))
	if len(top.Row.Entries) != RankedCap || top.Row.Entries[9].Extra.Rank != 10 {
		t.Errorf("entries = %d", len(top.Row.Entries))
	}
	// A service name that may hold an address skips the service; a private credit is dropped alone.
	top = ParseTop(mustDecode(t, `{"attribution":"see https://example.test/x","services":[
 {"service":1,"name":"http://a.test","items":`+list+`},{"service":2,"name":"Max","items":`+list+`}]}`))
	if top.Row == nil || top.Row.Meta.Service.Name != "Max" || top.Row.Meta.Attribution != "" {
		t.Errorf("top = %#v", top.Row)
	}
	for _, private := range []string{"user@host", "token=abc", "10.0.0.1", "localhost", "api/v1/x", "www.example.com"} {
		top = ParseTop(mustDecode(t, `{"attribution":"`+private+`","services":[{"service":2,"name":"Max","items":`+list+`}]}`))
		if top.Row.Meta.Attribution != "" {
			t.Errorf("credit %q kept", private)
		}
	}
	top = ParseTop(mustDecode(t, `{"attribution":"`+strings.Repeat("a", 130)+`","services":[{"service":2,"name":"Max","items":`+list+`}]}`))
	if len(top.Row.Meta.Attribution) != CreditCap {
		t.Errorf("credit cap = %d", len(top.Row.Meta.Attribution))
	}
}

func TestParseTopNoUsableServiceIsAnEmptyAnswerNotAFailure(t *testing.T) {
	for _, raw := range []string{`{"services":[]}`, `{"services":[{"service":"8","name":"Max","items":[]}]}`,
		`{"services":[{"service":true,"name":"Max","items":[{"tmdb_id":"1","kind":"show","name":"A"}]}]}`, `{"services":["x",1,null]}`} {
		if top := ParseTop(mustDecode(t, raw)); top == nil || top.Row != nil {
			t.Errorf("%s = %#v", raw, top)
		}
	}
	for _, raw := range []string{`null`, `{}`, `{"services":null}`, `{"services":{}}`, `[]`} {
		if ParseTop(mustDecode(t, raw)) != nil {
			t.Errorf("%s accepted", raw)
		}
	}
	// A huge service id is kept as written.
	top := ParseTop(mustDecode(t, `{"services":[{"service":123456789012345678901234567890,"name":"Max","items":[{"tmdb_id":"1","kind":"show","name":"A"}]}]}`))
	if got := encoded(t, top.Row.Meta.Service); got != `{"id":123456789012345678901234567890,"name":"Max"}` {
		t.Errorf("service = %s", got)
	}
}
