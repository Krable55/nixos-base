package views

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/contract"
)

var base = time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)

func fixture(t testing.TB, name string) any {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", "home", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	v, err := Decode(body)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// fake is a Loader over decoded upstream bodies by path. It records each call's part names.
type fake struct {
	raws    map[string]any
	fetched map[string]time.Time
	stale   map[string]bool
	calls   [][]string
}

func (f *fake) load(specs []Spec) map[string]Part {
	var names []string
	out := map[string]Part{}
	for _, s := range specs {
		names = append(names, s.Name)
		raw, ok := f.raws[s.Path]
		if !ok {
			continue
		}
		value := s.Parse(raw)
		if value == nil {
			continue
		}
		at, ok := f.fetched[s.Path]
		if !ok {
			at = base
		}
		out[s.Name] = Part{Fetched: at, Value: value, Stale: f.stale[s.Path]}
	}
	f.calls = append(f.calls, names)
	return out
}

func path(part, kind string, page int) string {
	switch part {
	case "head":
		return fmt.Sprintf("/api/v1/explore/head?type=%s&region=US", kind)
	case "tail":
		return fmt.Sprintf("/api/v1/explore/tail?type=%s&region=US&page=%d", kind, page)
	case "strip":
		return "/api/v1/explore/strip?type=" + kind
	}
	return fmt.Sprintf("/api/v1/explore/service-top?type=%s&region=US", kind)
}

func fixtureFake(t testing.TB, kind string) *fake {
	return &fake{raws: map[string]any{
		path("head", kind, 0):  fixture(t, "head"),
		path("tail", kind, 0):  fixture(t, "tail"),
		path("strip", kind, 0): fixture(t, "strip"),
		path("top", kind, 0):   fixture(t, "service-top"),
	}, fetched: map[string]time.Time{}, stale: map[string]bool{}}
}

func rowIDs(rows []Row) []string {
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	return ids
}

func TestSpecsUseTheUpstreamPaths(t *testing.T) {
	cases := []struct{ got, name, path string }{
		{"head", "explore head shows", "/api/v1/explore/head?type=shows&region=US"},
		{"tail", "explore tail movies 3", "/api/v1/explore/tail?type=movies&region=US&page=3"},
		{"strip", "explore strip all", "/api/v1/explore/strip?type=all"},
		{"top", "explore top shows", "/api/v1/explore/service-top?type=shows&region=US"},
	}
	specs := []Spec{HeadSpec("shows"), TailSpec("movies", 3), StripSpec("all"), TopSpec("shows")}
	for i, c := range cases {
		if specs[i].Name != c.name || specs[i].Path != c.path || specs[i].Parse == nil {
			t.Errorf("%s spec = %q %q", c.got, specs[i].Name, specs[i].Path)
		}
	}
	// A spec's parser yields nil for an unusable body, so the part is absent.
	if HeadSpec("shows").Parse(mustDecode(t, `{}`)) != nil || TopSpec("all").Parse(mustDecode(t, `[]`)) != nil {
		t.Error("unusable body parsed")
	}
}

func TestHomeFromFixtures(t *testing.T) {
	f := fixtureFake(t, "shows")
	f.fetched[path("strip", "shows", 0)] = base.Add(-time.Hour)
	home, body, err := Home("shows", f.load)
	if err != nil {
		t.Fatal(err)
	}
	if home.SchemaVersion != 2 || home.Type != "shows" || home.Source != "live" || home.GeneratedAt != "2026-01-15T11:00:00Z" {
		t.Errorf("envelope = %d %q %q %q", home.SchemaVersion, home.Type, home.Source, home.GeneratedAt)
	}
	if got := rowIDs(home.Rows); fmt.Sprint(got) != "[top_picks top_services because_have:show:101 trending genre:drama returning best]" {
		t.Errorf("rows = %v", got)
	}
	if svc := home.Rows[1]; svc.Layout != "ranked" || svc.Service == nil || svc.Service.ID != "8" || svc.Type != "top_services" ||
		svc.Heading == "" || svc.Items[0].Rank != 1 || svc.Attribution != "Generic attribution" {
		t.Errorf("service row = %s", encoded(t, svc))
	}
	if !home.More {
		t.Error("more = false")
	}
	if len(home.Hero) != 2 || home.Hero[0].ID != "show:201" || home.Hero[0].Badge != "Picked for you" || home.Hero[1].Badge != "" {
		t.Errorf("hero = %s", encoded(t, home.Hero))
	}
	if got := encoded(t, home.Strip); !strings.Contains(got, `{"id":"mood:cozy","kicker":"Mood","label":"Cozy","art":"/img/t/w780/tile1.jpg","to":{"type":"shows","cat":"cozy"}}`) ||
		!strings.Contains(got, `{"id":"genre:family","kicker":"Genre","label":"Family","art":"/img/t/w780/tile2.jpg","to":{"type":"shows","genre":2}}`) {
		t.Errorf("strip = %s", got)
	}
	// Every listed id is in titles, and nothing else is.
	used := map[string]bool{}
	for _, h := range home.Hero {
		used[h.ID] = true
	}
	for _, r := range home.Rows {
		for _, it := range r.Items {
			used[it.ID] = true
		}
	}
	for id := range used {
		if _, ok := home.Titles[id]; !ok {
			t.Errorf("title %s missing", id)
		}
	}
	if len(home.Titles) != len(used) {
		t.Errorf("titles = %d, listed = %d", len(home.Titles), len(used))
	}
	for _, leak := range []string{"SENTINELTRAILER", "trailer_key", "tmdb_id", "https://", "in_library", "owned_on", "seeds", "tail_cap"} {
		if strings.Contains(string(body), leak) {
			t.Errorf("body leaks %q", leak)
		}
	}
	if got, _ := contract.Encode(home); string(got) != string(body) {
		t.Error("returned body is not the encoding of the response")
	}
	if len(f.calls) != 1 || len(f.calls[0]) != 4 {
		t.Errorf("calls = %v: the first call asks head, tail, strip and top together", f.calls)
	}
}

func TestHomeSourceIsStaleWhenAnyPartIsStaleAndGeneratedAtIsTheOldest(t *testing.T) {
	f := fixtureFake(t, "movies")
	f.stale[path("top", "movies", 0)] = true
	f.fetched[path("top", "movies", 0)] = base.Add(-90 * time.Second)
	f.fetched[path("head", "movies", 0)] = base.Add(-30 * time.Second)
	home, _, err := Home("movies", f.load)
	if err != nil || home.Source != "stale" || home.GeneratedAt != "2026-01-15T11:58:30Z" {
		t.Errorf("home = %v %v", home, err)
	}
	// Stale wins over partial.
	delete(f.raws, path("strip", "movies", 0))
	if home, _, _ = Home("movies", f.load); home.Source != "stale" {
		t.Errorf("source = %q", home.Source)
	}
}

func TestHomeIsPartialWhenAPartIsMissingUnusableBuildingOrPartial(t *testing.T) {
	cases := map[string]func(f *fake){
		"no strip":          func(f *fake) { delete(f.raws, path("strip", "shows", 0)) },
		"unusable strip":    func(f *fake) { f.raws[path("strip", "shows", 0)] = mustDecode(t, `{"tiles":"x"}`) },
		"no tail":           func(f *fake) { delete(f.raws, path("tail", "shows", 0)) },
		"unusable tail":     func(f *fake) { f.raws[path("tail", "shows", 0)] = mustDecode(t, `[]`) },
		"building":          func(f *fake) { f.raws[path("head", "shows", 0)].(map[string]any)["building"] = true },
		"partial strip":     func(f *fake) { f.raws[path("strip", "shows", 0)].(map[string]any)["partial"] = true },
		"short with a hole": func(f *fake) { f.raws[path("tail", "shows", 0)] = mustDecode(t, `{"rows":[],"more":true}`) },
	}
	for name, mutate := range cases {
		f := fixtureFake(t, "shows")
		mutate(f)
		home, _, err := Home("shows", f.load)
		if err != nil || home.Source != "partial" {
			t.Errorf("%s: %v %v", name, home, err)
		}
	}
	// The top list is extra: without it the marker row is dropped and the answer is live.
	for _, drop := range []string{"missing", "unusable", "no service"} {
		f := fixtureFake(t, "shows")
		switch drop {
		case "missing":
			delete(f.raws, path("top", "shows", 0))
		case "unusable":
			f.raws[path("top", "shows", 0)] = mustDecode(t, `{"services":5}`)
		default:
			f.raws[path("top", "shows", 0)] = mustDecode(t, `{"services":[]}`)
		}
		home, _, err := Home("shows", f.load)
		if err != nil || home.Source != "live" || fmt.Sprint(rowIDs(home.Rows)) != "[top_picks because_have:show:101 trending genre:drama returning best]" {
			t.Errorf("top %s: %v %v", drop, rowIDs(home.Rows), err)
		}
	}
}

func TestHomeNeedsAHeadAndAtLeastOneRow(t *testing.T) {
	f := fixtureFake(t, "shows")
	delete(f.raws, path("head", "shows", 0))
	if h, _, err := Home("shows", f.load); h != nil || !errors.Is(err, ErrUnavailable) {
		t.Errorf("no head = %v, %v", h, err)
	}
	f = fixtureFake(t, "shows")
	f.raws[path("head", "shows", 0)] = mustDecode(t, `{"head":[]}`)
	f.raws[path("tail", "shows", 0)] = mustDecode(t, `{"rows":[]}`)
	delete(f.raws, path("top", "shows", 0))
	if h, _, err := Home("shows", f.load); h != nil || !errors.Is(err, ErrUnavailable) {
		t.Errorf("no rows = %v, %v", h, err)
	}
	if _, _, err := Home("tv", f.load); !errors.Is(err, ErrBadType) {
		t.Errorf("bad type err = %v", err)
	}
}

func TestHomeMarkerAloneStillMakesAnAnswer(t *testing.T) {
	f := fixtureFake(t, "shows")
	f.raws[path("head", "shows", 0)] = mustDecode(t, `{"head":[{"id":"s","type":"top_services","title":"Where"}]}`)
	f.raws[path("tail", "shows", 0)] = mustDecode(t, `{"rows":[]}`)
	home, _, err := Home("shows", f.load)
	if err != nil || fmt.Sprint(rowIDs(home.Rows)) != "[s]" || home.More {
		t.Fatalf("home = %v, %v", home, err)
	}
	// The hero falls back to the first listed title with a backdrop, else the first.
	if len(home.Hero) != 1 || home.Hero[0].ID != "show:301" {
		t.Errorf("hero = %s", encoded(t, home.Hero))
	}
}

func items(prefix, n int) string {
	var out []string
	for i := 1; i <= n; i++ {
		out = append(out, fmt.Sprintf(`{"tmdb_id":"%d","kind":"movie","name":"Movie %d"}`, prefix*1000+i, prefix*1000+i))
	}
	return "[" + strings.Join(out, ",") + "]"
}

func row(id string, content string) string {
	return fmt.Sprintf(`{"id":%q,"type":"best","title":"Row %s","items":%s}`, id, id, content)
}

func head(rows []string, tailRows int, extra string) any {
	return must(fmt.Sprintf(`{"head":[%s],"tail_rows":%d%s}`, strings.Join(rows, ","), tailRows, extra))
}

func tail(rows []string, more bool) any {
	return must(fmt.Sprintf(`{"rows":[%s],"more":%v}`, strings.Join(rows, ","), more))
}

// must decodes generated JSON that is known to be valid.
func must(s string) any {
	v, err := Decode([]byte(s))
	if err != nil {
		panic(err)
	}
	return v
}

func synthetic(headRows []string, tailPages map[int][]string, lastMore bool) *fake {
	f := &fake{raws: map[string]any{}, fetched: map[string]time.Time{}, stale: map[string]bool{}}
	f.raws[path("head", "all", 0)] = head(headRows, 5, "")
	last := -1
	for n := range tailPages {
		last = max(last, n)
	}
	for n, rows := range tailPages {
		f.raws[path("tail", "all", n)] = tail(rows, n < last || lastMore)
	}
	f.raws[path("strip", "all", 0)] = must(`{"tiles":[]}`)
	return f
}

func TestHomeHeadRowsComeFirstThenTailRowsEachOnceAndDuplicatesAreDropped(t *testing.T) {
	f := synthetic(
		[]string{row("a", items(1, 2)), row("a", items(2, 2)), row("b", items(3, 2))},
		map[int][]string{0: {row("b", items(4, 2)), row("c", items(5, 2)), row("d", items(6, 2)), row("e", items(7, 2)), row("f", items(8, 2))}}, false)
	home, _, err := Home("all", f.load)
	if err != nil {
		t.Fatal(err)
	}
	if got := rowIDs(home.Rows); fmt.Sprint(got) != "[a b c d e f]" {
		t.Errorf("rows = %v", got)
	}
	if home.More {
		t.Error("exactly six rows and the tail ends: no more")
	}
	// The dropped duplicate rows' titles are not listed.
	if _, ok := home.Titles["movie:2001"]; ok {
		t.Error("title of a dropped duplicate row kept")
	}
}

func TestHomeReferencesATitleInManyRowsOnce(t *testing.T) {
	shared := items(1, 1)
	f := synthetic([]string{row("a", shared), row("b", shared)}, map[int][]string{0: {row("c", shared)}}, false)
	home, _, err := Home("all", f.load)
	if err != nil || len(home.Titles) != 1 {
		t.Fatalf("titles = %v, %v", home.Titles, err)
	}
	for _, r := range home.Rows {
		if len(r.Items) != 1 || r.Items[0].ID != "movie:1001" {
			t.Errorf("row %s = %s", r.ID, encoded(t, r.Items))
		}
	}
	if len(home.Hero) != 1 || home.Hero[0].ID != "movie:1001" {
		t.Errorf("hero = %s", encoded(t, home.Hero))
	}
}

func TestHomeFetchesTailPagesTogetherAsManyAsFullOnesNeed(t *testing.T) {
	// 2 head rows, tail page 0 has 1: 3 rows of 6. Two pages of four would cover the 3 missing.
	f := synthetic([]string{row("h1", items(1, 1)), row("h2", items(2, 1))},
		map[int][]string{0: {row("t0", items(3, 1))}, 1: {row("t1", items(4, 1)), row("t2", items(5, 1)), row("t3", items(6, 1)), row("t4", items(7, 1))}}, false)
	home, _, err := Home("all", f.load)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(rowIDs(home.Rows)) != "[h1 h2 t0 t1 t2 t3]" || !home.More {
		t.Errorf("rows = %v more %v", rowIDs(home.Rows), home.More)
	}
	if len(f.calls) != 2 || fmt.Sprint(f.calls[1]) != "[explore tail all 1]" {
		t.Errorf("calls = %v", f.calls)
	}
}

func TestHomeWithAHoleIsPartialAndOffersNoPages(t *testing.T) {
	// Tail page 1 is not available, so the 6th row is unknown.
	f := synthetic([]string{row("h1", items(1, 1))}, map[int][]string{0: {row("t0", items(2, 1)), row("t1", items(3, 1))}}, true)
	home, _, err := Home("all", f.load)
	if err != nil || home.Source != "partial" || home.More || len(home.Rows) != 3 {
		t.Errorf("home = %v %v", home, err)
	}
}

func TestPageIsTheFourRowsAfterThePreviousPage(t *testing.T) {
	var tails = map[int][]string{}
	for n := 0; n < 7; n++ {
		var rows []string
		for r := 0; r < 4; r++ {
			rows = append(rows, row(fmt.Sprintf("t%d_%d", n, r), items(10+n*4+r, 1)))
		}
		tails[n] = rows
	}
	head := []string{row("h0", items(1, 1)), row("h1", items(2, 1))}
	f := synthetic(head, tails, true)
	// Home holds 6 rows: h0 h1 t0_0 t0_1 t0_2 t0_3. Page 1 is the next four: t1_0 to t1_3.
	page, body, err := Page("all", 1, f.load)
	if err != nil {
		t.Fatal(err)
	}
	if page.Page != 1 || page.SchemaVersion != 2 || page.Type != "all" || page.Source != "live" || !page.More ||
		fmt.Sprint(rowIDs(page.Rows)) != "[t1_0 t1_1 t1_2 t1_3]" {
		t.Errorf("page 1 = %s", body)
	}
	for _, r := range page.Rows {
		if _, ok := page.Titles[r.Items[0].ID]; !ok {
			t.Errorf("title of %s missing", r.ID)
		}
	}
	if len(page.Titles) != 4 {
		t.Errorf("titles = %d", len(page.Titles))
	}
	// Page 1 asked for the head, then the two tail pages that 10 rows need together.
	if len(f.calls) != 2 || fmt.Sprint(f.calls[0]) != "[explore head all]" || fmt.Sprint(f.calls[1]) != "[explore tail all 0 explore tail all 1]" {
		t.Errorf("calls = %v", f.calls)
	}
	// The last page offers no more, even though rows follow.
	last, _, err := Page("all", 5, f.load)
	if err != nil || last.More || last.Page != 5 || len(last.Rows) != 4 {
		t.Errorf("page 5 = %v, %v", last, err)
	}
}

func TestPageHeaderRowsAreOnlyThoseOfTheWindowAndSourceFollowsParts(t *testing.T) {
	f := synthetic([]string{row("h0", items(1, 1))}, map[int][]string{0: {row("a", items(2, 1)), row("b", items(3, 1)), row("c", items(4, 1)), row("d", items(5, 1))},
		1: {row("e", items(6, 1)), row("f", items(7, 1)), row("g", items(8, 1)), row("h", items(9, 1))}}, false)
	f.raws[path("head", "all", 0)] = head([]string{row("h0", items(1, 1))}, 5, `,"building":true`)
	f.stale[path("tail", "all", 1)] = true
	page, _, err := Page("all", 1, f.load)
	if err != nil || page.Source != "stale" || fmt.Sprint(rowIDs(page.Rows)) != "[f g h]" || page.More {
		t.Errorf("page = %v, %v", page, err)
	}
	f.stale[path("tail", "all", 1)] = false
	page, _, _ = Page("all", 1, f.load)
	if page.Source != "partial" {
		t.Errorf("building head: source = %q", page.Source)
	}
}

func TestPageNeedsEveryTailPageBeforeIt(t *testing.T) {
	f := synthetic([]string{row("h0", items(1, 1))}, map[int][]string{0: {row("a", items(2, 1)), row("b", items(3, 1)), row("c", items(4, 1)), row("d", items(5, 1))}}, true)
	delete(f.raws, path("tail", "all", 1))
	f.raws[path("tail", "all", 2)] = tail([]string{row("z", items(9, 1))}, false)
	if p, _, err := Page("all", 1, f.load); p != nil || !errors.Is(err, ErrUnavailable) {
		t.Errorf("page with a hole = %v, %v", p, err)
	}
	delete(f.raws, path("head", "all", 0))
	if p, _, err := Page("all", 1, f.load); p != nil || !errors.Is(err, ErrUnavailable) {
		t.Errorf("page without head = %v, %v", p, err)
	}
}

func TestPageArguments(t *testing.T) {
	f := fixtureFake(t, "shows")
	for _, n := range []int{0, 6, -1} {
		if _, _, err := Page("shows", n, f.load); !errors.Is(err, ErrBadPage) {
			t.Errorf("page %d err = %v", n, err)
		}
	}
	if _, _, err := Page("tv", 1, f.load); !errors.Is(err, ErrBadType) {
		t.Errorf("bad type err = %v", err)
	}
	if len(f.calls) != 0 {
		t.Errorf("bad arguments loaded %v", f.calls)
	}
}

func TestPageAfterTheTailEndsIsAnEmptyLastPage(t *testing.T) {
	f := synthetic([]string{row("h0", items(1, 1))}, map[int][]string{0: {row("a", items(2, 1))}}, false)
	page, _, err := Page("all", 1, f.load)
	if err != nil || len(page.Rows) != 0 || page.More || page.Rows == nil || page.Titles == nil {
		t.Errorf("page = %#v, %v", page, err)
	}
	if got := encoded(t, page.Rows); got != "[]" {
		t.Errorf("rows = %s", got)
	}
}

func TestPageNeverAsksPastSevenTailPages(t *testing.T) {
	tails := map[int][]string{}
	for n := 0; n < 9; n++ {
		tails[n] = []string{row(fmt.Sprintf("p%d", n), items(n+2, 1))}
	}
	f := synthetic([]string{row("h", items(1, 1))}, tails, true)
	page, _, err := Page("all", 5, f.load)
	if err != nil || len(page.Rows) != 0 || page.More {
		t.Fatalf("page = %v, %v", page, err)
	}
	asked := ""
	for _, call := range f.calls {
		asked += strings.Join(call, ",") + ";"
	}
	if !strings.Contains(asked, "explore tail all 6") || strings.Contains(asked, "explore tail all 7") {
		t.Errorf("asked = %s", asked)
	}
}

// bigEntries builds titles whose JSON is large: CJK text is three bytes a unit.
func bigHome(t testing.TB, rows int) *fake {
	cjk, g, file := strings.Repeat("字", 320), strings.Repeat("字", 24), strings.Repeat("f", 60)
	var rowJSON []string
	for r := 0; r < rows; r++ {
		var its []string
		for i := 1; i <= 20; i++ {
			id := (r+1)*100 + i
			its = append(its, fmt.Sprintf(`{"tmdb_id":"%d","kind":"show","name":%q,"overview":%q,"genres":[%q,%q,%q],"poster":"https://image.tmdb.org/t/p/w342/%s%d.jpg","backdrop":"https://image.tmdb.org/t/p/w1280/%s%d.jpg","card_art":"https://image.tmdb.org/t/p/w780/%s%d.jpg","card_logo":"https://image.tmdb.org/t/p/w500/%s%d.png"}`,
				id, strings.Repeat("名", 200), cjk, g, g, g, file, id, file, id, file, id, file, id))
		}
		rowJSON = append(rowJSON, row(fmt.Sprintf("r%d", r), "["+strings.Join(its, ",")+"]"))
	}
	f := &fake{raws: map[string]any{}, fetched: map[string]time.Time{}, stale: map[string]bool{}}
	f.raws[path("head", "all", 0)] = head(rowJSON, 0, "")
	f.raws[path("tail", "all", 0)] = tail(nil, false)
	f.raws[path("strip", "all", 0)] = mustDecode(t, `{"tiles":[]}`)
	return f
}

func TestHomeIsTrimmedToItsActualEncodedSize(t *testing.T) {
	f := bigHome(t, 6)
	home, body, err := Home("all", f.load)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) > HomeBytes {
		t.Fatalf("body = %d bytes, cap %d", len(body), HomeBytes)
	}
	if home.Source != "partial" || len(home.Rows) != 6 {
		t.Fatalf("source %q, rows %d (no row is ever dropped)", home.Source, len(home.Rows))
	}
	if count := len(home.Rows[0].Items); count >= ItemCap || count < 1 {
		t.Fatalf("items per row = %d", count)
	}
	used := map[string]bool{}
	for _, h := range home.Hero {
		used[h.ID] = true
	}
	for _, r := range home.Rows {
		for _, it := range r.Items {
			used[it.ID] = true
		}
	}
	if len(home.Titles) != len(used) {
		t.Errorf("titles = %d, listed = %d", len(home.Titles), len(used))
	}
}

