package views

import (
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

// salt adds an unknown field and a sentinel in every object, and replaces the known
// non-public ones: whatever the proxy copies, it must copy by name.
func salt(v any) {
	switch v := v.(type) {
	case map[string]any:
		for k, child := range v {
			salt(child)
			_ = k
		}
		v["zz_secret"] = "SENTINEL-SECRET"
		v["apikey"] = "SENTINEL-KEY"
		v["url"] = "https://secret.example/SENTINEL-URL"
		if _, ok := v["trailer_key"]; ok {
			v["trailer_key"] = "SENTINEL-TRAILER"
		}
		if _, ok := v["seeds"]; ok {
			v["seeds"] = "SENTINEL-SEEDS"
		}
		if _, ok := v["owned_on"]; ok {
			v["owned_on"] = []any{"SENTINEL-SERVER"}
		}
		if _, ok := v["ask"]; ok {
			v["ask"] = map[string]any{"state": "asked", "user": "SENTINEL-USER", "requested_by": "SENTINEL-WHO"}
		}
		if _, ok := v["key"]; ok {
			v["key"] = "SENTINEL-SERVICE-KEY"
		}
		if _, ok := v["fetched_at"]; ok {
			v["fetched_at"] = "SENTINEL-FETCHED"
		}
		if _, ok := v["from"]; ok {
			v["from"] = "SENTINEL-FROM"
		}
		if _, ok := v["genre_name"]; ok {
			v["genre_name"] = "SENTINEL-GENRE"
		}
		if _, ok := v["title_layer"]; ok {
			v["title_layer"] = "SENTINEL-LAYER"
		}
		if _, ok := v["region"]; ok {
			v["region"] = "SENTINEL-REGION"
		}
	case []any:
		for _, child := range v {
			salt(child)
		}
	}
}

func TestOnlyAllowlistedFieldsReachTheResponses(t *testing.T) {
	for _, kind := range []string{"all", "shows"} {
		f := fixtureFake(t, kind)
		for _, raw := range f.raws {
			salt(raw)
		}
		page, _ := f.raws[path("tail", kind, 0)], 0
		_ = page
		home, body, err := Home(kind, f.load)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(body), "SENTINEL") || strings.Contains(string(body), "secret.example") {
			t.Errorf("home %s leaks: %s", kind, body)
		}
		if len(home.Rows) == 0 {
			t.Fatal("no rows")
		}
		for n := 1; n <= 2; n++ {
			_, body, err := Page(kind, n, f.load)
			if err != nil {
				continue
			}
			if strings.Contains(string(body), "SENTINEL") {
				t.Errorf("page %d leaks: %s", n, body)
			}
		}
	}
}

func TestPrivateTextInServiceNameAndCreditNeverReachesTheTV(t *testing.T) {
	for _, private := range []string{"http://192.168.1.5/x", "name@host", "Bearer abc", "api/v1/key", "localhost", "10.1.2.3", "key=abc123",
		"hak_" + strings.Repeat("a", 10), strings.Repeat("a1", 25), "www.example.com", "db.local", "host.example/path"} {
		f := fixtureFake(t, "shows")
		top := f.raws[path("top", "shows", 0)].(map[string]any)
		top["attribution"] = private
		top["services"].([]any)[0].(map[string]any)["name"] = private
		_, body, err := Home("shows", f.load)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(body), private) {
			t.Errorf("home leaks %q", private)
		}
	}
}

var (
	idSyntax    = regexp.MustCompile(`^[a-z0-9][a-z0-9_:-]{0,63}$`)
	titleSyntax = regexp.MustCompile(`^(movie|show):[1-9][0-9]{0,17}$`)
	artSyntax   = regexp.MustCompile(`^/img/(t/(w92|w154|w185|w300|w342|w500|w780|w1280|h632|original)/[A-Za-z0-9_-]{1,75}\.(jpg|png|webp)|c/[A-Za-z0-9_.-]+)$`)
)

// checkInvariants fails the test if a response breaks the contract's shapes and caps.
func checkInvariants(t testing.TB, titles Titles, hero []Ref, rows []Row, strip []StripTile) {
	t.Helper()
	listed := map[string]bool{}
	note := func(r Ref) {
		listed[r.ID] = true
		if !titleSyntax.MatchString(r.ID) {
			t.Errorf("bad title id %q", r.ID)
		}
		if _, ok := titles[r.ID]; !ok {
			t.Errorf("title %s listed but not in titles", r.ID)
		}
		if r.Rank < 0 || r.Rank > RankedCap {
			t.Errorf("rank %d", r.Rank)
		}
	}
	for _, h := range hero {
		note(h)
	}
	if hero != nil && len(hero) > HeroCap {
		t.Errorf("hero = %d", len(hero))
	}
	for _, r := range rows {
		if !idSyntax.MatchString(r.ID) {
			t.Errorf("bad row id %q", r.ID)
		}
		if len(r.Items) > ItemCap || len(r.Items) == 0 {
			t.Errorf("row %s has %d items", r.ID, len(r.Items))
		}
		if r.Heading == "" || !utf8.ValidString(r.Heading) || r.Layout == "" {
			t.Errorf("row %s heading %q layout %q", r.ID, r.Heading, r.Layout)
		}
		for _, it := range r.Items {
			note(it)
		}
	}
	if len(strip) > StripCap {
		t.Errorf("strip = %d", len(strip))
	}
	ids := map[string]bool{}
	for _, tile := range strip {
		if !idSyntax.MatchString(tile.ID) || ids[tile.ID] || tile.Label == "" {
			t.Errorf("bad strip tile %#v", tile)
		}
		ids[tile.ID] = true
		if tile.Art != "" && !artSyntax.MatchString(tile.Art) {
			t.Errorf("tile art %q", tile.Art)
		}
	}
	for id, title := range titles {
		if !listed[id] {
			t.Errorf("title %s kept but not listed", id)
		}
		if title.Title == "" || !utf8.ValidString(title.Title) || !utf8.ValidString(title.Summary) || len(title.Genres) > 3 {
			t.Errorf("title %s = %#v", id, title)
		}
		if title.Kind != "movie" && title.Kind != "show" || !strings.HasPrefix(id, title.Kind+":") {
			t.Errorf("title %s kind %q", id, title.Kind)
		}
		if (title.ArtHasTitle != nil) != (title.CardArt != "") {
			t.Errorf("title %s art_has_title/card_art mismatch", id)
		}
		for _, p := range []string{title.Poster, title.Backdrop, title.CardArt, title.CardLogo} {
			if p != "" && !artSyntax.MatchString(p) {
				t.Errorf("title %s art %q", id, p)
			}
		}
	}
}
