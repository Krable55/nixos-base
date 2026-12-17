package views

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Parsers and views must never panic and must keep the contract's shapes, whatever the upstream sends.
func FuzzParsers(f *testing.F) {
	for _, name := range []string{"head", "tail", "strip", "service-top", "home.v1.fixture"} {
		body, err := os.ReadFile(filepath.Join("testdata", "home", name+".json"))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(body)
	}
	for _, seed := range []string{`null`, `[]`, `{}`, `{"head":[{"id":"a","type":"x","title":"t","items":[{"tmdb_id":"1","kind":"movie","name":"n"}]}]}`,
		`{"services":[{"service":1e400,"name":"n"}]}`, `{"tiles":[{"name":"n","genre":99999999999999999999}]}`, `[[[[[[[[[[]]]]]]]]]]`,
		`{"head":[],"tail_rows":-0,"hero":[{"tmdb_id":"1","kind":"show","name":"\u0000\ud800x","genres":[null,{}]}]}`} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		v, err := Decode(data)
		if err != nil {
			return
		}
		ParseHead(v)
		ParseTail(v)
		ParseStrip("all", v)
		ParseTop(v)
		ParseRows(v)
		ParseEntries(v)
		ParseV1Items(v)
		summary(v)
		if obj, ok := v.(map[string]any); ok {
			ParseTitle(obj)
			tileTarget("all", obj)
			picture(obj)
		}
		artwork(v)
		asInt(v)
	})
}

// FuzzViews feeds four arbitrary bodies as head, tail 0..2 (the same tail), strip and top.
func FuzzViews(f *testing.F) {
	seed := func(name string) []byte {
		body, err := os.ReadFile(filepath.Join("testdata", "home", name+".json"))
		if err != nil {
			f.Fatal(err)
		}
		return body
	}
	f.Add(seed("head"), seed("tail"), seed("strip"), seed("service-top"))
	f.Add([]byte(`{"head":[]}`), []byte(`{"rows":[]}`), []byte(`{"tiles":[]}`), []byte(`{"services":[]}`))
	f.Fuzz(func(t *testing.T, head, tail, strip, top []byte) {
		fk := &fake{raws: map[string]any{}, fetched: map[string]time.Time{}, stale: map[string]bool{}}
		for p, body := range map[string][]byte{path("head", "all", 0): head, path("tail", "all", 0): tail, path("tail", "all", 1): tail,
			path("tail", "all", 2): tail, path("strip", "all", 0): strip, path("top", "all", 0): top} {
			if v, err := Decode(body); err == nil {
				fk.raws[p] = v
			}
		}
		if home, body, err := Home("all", fk.load); err == nil {
			checkInvariants(t, home.Titles, home.Hero, home.Rows, home.Strip)
			if len(body) > HomeBytes && !fitsOnlyAsOneItem(home.Rows) {
				t.Errorf("home body %d bytes", len(body))
			}
		}
		for n := 1; n <= LastPage; n++ {
			if page, body, err := Page("all", n, fk.load); err == nil {
				checkInvariants(t, page.Titles, nil, page.Rows, nil)
				if len(body) > PageBytes && !fitsOnlyAsOneItem(page.Rows) {
					t.Errorf("page body %d bytes", len(body))
				}
			}
		}
	})
}

// fitsOnlyAsOneItem: a row always keeps one item, so a body over the cap is allowed only then.
func fitsOnlyAsOneItem(rows []Row) bool {
	for _, r := range rows {
		if len(r.Items) != 1 {
			return false
		}
	}
	return true
}