func TestFitKeepsTheMostItemsThatFitExactly(t *testing.T) {
	build := func() *HomeResponse {
		titles := Titles{}
		var rows []Row
		for r := 0; r < 3; r++ {
			var refs []Ref
			for i := 0; i < ItemCap; i++ {
				id := fmt.Sprintf("movie:%d", r*100+i+1)
				refs = append(refs, titles.Reference(id, Title{Title: strings.Repeat("x", 50), Kind: "movie", Summary: strings.Repeat("s", 100)}, Extra{}))
			}
			rows = append(rows, Row{ID: fmt.Sprintf("r%d", r), RowMeta: RowMeta{Type: "best", Layout: "wide", Heading: "H"}, Items: refs})
		}
		return &HomeResponse{SchemaVersion: 2, GeneratedAt: "2026-01-15T12:00:00Z", Source: "live", Type: "all", Titles: titles,
			Hero: []Ref{{ID: "movie:1"}}, Strip: []StripTile{}, Rows: rows}
	}
	fullSize, _ := contract.Size(build())
	for _, limit := range []int{fullSize, fullSize + 1, fullSize - 1, fullSize * 3 / 4, fullSize / 2, fullSize / 5, 1} {
		got, body, err := fitHome(build(), limit)
		if err != nil {
			t.Fatal(err)
		}
		n := len(got.Rows[0].Items)
		if limit >= fullSize {
			if n != ItemCap || got.Source != "live" {
				t.Errorf("limit %d: kept %d items, source %q", limit, n, got.Source)
			}
			continue
		}
		if len(got.Rows) != 3 || got.Source != "partial" || n < 1 || n > ItemCap-1 {
			t.Errorf("limit %d: rows %d, source %q, items %d", limit, len(got.Rows), got.Source, n)
			continue
		}
		if n > 1 && len(body) > limit {
			t.Errorf("limit %d: %d bytes", limit, len(body))
		}
		if n < ItemCap-1 {
			if size, _ := contract.Size(trimHome(build(), n+1)); size <= limit {
				t.Errorf("limit %d: %d items kept but %d fit (%d bytes)", limit, n, n+1, size)
			}
		}
		// Only the titles still listed (and the hero) remain.
		if len(got.Titles) != 3*n+boolInt(!hasRef(got, "movie:1")) {
			t.Errorf("limit %d: titles %d for %d items a row", limit, len(got.Titles), n)
		}
	}
}

