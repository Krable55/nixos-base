package views

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func v1item(id int, extra string) string {
	return fmt.Sprintf(`{"tmdb_id":"%d","kind":"movie","name":"Movie %d"%s}`, id, id, extra)
}

func TestParseV1ItemsKeepsTheFirstTwentyDistinctUsableTitles(t *testing.T) {
	var list []string
	for n := 1; n <= 30; n++ {
		list = append(list, v1item(n, ""), v1item(n, `,"overview":"dup"`))
	}
	list = append([]string{`"x"`, `null`, `{"kind":"movie"}`}, list...)
	got, err := ParseV1Items(mustDecode(t, `{"items":[`+strings.Join(list, ",")+`]}`))
	if err != nil || len(got) != 20 || got[0].ID != "movie:1" || got[19].ID != "movie:20" || got[0].Summary != "" {
		t.Fatalf("got %d, %v", len(got), err)
	}
}

func TestParseV1ItemsFieldsAndRefusals(t *testing.T) {
	got, err := ParseV1Items(mustDecode(t, `{"items":[`+v1item(7, `,"year":2020,"overview":"`+strings.Repeat("o", 1100)+
		`","poster":"https://image.tmdb.org/t/p/w154/p.jpg","backdrop":"/api/v1/artwork/b.png","trailer_key":"K","genres":["Drama"]`)+`]}`))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"id":"movie:7","title":"Movie 7","summary":"` + strings.Repeat("o", 1000) + `","kind":"movie","year":2020,"poster":"/img/t/w154/p.jpg","backdrop":"/img/c/b.png"}`
	if encoded(t, got[0]) != want {
		t.Errorf("title = %s", encoded(t, got[0]))
	}
	if empty, err := ParseV1Items(mustDecode(t, `{"items":[]}`)); err != nil || len(empty) != 0 {
		t.Errorf("empty list = %v, %v", empty, err)
	}
	for _, bad := range []string{`null`, `[]`, `{}`, `{"items":null}`, `{"items":{}}`, `{"items":[{"kind":"movie"},"x"]}`, `"items"`} {
		if _, err := ParseV1Items(mustDecode(t, bad)); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s err = %v", bad, err)
		}
	}
}

func v1results(t *testing.T, trending, popular string) map[string]V1Result {
	parse := func(body string) []V1Title {
		items, err := ParseV1Items(mustDecode(t, body))
		if err != nil {
			t.Fatal(err)
		}
		return items
	}
	return map[string]V1Result{
		"trending": {Fetched: base, Items: parse(`{"items":[` + trending + `]}`)},
		"popular":  {Fetched: base.Add(-time.Minute), Items: parse(`{"items":[` + popular + `]}`)},
	}
}

func TestHomeV1(t *testing.T) {
	res := v1results(t, v1item(1, `,"backdrop":"https://image.tmdb.org/t/p/w1280/b.jpg"`)+","+v1item(2, ""), v1item(2, `,"overview":"later copy"`)+","+v1item(3, ""))
	home, body, err := HomeV1(res)
	if err != nil {
		t.Fatal(err)
	}
	if home.SchemaVersion != 1 || home.Source != "live" || home.GeneratedAt != "2026-01-15T11:59:00Z" || len(home.Rows) != 2 {
		t.Fatalf("home = %s", body)
	}
	if home.Rows[0].ID != "trending" || home.Rows[0].Heading != "Trending" || home.Rows[1].ID != "popular" || home.Rows[1].Heading != "Popular" {
		t.Errorf("rows = %s", body)
	}
	// A title seen twice is the first copy in both places.
	if home.Rows[1].Items[0].Summary != "" || home.Rows[1].Items[0].ID != "movie:2" {
		t.Errorf("duplicate = %s", encoded(t, home.Rows[1].Items[0]))
	}
	if home.Featured.ID != "movie:1" {
		t.Errorf("featured = %s", encoded(t, home.Featured))
	}
	if !strings.Contains(string(body), `"featured":{"id":"movie:1"`) {
		t.Errorf("body = %s", body)
	}
}

func TestHomeV1FeaturedIsTheFirstWithABackdropElseTheFirst(t *testing.T) {
	res := v1results(t, v1item(1, ""), v1item(2, `,"backdrop":"https://image.tmdb.org/t/p/w1280/b.jpg"`))
	if home, _, _ := HomeV1(res); home.Featured.ID != "movie:2" {
		t.Errorf("featured = %s", home.Featured.ID)
	}
	res = v1results(t, v1item(1, ""), v1item(2, ""))
	if home, _, _ := HomeV1(res); home.Featured.ID != "movie:1" {
		t.Errorf("featured = %s", home.Featured.ID)
	}
}

func TestHomeV1PartialStaleAndUnavailable(t *testing.T) {
	res := v1results(t, v1item(1, ""), v1item(2, ""))
	delete(res, "popular")
	if home, _, err := HomeV1(res); err != nil || home.Source != "partial" || len(home.Rows) != 1 || home.GeneratedAt != "2026-01-15T12:00:00Z" {
		t.Errorf("missing row = %v, %v", home, err)
	}
	res = v1results(t, v1item(1, ""), "")
	if home, _, err := HomeV1(res); err != nil || home.Source != "partial" || len(home.Rows) != 1 {
		t.Errorf("empty row = %v, %v", home, err)
	}
	res = v1results(t, v1item(1, ""), v1item(2, ""))
	p := res["popular"]
	p.Stale = true
	res["popular"] = p
	if home, _, _ := HomeV1(res); home.Source != "stale" {
		t.Errorf("stale = %q", home.Source)
	}
	// An empty row's staleness and age do not count: it is not shown.
	res = v1results(t, v1item(1, ""), "")
	p = res["popular"]
	p.Stale = true
	res["popular"] = p
	if home, _, _ := HomeV1(res); home.Source != "partial" || home.GeneratedAt != "2026-01-15T12:00:00Z" {
		t.Errorf("empty stale row = %q %q", home.Source, home.GeneratedAt)
	}
	if _, _, err := HomeV1(map[string]V1Result{}); !errors.Is(err, ErrUnavailable) {
		t.Errorf("no rows err = %v", err)
	}
}

func TestHomeV1MatchesTheStoredFixtureShape(t *testing.T) {
	fixtureHome := fixture(t, "home.v1.fixture").(map[string]any)
	if fixtureHome["schema_version"] != must("1") || fixtureHome["featured"] == nil || len(fixtureHome["rows"].([]any)) == 0 {
		t.Fatalf("fixture = %v", fixtureHome)
	}
	row := fixtureHome["rows"].([]any)[0].(map[string]any)
	for _, key := range []string{"id", "heading", "items"} {
		if _, ok := row[key]; !ok {
			t.Errorf("fixture row lacks %s", key)
		}
	}
}
