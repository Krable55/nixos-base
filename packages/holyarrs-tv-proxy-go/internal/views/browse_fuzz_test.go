package views

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"holyarrs-tv-proxy-go/internal/text"
)

// The keys each public object may carry: anything else upstream sends must never reach the TV.
var bnewKeys = map[string][]string{
	"browse":  {"schema_version", "generated_at", "source", "type", "name", "titles", "rows", "more"},
	"section": {"schema_version", "generated_at", "source", "type", "section", "building", "sections", "tiles"},
	"new":     {"schema_version", "generated_at", "source", "type", "building", "titles", "hero", "rows", "more"},
	"newpage": {"schema_version", "generated_at", "source", "type", "building", "page", "titles", "rows", "more"},
	"title":   {"title", "kind", "summary", "year", "genres", "poster", "backdrop", "card_art", "card_logo", "art_has_title", "mark", "trailer"},
	"row":     {"id", "type", "layout", "heading", "subtitle", "service", "attribution", "items"},
	"ref":     {"id", "fresh", "badge", "rank"},
	"fresh":   {"kind", "text"},
	"tile":    {"id", "label", "hue", "art", "to"},
	"to":      {"type", "cat", "genre"},
	"heading": {"id", "heading"},
}

var (
	bnewRowIDSyntax   = regexp.MustCompile(`^[a-z0-9][a-z0-9_:-]{0,63}$`)
	bnewTitleIDSyntax = regexp.MustCompile(`^(movie|show):[1-9][0-9]{0,17}$`)
	bnewArtSyntax     = regexp.MustCompile(`^/img/(t/(w92|w154|w185|w300|w342|w500|w780|w1280|h632|original)/[A-Za-z0-9_-]{1,75}\.(jpg|png|webp)|c/[A-Za-z0-9_-]{1,100}(\.[A-Za-z0-9_-]{1,20}){0,3}\.(jpg|jpeg|png|webp))$`)
)

func bnewObject(t testing.TB, where string, v any, kind string) map[string]any {
	t.Helper()
	obj, ok := v.(map[string]any)
	if !ok {
		t.Errorf("%s is %T, want an object", where, v)
		return nil
	}
	for key := range obj {
		if !bnewContains(bnewKeys[kind], key) {
			t.Errorf("%s carries %q, which is not a public %s field", where, key, kind)
		}
	}
	return obj
}

func bnewContains(list []string, s string) bool {
	for _, e := range list {
		if e == s {
			return true
		}
	}
	return false
}