func hasRef(h *HomeResponse, id string) bool {
	for _, r := range h.Rows {
		for _, it := range r.Items {
			if it.ID == id {
				return true
			}
		}
	}
	return false
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func TestPageIsTrimmedToItsActualEncodedSize(t *testing.T) {
	f := bigHome(t, 10)
	page, body, err := Page("all", 1, f.load)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) > PageBytes || page.Source != "partial" || len(page.Rows) != PageRows {
		t.Fatalf("%d bytes (cap %d), source %q, rows %d", len(body), PageBytes, page.Source, len(page.Rows))
	}
	count := len(page.Rows[0].Items)
	if count < 1 || count >= ItemCap || len(page.Titles) != count*PageRows {
		t.Errorf("items %d, titles %d", count, len(page.Titles))
	}
	// One more item a row would not fit: trim the untrimmed page to count+1.
	f = bigHome(t, 10)
	rows, _, _, _ := window(f.load, "all", map[string]Part{HeadSpec("all").Name: f.load([]Spec{HeadSpec("all")})[HeadSpec("all").Name]}, 10, nil)
	titles := Titles{}
	full := &PageResponse{SchemaVersion: 2, GeneratedAt: page.GeneratedAt, Source: "live", Type: "all", Page: 1, Titles: titles,
		Rows: Assemble(rows[6:10], titles)}
	if size, _ := contract.Size(trimPage(full, count+1)); size <= PageBytes && count < ItemCap-1 {
		t.Errorf("%d items fit (%d bytes) but %d were kept", count+1, size, count)
	}
}
