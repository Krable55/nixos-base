package views

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/text"
)

const (
	bnewIndexPath   = "/api/v1/explore/browse?type=movies"
	bnewSectionPath = "/api/v1/explore/browse/section?type=movies&section=moods"
)

func bnewTile(name, extra string) string {
	return `{"name":"` + name + `","backdrop":"https://image.tmdb.org/t/p/w1280/` + strings.ToLower(strings.ReplaceAll(name, " ", "")) + `.jpg"` + extra + `}`
}

func bnewIndex(sections, tiles string, partial string) string {
	return `{"sections":` + sections + `,"tiles":` + tiles + `,"partial":` + partial + `}`
}

const bnewAllSections = `[{"id":"genres","title":"Genres"},{"id":"moods","title":"Moods"}]`

func bnewSectionOK(t *testing.T, kind, section string, f *bnewFake) (*SectionResponse, []byte) {
	t.Helper()
	resp, body, err := Section(kind, section, f.load)
	if err != nil {
		t.Fatalf("Section(%q,%q): %v", kind, section, err)
	}
	return resp, body
}

func TestBrowseSectionSpecsMatchPython(t *testing.T) {
	i := IndexSpec("shows")
	if i.Name != "browse index shows" || i.Path != "/api/v1/explore/browse?type=shows" {
		t.Errorf("index spec = %q %q", i.Name, i.Path)
	}
	s := SectionSpec("all", "world")
	if s.Name != "browse section all world" || s.Path != "/api/v1/explore/browse/section?type=all&section=world" {
		t.Errorf("section spec = %q %q", s.Name, s.Path)
	}
}

