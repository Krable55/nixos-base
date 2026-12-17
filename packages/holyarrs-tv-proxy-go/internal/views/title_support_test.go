package views

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"testing"
	"time"
)

// ttlRaw is an upstream body as Decode reads it.
func ttlRaw(t testing.TB, body string) any {
	t.Helper()
	v, err := Decode([]byte(body))
	if err != nil {
		t.Fatalf("decode %q: %v", body, err)
	}
	return v
}

// ttlFixture is the live-shape upstream body testdata/title/<name>.json.
func ttlFixture(t testing.TB, name string) any {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", "title", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return ttlRaw(t, string(body))
}

// ttlObject is a fixture as a map, for a test to change.
func ttlObject(t testing.TB, name string, change ...func(map[string]any)) map[string]any {
	t.Helper()
	m, ok := ttlFixture(t, name).(map[string]any)
	if !ok {
		t.Fatalf("fixture %s is not an object", name)
	}
	for _, c := range change {
		c(m)
	}
	return m
}

func ttlJSON(t testing.TB, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const ttlTMDB = "https://image.tmdb.org/t/p/"

// ttlMain parses a title page body as the main Spec of kind and ident does.
func ttlMain(t testing.TB, kind, ident string, raw any) any {
	t.Helper()
	spec, err := TitleMainSpec(kind, ident, ttlLabel())
	if err != nil {
		t.Fatal(err)
	}
	if spec.Parse == nil {
		t.Fatal("the main spec has no parser")
	}
	return spec.Parse(raw)
}

// ttlPage is the parsed page, or fails the test if the parse is not a usable page.
func ttlPage(t testing.TB, kind, ident string, raw any) *titleMain {
	t.Helper()
	got := ttlMain(t, kind, ident, raw)
	page, ok := got.(*titleMain)
	if !ok || page == nil {
		t.Fatalf("parse of %s:%s made %T (%v), want a page", kind, ident, got, got)
	}
	return page
}

// ttlFake is a Loader over decoded upstream bodies by path, with fetched times and stale paths. A path
// with no body is a hole; a path in missing is HolyArrs' 404, which the loader makes an Absent part
// for the paths TitleFinal names, and a hole for the others.
type ttlFake struct {
	raws    map[string]any
	fetched map[string]time.Time
	stale   map[string]bool
	missing map[string]bool
	calls   [][]string
	paths   [][]string
}

var ttlBase = time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)

func ttlNewFake(raws map[string]any) *ttlFake {
	return &ttlFake{raws: raws, fetched: map[string]time.Time{}, stale: map[string]bool{}, missing: map[string]bool{}}
}

func (f *ttlFake) load(specs []Spec) map[string]Part {
	var names, paths []string
	out := map[string]Part{}
	for _, s := range specs {
		names, paths = append(names, s.Name), append(paths, s.Path)
		fetched, ok := f.fetched[s.Path]
		if !ok {
			fetched = ttlBase
		}
		if f.missing[s.Path] {
			if TitleFinal(s.Path) {
				out[s.Name] = Part{Fetched: fetched, Value: Absent{}}
			}
			continue
		}
		raw, ok := f.raws[s.Path]
		if !ok {
			continue
		}
		value := s.Parse(raw)
		if value == nil {
			continue
		}
		out[s.Name] = Part{Fetched: fetched, Value: value, Stale: f.stale[s.Path]}
	}
	f.calls, f.paths = append(f.calls, names), append(f.paths, paths)
	return out
}

const (
	ttlMoviePath = "/api/v1/metadata/movie/501?region=US"
	ttlShowPath  = "/api/v1/metadata/show/601?region=US"
	ttlSeasonURL = "/api/v1/metadata/show/601/seasons/1"
	ttlFilesURL  = "/api/v1/titles/72/episodes?season=1&files=1"
)

// ttlRoutes are the upstream bodies of the Python tests' fake HolyArrs, by path, for movie:501 and show:601.
func ttlRoutes(t testing.TB) map[string]any {
	t.Helper()
	routes := map[string]any{ttlMoviePath: ttlFixture(t, "movie"), ttlShowPath: ttlFixture(t, "show"),
		"/api/v1/titles/71": ttlFixture(t, "library_movie"), "/api/v1/titles/72": ttlFixture(t, "library_show"),
		ttlFilesURL: ttlFixture(t, "episodes"), ttlSeasonURL: ttlFixture(t, "season")}
	for _, c := range []struct {
		kind, ident string
		lead        int
	}{{"movie", "501", 1}, {"show", "601", 4}} {
		routes["/api/v1/extras/"+c.kind+"/"+c.ident] = ttlFixture(t, "extras")
		routes["/api/v1/metadata/"+c.kind+"/"+c.ident+"/more-from"] = ttlFixture(t, "more_from")
		routes["/api/v1/metadata/"+c.kind+"/"+c.ident+"/reviews"] = ttlFixture(t, "reviews")
		routes["/api/v1/people/"+strconv.Itoa(c.lead)+"?role=actor&sort=popular&page_size=24&page=1"] = ttlFixture(t, "people")
	}
	return routes
}

// ttlBody is an encoded answer decoded generically.
func ttlBody(t testing.TB, body []byte) map[string]any {
	t.Helper()
	v := ttlRaw(t, string(body))
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("body is %T: %s", v, body)
	}
	return m
}

// ttlAt reads a value out of decoded JSON by a path of keys and indexes; nil if it is not there.
func ttlAt(v any, path ...any) any {
	for _, p := range path {
		switch p := p.(type) {
		case string:
			m, ok := v.(map[string]any)
			if !ok {
				return nil
			}
			v = m[p]
		case int:
			l, ok := v.([]any)
			if !ok || p >= len(l) {
				return nil
			}
			v = l[p]
		}
	}
	return v
}

func ttlKeys(m map[string]any) []string {
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
