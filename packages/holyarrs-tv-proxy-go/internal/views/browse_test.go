package views

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	bnewCatPath   = "/api/v1/explore/browse/category?type=movies&id=cozy"
	bnewGenrePath = "/api/v1/explore/genre?type=movies&genre=28"
)

func bnewBrowseOK(t *testing.T, kind, cat, genre string, f *bnewFake) (*BrowseResponse, []byte) {
	t.Helper()
	resp, body, err := Browse(kind, cat, genre, f.load)
	if err != nil {
		t.Fatalf("Browse(%q,%q,%q): %v", kind, cat, genre, err)
	}
	if resp == nil || len(body) == 0 {
		t.Fatalf("Browse gave %v, %d bytes", resp, len(body))
	}
	return resp, body
}

func TestBrowseSpecsMatchPython(t *testing.T) {
	c := CategorySpec("movies", "cozy")
	if c.Name != "browse cat movies cozy" || c.Path != bnewCatPath {
		t.Errorf("category spec = %q %q", c.Name, c.Path)
	}
	g := GenreSpec("shows", "28")
	if g.Name != "browse genre shows 28" || g.Path != "/api/v1/explore/genre?type=shows&genre=28" {
		t.Errorf("genre spec = %q %q", g.Name, g.Path)
	}
}

func TestBrowseCategoryFixture(t *testing.T) {
	f := bnewNewFake(map[string]any{bnewCatPath: bnewFixture(t, "browse", "category")})
	resp, body := bnewBrowseOK(t, "movies", "cozy", "", f)
	if resp.SchemaVersion != 2 || resp.Type != "movies" || resp.Source != "live" || resp.More {
		t.Errorf("envelope = %+v", resp)
	}
	if resp.GeneratedAt != "2026-01-15T12:00:00Z" {
		t.Errorf("generated_at = %q", resp.GeneratedAt)
	}
	if resp.Name == "" || len(resp.Rows) != 1 || resp.Rows[0].ID != "browse-1" || resp.Rows[0].Type != "browse" ||
		resp.Rows[0].Layout != "wide" || resp.Rows[0].Heading != resp.Name {
		t.Errorf("rows = %+v", resp.Rows)
	}
	if !slices.Equal(f.calls[0], []string{"browse cat movies cozy"}) || len(f.calls) != 1 {
		t.Errorf("loader calls = %v", f.calls)
	}
	var wire map[string]any
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"schema_version", "generated_at", "source", "type", "name", "titles", "rows", "more"} {
		if _, ok := wire[key]; !ok {
			t.Errorf("body lacks %q", key)
		}
	}
	if len(wire) != 8 {
		t.Errorf("body has extra keys: %v", wire)
	}
}

func bnewCategory(name string, n int) string {
	items, _ := json.Marshal(bnewItems(1, n, "movie"))
	nm, _ := json.Marshal(name)
	return `{"name":` + string(nm) + `,"items":` + string(items) + `}`
}

func TestBrowseCategorySplitsTwoRowsAndCapsFortyDistinct(t *testing.T) {
	for _, tc := range []struct {
		n    int
		rows []int
	}{{0, nil}, {1, []int{1}}, {20, []int{20}}, {21, []int{20, 1}}, {40, []int{20, 20}}, {41, []int{20, 20}}, {90, []int{20, 20}}} {
		f := bnewOnly(t, bnewCatPath, bnewCategory("Cozy", tc.n))
		resp, _ := bnewBrowseOK(t, "movies", "cozy", "", f)
		var got []int
		for _, r := range resp.Rows {
			got = append(got, len(r.Items))
		}
		if !slices.Equal(got, tc.rows) {
			t.Errorf("%d items: rows of %v, want %v", tc.n, got, tc.rows)
		}
		if len(tc.rows) == 2 {
			if resp.Rows[1].ID != "browse-2" || resp.Rows[1].Heading != "More in Cozy" {
				t.Errorf("second row = %q %q", resp.Rows[1].ID, resp.Rows[1].Heading)
			}
		}
		if resp.Rows == nil {
			t.Errorf("rows must encode as [], not null")
		}
	}
}

