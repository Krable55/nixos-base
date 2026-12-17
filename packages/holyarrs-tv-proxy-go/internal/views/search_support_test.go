package views

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

var srchKey = []byte("0123456789abcdef0123456789abcdef")

func srchLabel() SearchLabeler { return NewSearchLabeler(srchKey) }

func srchNames(specs []Spec) []string {
	var out []string
	for _, s := range specs {
		out = append(out, s.Name)
	}
	return out
}

func srchPaths(specs []Spec) []string {
	var out []string
	for _, s := range specs {
		out = append(out, s.Path)
	}
	return out
}

// srchDecode is an upstream body as Decode reads it.
func srchDecode(t testing.TB, body string) any {
	t.Helper()
	v, err := Decode([]byte(body))
	if err != nil {
		t.Fatalf("decode %q: %v", body, err)
	}
	return v
}

// srchSpec is the spec of the group ("movie", "show") of an all search.
func srchSpec(t testing.TB, group string) Spec {
	t.Helper()
	_, specs, err := SearchSpecs("all", "dune", srchLabel())
	if err != nil {
		t.Fatal(err)
	}
	for i, g := range []string{"movie", "show"} {
		if g == group {
			return specs[i]
		}
	}
	t.Fatalf("no group %q", group)
	return Spec{}
}

// srchParse runs the group's parser over a body: nil for an unusable one, else its entries.
func srchParse(t testing.TB, group, body string) *SearchResult {
	t.Helper()
	got := srchSpec(t, group).Parse(srchDecode(t, body))
	if got == nil {
		return nil
	}
	r, ok := got.(*SearchResult)
	if !ok {
		t.Fatalf("parser made %T, want *SearchResult", got)
	}
	return r
}

func srchIDs(r *SearchResult) []string {
	out := []string{}
	for _, e := range r.Entries {
		out = append(out, e.ID)
	}
	return out
}

func srchSameTitle(a, b Title) bool { return reflect.DeepEqual(a, b) }

func srchItoa(n int) string { return strconv.Itoa(n) }

func srchEntry(kind string, number int, name string) Entry {
	return Entry{ID: kind + ":" + srchItoa(number), Title: Title{Title: name, Kind: kind}}
}

func srchEntryIDs(entries []Entry) []string {
	out := []string{}
	for _, e := range entries {
		out = append(out, e.ID)
	}
	return out
}

// srchFake is a Loader over decoded upstream bodies by path, with fetched times and stale paths. A path with
// no body is a hole.
type srchFake struct {
	raws    map[string]any
	fetched map[string]time.Time
	stale   map[string]bool
	calls   [][]string
	paths   [][]string
}

var srchBase = time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)

func srchNewFake(t testing.TB, bodies map[string]string) *srchFake {
	f := &srchFake{raws: map[string]any{}, fetched: map[string]time.Time{}, stale: map[string]bool{}}
	for path, body := range bodies {
		f.raws[path] = srchDecode(t, body)
	}
	return f
}

func (f *srchFake) load(specs []Spec) map[string]Part {
	f.calls = append(f.calls, srchNames(specs))
	f.paths = append(f.paths, srchPaths(specs))
	out := map[string]Part{}
	for _, s := range specs {
		raw, ok := f.raws[s.Path]
		if !ok {
			continue
		}
		value := s.Parse(raw)
		if value == nil {
			continue
		}
		fetched, ok := f.fetched[s.Path]
		if !ok {
			fetched = srchBase
		}
		out[s.Name] = Part{Fetched: fetched, Value: value, Stale: f.stale[s.Path]}
	}
	return out
}

// srchLookup is a lookup answer of n titles named "<prefix> <i>", ids first..first+n-1.
func srchLookup(key, prefix string, first, n int) string {
	var b strings.Builder
	b.WriteString(`{"` + key + `":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"name":"%s %d","overview":"About %s %d.","year":2020,"ids":{"tmdb":%d}}`, prefix, i+1, prefix, i+1, first+i)
	}
	b.WriteString(`]}`)
	return b.String()
}

const (
	srchMoviePath = "/api/v1/titles/lookup?term=dune"
	srchShowPath  = "/api/v1/shows/lookup?term=dune"
)

// srchEncoded is the response as Go encodes it, decoded generically.
func srchObject(t testing.TB, body []byte) map[string]any {
	t.Helper()
	v := srchDecode(t, string(body))
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("body is %T: %s", v, body)
	}
	return m
}

// srchPeopleParse runs the people parser over a body: nil for an unusable one.
func srchPeopleParse(t testing.TB, body string) *PeopleResult {
	t.Helper()
	_, spec, err := PeopleSearchSpec("dune", srchLabel())
	if err != nil {
		t.Fatal(err)
	}
	got := spec.Parse(srchDecode(t, body))
	if got == nil {
		return nil
	}
	r, ok := got.(*PeopleResult)
	if !ok {
		t.Fatalf("parser made %T, want *PeopleResult", got)
	}
	return r
}

func srchPersonIDs(r *PeopleResult) []string {
	out := []string{}
	for _, e := range r.Entries {
		out = append(out, e.ID)
	}
	return out
}

// json_ is s as a JSON string literal.
func srchJSON(s string) ([]byte, error) { return json.Marshal(s) }