func TestBrowseSectionFixtureGenresAddsFastTilesThenSectionTiles(t *testing.T) {
	f := bnewNewFake(map[string]any{bnewIndexPath: bnewFixture(t, "browse", "index"),
		"/api/v1/explore/browse/section?type=movies&section=genres": bnewFixture(t, "browse", "section")})
	resp, body := bnewSectionOK(t, "movies", "genres", f)
	if resp.SchemaVersion != 2 || resp.Section != "genres" || resp.Type != "movies" || resp.Building || resp.Source == "" {
		t.Errorf("envelope = %+v", resp)
	}
	if len(resp.Sections) != 7 || resp.Sections[0].ID != "genres" || resp.Sections[0].Heading != "Genres" {
		t.Errorf("sections = %+v", resp.Sections)
	}
	if len(resp.Tiles) == 0 {
		t.Error("no tiles")
	}
	if !slices.Equal(f.calls[0], []string{"browse index movies"}) || !slices.Equal(f.calls[1], []string{"browse section movies genres"}) || len(f.calls) != 2 {
		t.Errorf("loader calls = %v", f.calls)
	}
	var wire struct {
		Tiles []map[string]json.RawMessage `json:"tiles"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatal(err)
	}
	for _, tile := range wire.Tiles {
		if len(tile) != 5 {
			t.Errorf("tile keys = %v, want id label hue art to", tile)
		}
	}
}

func TestBrowseSectionIndexRules(t *testing.T) {
	tiles := `[
	 {"kind":"movie","genre":28,"name":"Action","backdrop":"https://image.tmdb.org/t/p/w1280/a.jpg"},
	 {"kind":"show","genre":18,"name":"Drama","backdrop":"https://image.tmdb.org/t/p/w1280/d.jpg"},
	 {"kind":"movie","genre":35,"name":"Comedy","backdrop":"https://evil.test/c.jpg"},
	 {"kind":"movie","genre":36,"name":"No art"},
	 {"kind":"movie","name":"No target","backdrop":"https://image.tmdb.org/t/p/w1280/n.jpg"},
	 {"kind":"movie","genre":37,"name":"  ","backdrop":"https://image.tmdb.org/t/p/w1280/n.jpg"},
	 {"kind":"movie","genre":38,"mood":"cozy","name":"Mood","backdrop":"https://image.tmdb.org/t/p/w1280/m.jpg"},
	 {"kind":"movie","category":"scary-night","name":"Scary","backdrop":"/api/v1/artwork/tmdb/w300/s.jpg"}, "x", null, 4]`
	for _, tc := range []struct {
		kind string
		want []string
	}{{"movies", []string{"Action", "Scary"}}, {"shows", []string{"Drama"}}, {"all", []string{"Action", "Drama", "Scary"}}} {
		path := "/api/v1/explore/browse?type=" + tc.kind
		raw := bnewIndex(bnewAllSections, tiles, "false")
		f := bnewNewFake(map[string]any{path: bnewDecode(t, raw)})
		// The index alone answers genres when the section part is a hole: partial.
		resp, _ := bnewSectionOK(t, tc.kind, "genres", f)
		var labels []string
		for _, tile := range resp.Tiles {
			labels = append(labels, tile.Label)
		}
		if !slices.Equal(labels, tc.want) {
			t.Errorf("%s: tiles %v, want %v", tc.kind, labels, tc.want)
		}
		if resp.Source != "partial" {
			t.Errorf("%s: genres without its section part is partial, got %q", tc.kind, resp.Source)
		}
	}
}

func TestBrowseSectionTileFields(t *testing.T) {
	tiles := `[{"kind":"movie","genre":28,"name":"Action Heroes","backdrop":"https://image.tmdb.org/t/p/w1280/a.jpg"},
	 {"kind":"movie","category":"Bad Cat!","name":"Sci-Fi / Space","backdrop":"/api/v1/artwork/c1.png"}]`
	f := bnewNewFake(map[string]any{bnewIndexPath: bnewDecode(t, bnewIndex(bnewAllSections, tiles, "false"))})
	resp, _ := bnewSectionOK(t, "movies", "genres", f)
	if len(resp.Tiles) != 1 {
		t.Fatalf("tiles = %+v", resp.Tiles)
	}
	got := resp.Tiles[0]
	want := SectionEntry{ID: "genres:action-heroes", Label: "Action Heroes", Hue: text.TileHue("Action Heroes"),
		Art: "/img/t/w780/a.jpg", To: Target{Type: "movies", Genre: 28}}
	if got != want {
		t.Errorf("tile = %+v, want %+v", got, want)
	}
}

func TestBrowseSectionIndexSectionsListAllowlistDedupeHeading(t *testing.T) {
	sections := `[{"id":"genres","title":"Genres"},{"id":"genres","title":"Again"},{"id":"nope","title":"X"},{"id":5,"title":"X"},
	 {"id":"moods","title":"  "},{"id":"stories","title":"` + strings.Repeat("S", 40) + `"},{"id":"world","title":"Around"},"x",null]`
	f := bnewNewFake(map[string]any{bnewIndexPath: bnewDecode(t, bnewIndex(sections, `[]`, "false"))})
	resp, _ := bnewSectionOK(t, "movies", "genres", f)
	want := []SectionHeading{{"genres", "Genres"}, {"stories", strings.Repeat("S", 32)}, {"world", "Around"}}
	if !slices.Equal(resp.Sections, want) {
		t.Errorf("sections = %+v, want %+v", resp.Sections, want)
	}
	// No sections at all is still a list, never null.
	f = bnewNewFake(map[string]any{bnewIndexPath: bnewDecode(t, `{"tiles":[]}`)})
	resp, body := bnewSectionOK(t, "movies", "genres", f)
	if resp.Sections == nil || resp.Tiles == nil || !strings.Contains(string(body), `"sections":[]`) || !strings.Contains(string(body), `"tiles":[]`) {
		t.Errorf("empty lists must encode as []: %s", body)
	}
}

func TestBrowseSectionNonGenresNeedItsPart(t *testing.T) {
	idx := bnewDecode(t, bnewIndex(bnewAllSections, `[{"kind":"movie","genre":28,"name":"Action","backdrop":"https://image.tmdb.org/t/p/w1280/a.jpg"}]`, "false"))
	f := bnewNewFake(map[string]any{bnewIndexPath: idx})
	if _, _, err := Section("movies", "moods", f.load); !errors.Is(err, ErrUnavailable) {
		t.Errorf("moods without its part: %v", err)
	}
	// With its part: only its tiles, not the genre tiles.
	f.raws[bnewSectionPath] = bnewDecode(t, `{"tiles":[{"mood":"","genre":9,"kind":"movie","name":"Cozy","category":"cozy","backdrop":"https://image.tmdb.org/t/p/w1280/c.jpg"}]}`)
	resp, _ := bnewSectionOK(t, "movies", "moods", f)
	if len(resp.Tiles) != 1 || resp.Tiles[0].ID != "moods:cozy" || resp.Tiles[0].To != (Target{Type: "movies", Cat: "cozy"}) {
		t.Errorf("tiles = %+v", resp.Tiles)
	}
	if resp.Source != "live" {
		t.Errorf("source = %q", resp.Source)
	}
}

func TestBrowseSectionBuildingIsNotAnError(t *testing.T) {
	idx := bnewDecode(t, bnewIndex(bnewAllSections, `[{"kind":"movie","genre":28,"name":"Action","backdrop":"https://image.tmdb.org/t/p/w1280/a.jpg"}]`, "false"))
	for _, section := range []string{"moods", "genres"} {
		path := "/api/v1/explore/browse/section?type=movies&section=" + section
		f := bnewNewFake(map[string]any{bnewIndexPath: idx, path: bnewDecode(t, `{"building":true,"tiles":[]}`)})
		resp, _ := bnewSectionOK(t, "movies", section, f)
		if !resp.Building || resp.Source != "live" {
			t.Errorf("%s: building=%v source=%q (a build in progress is not partial)", section, resp.Building, resp.Source)
		}
		if section == "genres" && len(resp.Tiles) != 1 {
			t.Errorf("genres while building keeps the fast tiles: %+v", resp.Tiles)
		}
		if section == "moods" && len(resp.Tiles) != 0 {
			t.Errorf("moods while building: %+v", resp.Tiles)
		}
	}
	b := SectionSpec("movies", "moods").Parse(bnewDecode(t, `{"building":true,"tiles":[]}`))
	if _, ok := b.(*Building); !ok {
		t.Fatalf("a building body parses to %T", b)
	}
	if _, ok := b.(Unkept); !ok {
		t.Error("Building must be Unkept")
	}
	// Building is only a flag when the body is otherwise usable: unusable wins (nil).
	if v := SectionSpec("movies", "moods").Parse(bnewDecode(t, `{"building":true}`)); v != nil {
		t.Errorf("building without tiles = %v, want nil", v)
	}
	if v := SectionSpec("movies", "moods").Parse(bnewDecode(t, `{"building":"yes","tiles":[]}`)); v == nil {
		t.Error("only a true building flag counts")
	} else if _, ok := v.(*Building); ok {
		t.Error("a string is not true")
	}
}

func TestBrowseSectionPartialAndStaleAndStamp(t *testing.T) {
	idx := bnewDecode(t, bnewIndex(bnewAllSections, `[]`, "true"))
	f := bnewNewFake(map[string]any{bnewIndexPath: idx, bnewSectionPath: bnewDecode(t, `{"tiles":[]}`)})
	if resp, _ := bnewSectionOK(t, "movies", "moods", f); resp.Source != "partial" {
		t.Errorf("a partial index is partial: %q", resp.Source)
	}
	f.raws[bnewIndexPath] = bnewDecode(t, bnewIndex(bnewAllSections, `[]`, "false"))
	f.stale[bnewSectionPath] = true
	f.fetched[bnewIndexPath] = bnewBase.Add(-90 * time.Second)
	resp, _ := bnewSectionOK(t, "movies", "moods", f)
	if resp.Source != "stale" || resp.GeneratedAt != "2026-01-15T11:58:30Z" {
		t.Errorf("source/stamp = %q %q", resp.Source, resp.GeneratedAt)
	}
	// A building section is not part of the stamp: only the index is.
	f2 := bnewNewFake(map[string]any{bnewIndexPath: idx, bnewSectionPath: bnewDecode(t, `{"building":true,"tiles":[]}`)})
	f2.fetched[bnewIndexPath] = bnewBase.Add(time.Hour)
	if r, _ := bnewSectionOK(t, "movies", "moods", f2); r.GeneratedAt != "2026-01-15T13:00:00Z" {
		t.Errorf("stamp = %q", r.GeneratedAt)
	}
}

func TestBrowseSectionIdsAreNumberedAndCapped(t *testing.T) {
	var tiles []string
	for i := 0; i < 70; i++ {
		name := "Same"
		if i >= 3 {
			name = "T" + bnewItoa(i)
		}
		tiles = append(tiles, bnewTile(name, `,"kind":"movie","genre":28`))
	}
	idx := bnewDecode(t, bnewIndex(bnewAllSections, `[`+strings.Join(tiles[:2], ",")+`]`, "false"))
	f := bnewNewFake(map[string]any{bnewIndexPath: idx,
		"/api/v1/explore/browse/section?type=movies&section=genres": bnewDecode(t, `{"tiles":[`+strings.Join(tiles, ",")+`]}`)})
	resp, _ := bnewSectionOK(t, "movies", "genres", f)
	if len(resp.Tiles) != SectionTile {
		t.Fatalf("%d tiles, want the cap %d", len(resp.Tiles), SectionTile)
	}
	ids := []string{resp.Tiles[0].ID, resp.Tiles[1].ID, resp.Tiles[2].ID, resp.Tiles[3].ID}
	if !slices.Equal(ids, []string{"genres:same", "genres:same-2", "genres:same-3", "genres:same-4"}) {
		t.Errorf("ids = %v", ids)
	}
	seen := map[string]bool{}
	for _, tile := range resp.Tiles {
		if seen[tile.ID] {
			t.Errorf("id %q twice", tile.ID)
		}
		seen[tile.ID] = true
	}
}

func TestBrowseSectionRejectsInputThePythonRouteRefuses(t *testing.T) {
	f := bnewNewFake(map[string]any{})
	for _, c := range []struct {
		kind, section string
		want          error
	}{{"x", "genres", ErrBadType}, {"movies", "", ErrBadSection}, {"movies", "Genres", ErrBadSection}, {"movies", "genres\n", ErrBadSection},
		{"movies", "worlds ", ErrBadSection}, {"movies", "all", ErrBadSection}, {"movies", "collection", ErrBadSection}, {"movies", "%67enres", ErrBadSection}} {
		resp, body, err := Section(c.kind, c.section, f.load)
		if !errors.Is(err, c.want) || resp != nil || body != nil {
			t.Errorf("%+v: %v %v %v", c, resp, body, err)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("refused input loaded %v", f.calls)
	}
	for _, section := range []string{"genres", "moods", "stories", "worlds", "eras", "world", "collections"} {
		if _, _, err := Section("all", section, f.load); errors.Is(err, ErrBadSection) {
			t.Errorf("%s refused", section)
		}
	}
}

func TestBrowseSectionHolesMissingAndOddParts(t *testing.T) {
	idx := bnewDecode(t, bnewIndex(bnewAllSections, `[]`, "false"))
	// No index: one call, then unavailable.
	f := bnewNewFake(map[string]any{})
	if _, _, err := Section("movies", "genres", f.load); !errors.Is(err, ErrUnavailable) || len(f.calls) != 1 {
		t.Errorf("no index: %v after %v", err, f.calls)
	}
	// A missing index is an outage (503), as Python's except Missing: return None.
	f = bnewNewFake(map[string]any{})
	f.missing[bnewIndexPath] = true
	if _, _, err := Section("movies", "genres", f.load); !errors.Is(err, ErrUnavailable) || len(f.calls) != 1 {
		t.Errorf("missing index: %v after %v", err, f.calls)
	}
	// A missing section is a 404, for genres too.
	for _, section := range []string{"genres", "moods"} {
		f = bnewNewFake(map[string]any{bnewIndexPath: idx})
		f.missing["/api/v1/explore/browse/section?type=movies&section="+section] = true
		if resp, body, err := Section("movies", section, f.load); !errors.Is(err, ErrMissing) || resp != nil || body != nil {
			t.Errorf("missing %s: %v %v %v", section, resp, body, err)
		}
	}
	odd := func(specs []Spec) map[string]Part {
		return map[string]Part{specs[0].Name: {Fetched: bnewBase, Value: "x"}}
	}
	if _, _, err := Section("movies", "genres", odd); !errors.Is(err, ErrUnavailable) {
		t.Errorf("odd index: %v", err)
	}
	calls := 0
	oddSection := func(specs []Spec) map[string]Part {
		calls++
		if calls == 1 {
			return map[string]Part{specs[0].Name: {Fetched: bnewBase, Value: IndexSpec("movies").Parse(idx)}}
		}
		return map[string]Part{specs[0].Name: {Fetched: bnewBase, Value: 7}}
	}
	if _, _, err := Section("movies", "moods", oddSection); !errors.Is(err, ErrUnavailable) {
		t.Errorf("odd section part: %v", err)
	}
	calls = 0
	if resp, _, err := Section("movies", "genres", oddSection); err != nil || resp.Source != "partial" {
		t.Errorf("odd genres section part is a hole: %v %v", resp, err)
	}
}

func TestBrowseSectionUnusableBodiesParseToNothing(t *testing.T) {
	for name, body := range map[string]string{"array": `[]`, "null": `null`, "no tiles": `{}`, "tiles object": `{"tiles":{}}`, "string": `"x"`} {
		raw := bnewDecode(t, body)
		if v := IndexSpec("movies").Parse(raw); v != nil {
			t.Errorf("index %s parsed to %v", name, v)
		}
		if v := SectionSpec("movies", "moods").Parse(raw); v != nil {
			t.Errorf("section %s parsed to %v", name, v)
		}
	}
}
