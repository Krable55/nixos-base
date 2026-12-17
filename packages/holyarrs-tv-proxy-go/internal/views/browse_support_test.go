package views

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Every test-only helper of the browse, sections and new/popular views starts with bnew.

var bnewBase = time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)

func bnewDecode(t testing.TB, body string) any {
	t.Helper()
	v, err := Decode([]byte(body))
	if err != nil {
		t.Fatalf("decode %q: %v", body, err)
	}
	return v
}

func bnewFixture(t testing.TB, dir, name string) any {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", dir, name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return bnewDecode(t, string(body))
}

// bnewFake is a Loader over decoded upstream bodies by path. A path in missing answers as HolyArrs'
// 404 does (Absent); one that is in neither is a hole. An unkept parse (Building, Pending) is
// passed on as the loader would, stamped with now.
type bnewFake struct {
	raws    map[string]any
	fetched map[string]time.Time
	stale   map[string]bool
	missing map[string]bool
	now     time.Time
	calls   [][]string
}

func bnewNewFake(raws map[string]any) *bnewFake {
	return &bnewFake{raws: raws, fetched: map[string]time.Time{}, stale: map[string]bool{}, missing: map[string]bool{}, now: bnewBase}
}

func (f *bnewFake) load(specs []Spec) map[string]Part {
	var names []string
	out := map[string]Part{}
	for _, s := range specs {
		names = append(names, s.Name)
		if f.missing[s.Path] {
			out[s.Name] = Part{Fetched: f.now, Value: Absent{}}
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
		if _, unkept := value.(Unkept); unkept {
			out[s.Name] = Part{Fetched: f.now, Value: value}
			continue
		}
		at, ok := f.fetched[s.Path]
		if !ok {
			at = bnewBase
		}
		out[s.Name] = Part{Fetched: at, Value: value, Stale: f.stale[s.Path]}
	}
	f.calls = append(f.calls, names)
	return out
}

// bnewOnly is a Loader that serves one raw body for every spec path asked.
func bnewOnly(t testing.TB, path, body string) *bnewFake {
	t.Helper()
	return bnewNewFake(map[string]any{path: bnewDecode(t, body)})
}

func bnewItoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// bnewItems are n usable ItemViews (as raw JSON text) with distinct ids from first.
func bnewItems(first, n int, kind string) []any {
	out := make([]any, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, map[string]any{"tmdb_id": bnewItoa(first + i), "kind": kind, "name": "Title " + bnewItoa(first+i)})
	}
	return out
}

func bnewJSON(t testing.TB, v any) any {
	t.Helper()
	body, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return bnewDecode(t, string(body))
}