// bnewCheck asserts what every answer must hold, whatever upstream sent: allowlisted keys only,
// local art paths, clean text, references that resolve, ids of the contract's syntax, caps, and
// within limit bytes. private: the text must also pass text.Private (the New & Popular rule).
func bnewCheck(t testing.TB, view string, body []byte, limit int, private bool) {
	t.Helper()
	if limit > 0 && len(body) > limit {
		t.Errorf("%s: %d bytes is over the %d limit", view, len(body), limit)
	}
	if !utf8.Valid(body) {
		t.Errorf("%s: body is not UTF-8", view)
	}
	v, err := Decode(body)
	if err != nil {
		t.Fatalf("%s: body does not decode: %v", view, err)
	}
	clean := func(where string, v any) {
		s, ok := v.(string)
		if !ok {
			t.Errorf("%s is %T", where, v)
			return
		}
		for _, r := range s {
			if r < 0x20 || r >= 0x7f && r <= 0x9f {
				t.Errorf("%s %q holds %U", where, s, r)
			}
		}
		if private && text.Private(s) {
			t.Errorf("%s %q may be private", where, s)
		}
	}
	top := bnewObject(t, view, v, view)
	titles, _ := top["titles"].(map[string]any)
	for id, raw := range titles {
		if !bnewTitleIDSyntax.MatchString(id) {
			t.Errorf("title id %q", id)
		}
		title := bnewObject(t, "title "+id, raw, "title")
		for _, f := range []string{"title", "summary"} {
			clean(f, title[f])
		}
		if gs, ok := title["genres"].([]any); ok {
			if len(gs) > 3 {
				t.Errorf("%d genres", len(gs))
			}
			for _, g := range gs {
				clean("genre", g)
			}
		}
		for _, f := range []string{"poster", "backdrop", "card_art", "card_logo"} {
			if art, ok := title[f].(string); ok && !bnewArtSyntax.MatchString(art) {
				t.Errorf("%s %q is not a local art path", f, art)
			}
		}
	}
	refs := map[string]bool{}
	ref := func(raw any) {
		r := bnewObject(t, "ref", raw, "ref")
		id, _ := r["id"].(string)
		refs[id] = true
		if _, ok := titles[id]; !ok {
			t.Errorf("reference %q has no title", id)
		}
		if fresh, ok := r["fresh"]; ok {
			f := bnewObject(t, "fresh", fresh, "fresh")
			clean("fresh text", f["text"])
		}
		if b, ok := r["badge"]; ok {
			clean("badge", b)
			if text.Units(b.(string)) > BadgeCap {
				t.Errorf("badge %q over %d units", b, BadgeCap)
			}
		}
	}
	if hero, ok := top["hero"].([]any); ok {
		if len(hero) > PopularHeroCap && view == "new" {
			t.Errorf("%d hero titles", len(hero))
		}
		for _, h := range hero {
			ref(h)
		}
	}
	rows, _ := top["rows"].([]any)
	seen := map[string]bool{}
	for _, raw := range rows {
		row := bnewObject(t, "row", raw, "row")
		id, _ := row["id"].(string)
		if !bnewRowIDSyntax.MatchString(id) || seen[id] {
			t.Errorf("row id %q (twice or bad)", id)
		}
		seen[id] = true
		clean("heading", row["heading"])
		if s, ok := row["subtitle"]; ok {
			clean("subtitle", s)
		}
		items, _ := row["items"].([]any)
		if len(items) > ItemCap || len(items) == 0 {
			t.Errorf("row %s has %d items", id, len(items))
		}
		inRow := map[string]bool{}
		for _, it := range items {
			ref(it)
			rid := it.(map[string]any)["id"].(string)
			if inRow[rid] {
				t.Errorf("row %s lists %s twice", id, rid)
			}
			inRow[rid] = true
		}
	}
	for id := range titles {
		if !refs[id] && view != "section" {
			t.Errorf("title %s is sent but nothing refers to it", id)
		}
	}
	if view == "browse" {
		clean("name", top["name"])
	}
	if view == "section" {
		for _, raw := range top["sections"].([]any) {
			h := bnewObject(t, "section heading", raw, "heading")
			clean("section heading", h["heading"])
		}
		ids := map[string]bool{}
		tiles := top["tiles"].([]any)
		if len(tiles) > SectionTile {
			t.Errorf("%d tiles", len(tiles))
		}
		for _, raw := range tiles {
			tile := bnewObject(t, "tile", raw, "tile")
			id, _ := tile["id"].(string)
			if !bnewRowIDSyntax.MatchString(id) || ids[id] {
				t.Errorf("tile id %q (twice or bad)", id)
			}
			ids[id] = true
			clean("label", tile["label"])
			if art, _ := tile["art"].(string); !bnewArtSyntax.MatchString(art) {
				t.Errorf("tile art %q", art)
			}
			to := bnewObject(t, "to", tile["to"], "to")
			if to["type"] == nil || (to["cat"] == nil) == (to["genre"] == nil) {
				t.Errorf("tile target %v needs a type and one of cat and genre", to)
			}
		}
	}
}

var bnewAllowedErrors = []error{ErrUnavailable, ErrMissing}

