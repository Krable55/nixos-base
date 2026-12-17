package views

import (
	"encoding/json"
	"testing"
	"time"
)

// srchFuzzSeeds are bodies the fuzzers start from: the ones the unit tests use.
func srchFuzzSeeds(f *testing.F) {
	for _, s := range []string{srchLookup("movies", "Movie", 1, 3), srchLookup("shows", "Show", 9, 2), srchPeopleBody(3), `{"movies":null}`, `{"people":[{"id":"1","name":"x"}]}`,
		`{"movies":[{"name":"A","ids":{"tmdb":"7"},"hidden":true,"title_id":"x","ask":{"state":"asked"}}]}`, `[]`, `{`, ``, `null`, `{"movies":[null,1,"a",[],{}]}`,
		`{"movies":[{"name":"\u0000x","overview":"<b>","ids":{"tmdb":1e3},"genres":[1,"a",null],"poster":"https://image.tmdb.org/t/p/w185/a.jpg"}]}`} {
		f.Add(s, "dune")
	}
}

// FuzzSearchBuilders must never panic, whatever the upstream bodies and the term, and its answers keep their invariants.
func FuzzSearchBuilders(f *testing.F) {
	srchFuzzSeeds(f)
	f.Fuzz(func(t *testing.T, body, raw string) {
		upstream, err := Decode([]byte(body))
		if err != nil {
			return
		}
		label := srchLabel()
		for _, kind := range []string{"all", "movies", "shows"} {
			_, specs, err := SearchSpecs(kind, raw, label)
			if err != nil {
				continue
			}
			load := func(wanted []Spec) map[string]Part {
				out := map[string]Part{}
				for _, s := range wanted {
					if v := s.Parse(upstream); v != nil {
						out[s.Name] = Part{Fetched: time.Unix(1768478400, 0), Value: v}
					}
				}
				return out
			}
			resp, out, err := Search(kind, raw, label, load)
			if err != nil {
				if resp != nil || out != nil || len(specs) == 0 {
					t.Fatalf("error with a value: %v", err)
				}
				continue
			}
			if !json.Valid(out) || len(out) > SearchBytes && len(resp.Rows) > 0 && len(resp.Rows[0].Items) > 1 {
				t.Fatalf("bad answer (%d bytes): %.200s", len(out), out)
			}
			srchCheckAnswer(t, "fuzz", kind, out)
		}
		_, spec, err := PeopleSearchSpec(raw, label)
		if err == nil {
			if v := spec.Parse(upstream); v != nil {
				load := func([]Spec) map[string]Part { return map[string]Part{spec.Name: {Fetched: time.Unix(0, 0), Value: v}} }
				if _, out, err := PeopleSearch(raw, label, load); err != nil || !json.Valid(out) || len(out) >= SearchBytes {
					t.Fatalf("people: %v %d", err, len(out))
				} else {
					srchCheckAnswer(t, "fuzz", "people", out)
				}
			}
		}
		if v := PeopleLibrarySpec().Parse(upstream); v != nil {
			load := func([]Spec) map[string]Part {
				return map[string]Part{"search people library": {Fetched: time.Unix(0, 0), Value: v}}
			}
			if _, out, err := PeopleLibrary(load); err != nil || !json.Valid(out) {
				t.Fatalf("library: %v", err)
			} else {
				srchCheckAnswer(t, "fuzz", "people", out)
			}
		}
	})
}

// FuzzSearchTop must never panic and keeps the ranking's own bounds: at most SearchTopCap, no entry twice.
func FuzzSearchTop(f *testing.F) {
	f.Add("dune", "Dune", "dune", "x")
	f.Add("", "", "", "")
	f.Add("Σ", "ΑΣ", "ας", "\x1c")
	f.Fuzz(func(t *testing.T, term, a, b, c string) {
		movies := []Entry{{ID: "movie:1", Title: Title{Title: a}}, {ID: "movie:2", Title: Title{Title: b}}}
		shows := []Entry{{ID: "show:1", Title: Title{Title: c}}, {ID: "show:2", Title: Title{Title: a}}}
		got := searchTop(term, movies, shows)
		seen := map[string]bool{}
		for _, e := range got {
			if seen[e.ID] {
				t.Fatalf("%s twice", e.ID)
			}
			seen[e.ID] = true
		}
		if len(got) > SearchTopCap || len(got) != 4 {
			t.Fatalf("%d entries", len(got))
		}
	})
}