func TestBrowseCategoryDuplicatesKeepFirstAndName(t *testing.T) {
	body := `{"name":"  Cozy\u0000Nights  ","items":[
	  {"tmdb_id":"7","kind":"movie","name":"First","overview":"one"},
	  {"tmdb_id":"7","kind":"movie","name":"Second","overview":"two","year":2001},
	  {"tmdb_id":"7","kind":"show","name":"Other kind"},
	  {"tmdb_id":"07","kind":"movie","name":"Bad id"},{"tmdb_id":7,"kind":"movie","name":"Numeric id"},
	  {"tmdb_id":"8","kind":"clip","name":"Bad kind"},{"tmdb_id":"9","kind":"movie","name":"  "},"x",null]}`
	resp, _ := bnewBrowseOK(t, "movies", "cozy", "", bnewOnly(t, bnewCatPath, body))
	if resp.Name != "Cozy Nights" {
		t.Errorf("name = %q", resp.Name)
	}
	ids := []string{}
	for _, it := range resp.Rows[0].Items {
		ids = append(ids, it.ID)
	}
	if !slices.Equal(ids, []string{"movie:7", "show:7"}) {
		t.Errorf("ids = %v", ids)
	}
	if resp.Titles["movie:7"].Title != "First" || resp.Titles["movie:7"].Summary != "one" || resp.Titles["movie:7"].Year != 0 {
		t.Errorf("first copy must win: %+v", resp.Titles["movie:7"])
	}
}

func TestBrowseCategoryUnusableBodiesAreUnavailable(t *testing.T) {
	for name, body := range map[string]string{
		"array": `[]`, "string": `"x"`, "null": `null`, "no items": `{"name":"A"}`, "items object": `{"name":"A","items":{}}`,
		"no name": `{"items":[]}`, "blank name": `{"name":" \u0001 ","items":[]}`, "number name": `{"name":5,"items":[]}`,
		"name object": `{"name":{},"items":[]}`,
	} {
		_, _, err := Browse("movies", "cozy", "", bnewOnly(t, bnewCatPath, body).load)
		if !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: err = %v, want ErrUnavailable", name, err)
		}
	}
}

func TestBrowseRejectsInputThePythonRouteRefuses(t *testing.T) {
	ok := bnewOnly(t, bnewCatPath, bnewCategory("A", 1))
	cases := []struct {
		name           string
		kind, cat, gen string
		want           error
	}{
		{"bad type", "music", "cozy", "", ErrBadType}, {"empty type", "", "cozy", "", ErrBadType}, {"upper type", "Movies", "cozy", "", ErrBadType},
		{"neither", "movies", "", "", ErrBadSelector}, {"both", "movies", "cozy", "28", ErrBadSelector},
		{"cat upper", "movies", "Cozy", "", ErrBadCategory}, {"cat underscore", "movies", "co_zy", "", ErrBadCategory},
		{"cat 41", "movies", strings.Repeat("a", 41), "", ErrBadCategory}, {"cat newline", "movies", "cozy\n", "", ErrBadCategory},
		{"cat space", "movies", "co zy", "", ErrBadCategory}, {"cat unicode digit", "movies", "٣", "", ErrBadCategory},
		{"cat slash", "movies", "a/b", "", ErrBadCategory}, {"cat query", "movies", "a&b=1", "", ErrBadCategory},
		{"genre zero", "movies", "", "0", ErrBadGenre}, {"genre leading zero", "movies", "", "028", ErrBadGenre},
		{"genre 7 digits", "movies", "", "1234567", ErrBadGenre}, {"genre sign", "movies", "", "+5", ErrBadGenre},
		{"genre alpha", "movies", "", "2a", ErrBadGenre}, {"genre newline", "movies", "", "28\n", ErrBadGenre},
		{"genre unicode digit", "movies", "", "٣", ErrBadGenre}, {"genre minus", "movies", "", "-1", ErrBadGenre},
	}
	for _, c := range cases {
		before := len(ok.calls)
		resp, body, err := Browse(c.kind, c.cat, c.gen, ok.load)
		if !errors.Is(err, c.want) || resp != nil || body != nil {
			t.Errorf("%s: got %v %v %v, want %v", c.name, resp, body, err, c.want)
		}
		if len(ok.calls) != before {
			t.Errorf("%s: invalid input must not load anything", c.name)
		}
	}
	for _, edge := range []struct{ kind, cat, gen string }{{"all", strings.Repeat("a", 40), ""}, {"shows", "a-1", ""}, {"movies", "-", ""}, {"movies", "", "1"}, {"movies", "", "999999"}} {
		_, _, err := Browse(edge.kind, edge.cat, edge.gen, ok.load)
		if errors.Is(err, ErrBadCategory) || errors.Is(err, ErrBadGenre) || errors.Is(err, ErrBadType) || errors.Is(err, ErrBadSelector) {
			t.Errorf("%+v refused as input: %v", edge, err)
		}
	}
}