func bnewAllowed(err error) bool {
	if err == nil {
		return true
	}
	for _, e := range bnewAllowedErrors {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

// bnewServe is a Loader that serves, for every spec asked, what its Parse makes of v.
func bnewServe(v any) Loader {
	return func(specs []Spec) map[string]Part {
		out := map[string]Part{}
		for _, s := range specs {
			if value := s.Parse(v); value != nil {
				out[s.Name] = Part{Fetched: bnewBase, Value: value}
			}
		}
		return out
	}
}

// bnewExercise runs every builder over v served as every kind of part, checking what comes out.
func bnewExercise(t testing.TB, v any, sel, number uint8) {
	t.Helper()
	kind := bnewKinds[int(sel)%3]
	load := bnewServe(v)
	if _, body, err := Browse(kind, "cozy", "", load); !bnewAllowed(err) {
		t.Fatalf("Browse cat: %v", err)
	} else if err == nil {
		bnewCheck(t, "browse", body, BrowseBytes, false)
	}
	if _, body, err := Browse(kind, "", "28", load); !bnewAllowed(err) {
		t.Fatalf("Browse genre: %v", err)
	} else if err == nil {
		bnewCheck(t, "browse", body, BrowseBytes, false)
	}
	for _, section := range []string{"genres", "moods"} {
		if _, body, err := Section(kind, section, load); !bnewAllowed(err) {
			t.Fatalf("Section: %v", err)
		} else if err == nil {
			bnewCheck(t, "section", body, 0, false)
		}
	}
	if _, body, err := NewPopular(kind, load); !bnewAllowed(err) {
		t.Fatalf("NewPopular: %v", err)
	} else if err == nil {
		bnewCheck(t, "new", body, PopularFirstBytes, true)
	}
	n := int(number)%LastPage + 1
	if _, body, err := NewPopularRows(kind, n, load); !bnewAllowed(err) {
		t.Fatalf("NewPopularRows: %v", err)
	} else if err == nil {
		bnewCheck(t, "newpage", body, PopularPageBytes, true)
	}
}

// bnewKinds are the home types, for the fuzz selector.
var bnewKinds = [3]string{"all", "movies", "shows"}

func bnewSeeds(f *testing.F) {
	for _, name := range []string{"browse/category", "browse/genre", "browse/index", "browse/section", "new/page0", "new/page1"} {
		body, err := os.ReadFile(filepath.Join("testdata", name+".json"))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(body, uint8(0), uint8(0))
		f.Add(body, uint8(1), uint8(3))
	}
	for _, body := range []string{`null`, `[]`, `{}`, `"x"`, `{"rows":[],"items":[],"tiles":[],"head":[]}`,
		`{"name":"A","items":[{"tmdb_id":"1","kind":"movie","name":"Z"}],"building":true,"tiles":[],"rows":[{"id":"np_a","title":"T","items":[{"tmdb_id":"1","kind":"movie","name":"Z"}]}]}`,
		`{"genre":{"name":"G"},"rows":[{"id":"np_top_movies","type":"row","title":"T","items":[{"tmdb_id":"2","kind":"movie","name":"q@x.test"}]}],"hero":[{"tmdb_id":"3","kind":"show","name":"Hero","streaming":{"rank":1,"name":"<b>N</b>"}}]}`} {
		f.Add([]byte(body), uint8(2), uint8(1))
	}
}

func FuzzBnewViewsNeverPanic(f *testing.F) {
	bnewSeeds(f)
	f.Fuzz(func(t *testing.T, data []byte, sel, number uint8) {
		v, err := Decode(data)
		if err != nil {
			return
		}
		bnewExercise(t, v, sel, number)
	})
}

func FuzzBnewPopularPlain(f *testing.F) {
	for _, s := range []string{"", "plain", "<b>x</b>", "&lt;b&gt;", "&amp;amp;amp;lt;", "http://x.test", "a@b", "&#x80;&#0;&#xD800;", "&notit;", "localhostx", "\x00\xff", "  "} {
		f.Add(s, 24)
	}
	f.Fuzz(func(t *testing.T, s string, limit int) {
		limit = limit % 400
		if limit < 0 {
			limit = -limit
		}
		out := popularPlain(s, limit)
		if text.Units(out) > limit || !utf8.ValidString(out) || text.Private(out) || strings.ContainsAny(out, "<>") ||
			strings.TrimSpace(out) != out || strings.Contains(out, "  ") && !popularControlSpaced(s) {
			t.Fatalf("popularPlain(%q, %d) = %q", s, limit, out)
		}
	})
}

// A table of hostile bodies a fuzzer is slow to find.
func TestBnewHostileBodiesNeverPanicOrLeak(t *testing.T) {
	deep := strings.Repeat("[", 20000) + strings.Repeat("]", 20000)
	nested := strings.Repeat(`{"a":`, 5000) + `1` + strings.Repeat("}", 5000)
	hugeRows := `{"rows":[` + strings.Repeat(`{"id":"np_a","title":"t","items":[]},`, 20000) + `{"id":"np_b","title":"t","items":[{"tmdb_id":"1","kind":"movie","name":"N"}]}]}`
	manyTiles := `{"tiles":[` + strings.Repeat(`{"kind":"movie","genre":1,"name":"Same","backdrop":"/api/v1/artwork/a.jpg"},`, 5000) + `{}]}`
	for name, body := range map[string]string{
		"deep arrays": deep, "deep objects": nested, "twenty thousand empty rows": hugeRows, "five thousand same-name tiles": manyTiles,
		"invalid utf-8":      "{\"name\":\"\xff\xfe\",\"items\":[{\"tmdb_id\":\"1\",\"kind\":\"movie\",\"name\":\"a\xc3\"}]}",
		"nul in strings":     `{"name":"a\u0000b","items":[{"tmdb_id":"1","kind":"movie","name":"\u0000"}]}`,
		"lone surrogates":    `{"name":"\ud800","items":[{"tmdb_id":"1","kind":"movie","name":"\udc00x"}]}`,
		"huge numbers":       `{"tiles":[{"kind":"movie","genre":1e999,"name":"A","backdrop":"/api/v1/artwork/a.jpg"},{"kind":"movie","genre":123456789012345678901234567890,"name":"B"}],"rows":[]}`,
		"negative zero":      `{"tiles":[{"kind":"movie","genre":-0,"name":"A","backdrop":"/api/v1/artwork/a.jpg"}],"rows":[]}`,
		"duplicate keys":     `{"name":"A","name":"B","items":[],"items":[{"tmdb_id":"1","kind":"movie","name":"Z"}]}`,
		"private everywhere": `{"building":false,"hero":[{"tmdb_id":"1","kind":"movie","name":"http://a.test","streaming":{"rank":1,"name":"a@b.test"}}],"rows":[{"id":"np_a","title":"token=abc","items":[{"tmdb_id":"1","kind":"movie","name":"ok","overview":"bearer xyz","genres":["10.0.0.1"],"fresh":{"kind":"coming","text":"www.x.test"}}]}]}`,
		"unicode ids":        `{"rows":[{"id":"np_٣","title":"t","items":[{"tmdb_id":"٣","kind":"movie","name":"N"}]},{"id":"np_ok","title":"t","items":[{"tmdb_id":"1","kind":"movie","name":"N"}]}]}`,
		"empty object tiles": `{"tiles":[{},{},{}],"sections":[{},{"id":"genres"}],"rows":[{}],"items":[{}],"head":[{}]}`,
	} {
		v, err := Decode([]byte(body))
		if err != nil {
			continue // refused at the boundary: nothing reaches a builder
		}
		for sel := uint8(0); sel < 3; sel++ {
			bnewExercise(t, v, sel, sel)
		}
		_ = name
	}
}

func TestBnewFixturesLeakNothingUpstreamOnlyKnows(t *testing.T) {
	for _, name := range []string{"browse/category", "browse/genre", "new/page0", "new/page1"} {
		raw, err := os.ReadFile(filepath.Join("testdata", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		v := bnewDecode(t, string(raw))
		for _, sel := range []uint8{0, 1, 2} {
			kind := bnewKinds[sel]
			var bodies [][]byte
			if _, b, err := Browse(kind, "cozy", "", bnewServe(v)); err == nil {
				bodies = append(bodies, b)
			}
			if _, b, err := Browse(kind, "", "28", bnewServe(v)); err == nil {
				bodies = append(bodies, b)
			}
			if _, b, err := NewPopular(kind, bnewServe(v)); err == nil {
				bodies = append(bodies, b)
			}
			if _, b, err := NewPopularRows(kind, 1, bnewServe(v)); err == nil {
				bodies = append(bodies, b)
			}
			for _, b := range bodies {
				for _, leak := range []string{"SENTINEL", "trailer_key", "title_id", "https://", "http://", "image.tmdb.org", "api/v1", "following", "services_set", "\"rail\""} {
					if strings.Contains(string(b), leak) {
						t.Errorf("%s as %s leaks %q: %.300s", name, kind, leak, b)
					}
				}
			}
		}
	}
	// And the allowlist walk holds over the real fixtures served as every part.
	for _, name := range []string{"browse/category", "browse/genre", "browse/index", "browse/section", "new/page0", "new/page1"} {
		raw, _ := os.ReadFile(filepath.Join("testdata", name+".json"))
		bnewExercise(t, bnewDecode(t, string(raw)), 0, 0)
	}
	_ = json.Valid
}