func TestBrowseMissingAndHoles(t *testing.T) {
	f := bnewNewFake(map[string]any{})
	if _, _, err := Browse("movies", "cozy", "", f.load); !errors.Is(err, ErrUnavailable) {
		t.Errorf("hole: %v", err)
	}
	f.missing[bnewCatPath] = true
	resp, body, err := Browse("movies", "cozy", "", f.load)
	if !errors.Is(err, ErrMissing) || resp != nil || body != nil {
		t.Errorf("404: %v %v %v", resp, body, err)
	}
	if errors.Is(ErrMissing, ErrUnavailable) || errors.Is(ErrUnavailable, ErrMissing) {
		t.Error("missing and unavailable are different answers (404, 503)")
	}
	// A loader that answers with something else for the name is a hole, never a panic.
	odd := func(specs []Spec) map[string]Part {
		return map[string]Part{specs[0].Name: {Fetched: bnewBase, Value: 42}}
	}
	if _, _, err := Browse("movies", "cozy", "", odd); !errors.Is(err, ErrUnavailable) {
		t.Errorf("wrong part type: %v", err)
	}
	nilPart := func(specs []Spec) map[string]Part { return map[string]Part{specs[0].Name: {}} }
	if _, _, err := Browse("movies", "cozy", "", nilPart); !errors.Is(err, ErrUnavailable) {
		t.Errorf("nil part value: %v", err)
	}
	if _, _, err := Browse("movies", "cozy", "", func([]Spec) map[string]Part { return nil }); !errors.Is(err, ErrUnavailable) {
		t.Errorf("nil map: %v", err)
	}
	var typedNil *BrowseValue
	if _, _, err := Browse("movies", "cozy", "", func(s []Spec) map[string]Part { return map[string]Part{s[0].Name: {Value: typedNil}} }); !errors.Is(err, ErrUnavailable) {
		t.Errorf("typed nil: %v", err)
	}
}

func TestBrowseStaleAndFetchedEnvelope(t *testing.T) {
	f := bnewNewFake(map[string]any{bnewCatPath: bnewDecode(t, bnewCategory("A", 3))})
	f.stale[bnewCatPath] = true
	f.fetched[bnewCatPath] = time.Date(2026, 1, 15, 11, 59, 58, 900_000_000, time.FixedZone("x", 3600))
	resp, _ := bnewBrowseOK(t, "movies", "cozy", "", f)
	if resp.Source != "stale" || resp.GeneratedAt != "2026-01-15T10:59:58Z" {
		t.Errorf("stale envelope = %q %q", resp.Source, resp.GeneratedAt)
	}
}

func bnewGenre(name string, rows string, partial string) string {
	return `{"genre":{"name":` + name + `},"partial":` + partial + `,"rows":` + rows + `}`
}

func bnewRow(id, typ, title string, items []any) string {
	b, _ := json.Marshal(items)
	return `{"id":"` + id + `","type":"` + typ + `","title":"` + title + `","items":` + string(b) + `}`
}

func TestBrowseGenreFixtureAndRules(t *testing.T) {
	f := bnewNewFake(map[string]any{bnewGenrePath: bnewFixture(t, "browse", "genre")})
	resp, _ := bnewBrowseOK(t, "movies", "", "28", f)
	if len(resp.Rows) == 0 || len(resp.Rows) > GenreRows || resp.Name == "" || resp.More {
		t.Errorf("genre = %+v", resp)
	}
	if !slices.Equal(f.calls[0], []string{"browse genre movies 28"}) {
		t.Errorf("calls = %v", f.calls)
	}
	seen := map[string]bool{}
	for _, r := range resp.Rows {
		if seen[r.ID] {
			t.Errorf("row id %q twice", r.ID)
		}
		seen[r.ID] = true
	}
}

func TestBrowseGenreSixRowsDedupedMarkersAndPartial(t *testing.T) {
	rows := []string{}
	for i := 0; i < 9; i++ {
		rows = append(rows, bnewRow("r"+bnewItoa(i%7), "row", "Row "+bnewItoa(i), bnewItems(100*i+1, 2, "movie")))
	}
	rows = append(rows[:2], append([]string{`{"id":"mk","type":"top_services","title":"Streaming","items":[]}`,
		bnewRow("hid", "hidden", "H", bnewItems(1, 1, "movie")), `{"id":5,"type":"row","title":"numeric id","items":[{"tmdb_id":"1","kind":"movie","name":"A"}]}`,
		bnewRow("e1", "row", "No items", nil), bnewRow("x", "Bad Type!", "T", bnewItems(1, 1, "movie")), bnewRow("blank", "row", "  ", bnewItems(1, 1, "movie"))}, rows[2:]...)...)
	body := bnewGenre(`"Drama"`, "["+strings.Join(rows, ",")+"]", "true")
	resp, _ := bnewBrowseOK(t, "movies", "", "18", bnewOnly(t, "/api/v1/explore/genre?type=movies&genre=18", body))
	ids := []string{}
	for _, r := range resp.Rows {
		ids = append(ids, r.ID)
	}
	if !slices.Equal(ids, []string{"r0", "r1", "r2", "r3", "r4", "r5"}) {
		t.Errorf("row ids = %v (markers, hidden, empty and duplicate upstream ids are not listed; six at most)", ids)
	}
	if resp.Name != "Drama" || resp.Source != "partial" {
		t.Errorf("name/source = %q %q", resp.Name, resp.Source)
	}
	for _, r := range resp.Rows {
		if r.Layout != "wide" || r.Type != "row" {
			t.Errorf("row meta = %+v", r.RowMeta)
		}
	}
}

func TestBrowseGenreUnusableBodies(t *testing.T) {
	for name, body := range map[string]string{
		"array": `[]`, "no rows": `{"genre":{"name":"A"}}`, "no genre": `{"rows":[]}`, "genre string": `{"genre":"A","rows":[]}`,
		"blank name": `{"genre":{"name":"   "},"rows":[]}`, "rows object": `{"genre":{"name":"A"},"rows":{}}`,
		"name number": `{"genre":{"name":3},"rows":[]}`,
	} {
		if _, _, err := Browse("movies", "", "28", bnewOnly(t, bnewGenrePath, body).load); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A genre with no usable rows still answers, with none (as Python).
	resp, _ := bnewBrowseOK(t, "movies", "", "28", bnewOnly(t, bnewGenrePath, `{"genre":{"name":"A"},"rows":[]}`))
	if len(resp.Rows) != 0 || resp.Rows == nil {
		t.Errorf("rows = %#v", resp.Rows)
	}
}
