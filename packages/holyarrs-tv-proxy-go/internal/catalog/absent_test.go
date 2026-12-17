package catalog

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/views"
)

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05Z") }

// fixture reads a views test fixture (read only) and lets the test change its top-level fields.
func fixture(t testing.TB, rel string, set map[string]any) string {
	t.Helper()
	b, err := os.ReadFile("../views/testdata/" + rel)
	if err != nil {
		t.Fatal(err)
	}
	if set == nil {
		return string(b)
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	for k, x := range set {
		v[k] = x
	}
	out, _ := json.Marshal(v)
	return string(out)
}

// C3: Absent evicts the stale copy, so no stale serve follows; 404 and 400 are both "no such thing".
func TestAbsentEvictsOlderCopy(t *testing.T) {
	for _, status := range []int{404, 400} {
		r := newRig(t)
		r.up.set(catPath, reply{status: 200, body: catBody("Action")})
		r.wantSource(catTarget, "live", "Action")
		r.clk.Advance(121 * time.Second)
		r.up.set(catPath, reply{status: status})
		a := r.wantStatus(catTarget, 404)
		if a.Errors[404].Code != "not_found" {
			t.Fatalf("table %v", a.Errors)
		}
		if !r.log.has("INFO upstream " + catLabel + ": not_found") {
			t.Fatalf("logs %q", r.log.all())
		}
		if r.cat.parts[partBrowse].cache.Has(catLabel) {
			t.Fatalf("%d: Absent kept the older copy", status)
		}
		r.up.set(catPath, reply{status: 502})
		r.wantStatus(catTarget, 503)
	}
}

// An Absent answer is never cached: the next request asks again.
func TestAbsentNotCached(t *testing.T) {
	r := newRig(t)
	r.up.set(catPath, reply{status: 404})
	r.wantStatus(catTarget, 404)
	r.wantStatus(catTarget, 404)
	if n := r.up.count(catPath); n != 2 {
		t.Fatalf("calls = %d, want 2", n)
	}
}

// C4: an Unkept value (a building New & Popular page) is answered, not cached, does not evict the
// older copy, and its Fetched is the injected Wall at load time.
func TestUnkeptKeepsOlderCopyAndStampsWall(t *testing.T) {
	r := newRig(t)
	spec := views.PopularSpec("all", 0)
	r.up.set(spec.Path, reply{status: 200, body: fixture(t, "new/page0.json", nil)})
	a := r.wantStatus("/tv/v2/new?type=all", 200)
	if a.NoStore {
		t.Fatal("kept page marked no-store")
	}
	r.clk.Advance(121 * time.Second)
	r.up.set(spec.Path, reply{status: 200, body: fixture(t, "new/page0.json", map[string]any{"building": true})})
	a = r.wantStatus("/tv/v2/new?type=all", 200)
	v := decodeBody(t, a.Body)
	if !a.NoStore || v["building"] != true || v["source"] != "partial" || v["generated_at"] != stamp(r.clk.Wall()) {
		t.Fatalf("pending answer: nostore=%v building=%v source=%v at=%v", a.NoStore, v["building"], v["source"], v["generated_at"])
	}
	if !r.cat.parts[partBrowse].cache.Has(spec.Name) {
		t.Fatal("Unkept evicted the older copy")
	}
	r.wantStatus("/tv/v2/new?type=all", 200)
	if n := r.up.count(spec.Path); n != 3 {
		t.Fatalf("calls = %d, want 3 (pending is never cached)", n)
	}
}

// A section still being built: building set, the older tiles copy kept, not cached.
func TestSectionBuildingPropagates(t *testing.T) {
	r := newRig(t)
	idx, sec := views.IndexSpec("movies"), views.SectionSpec("movies", "moods")
	r.up.set(idx.Path, reply{status: 200, body: fixture(t, "browse/index.json", nil)})
	r.up.set(sec.Path, reply{status: 200, body: fixture(t, "browse/section.json", map[string]any{"section": "moods"})})
	target := "/tv/v2/browse/section?type=movies&section=moods"
	r.wantStatus(target, 200)
	r.clk.Advance(121 * time.Second)
	r.up.set(sec.Path, reply{status: 200, body: `{"building":true,"tiles":[]}`})
	a := r.wantStatus(target, 200)
	if v := decodeBody(t, a.Body); v["building"] != true {
		t.Fatalf("building = %v", v["building"])
	}
	if !r.cat.parts[partBrowse].cache.Has(sec.Name) {
		t.Fatal("Building evicted the older copy")
	}
	r.wantStatus(target, 200)
	if n := r.up.count(sec.Path); n != 3 {
		t.Fatalf("section calls = %d, want 3", n)
	}
}

// A missing section (404) is a 404; a missing index is an outage (503), as in Python.
func TestSectionAbsent(t *testing.T) {
	r := newRig(t)
	idx, sec := views.IndexSpec("movies"), views.SectionSpec("movies", "moods")
	r.up.set(idx.Path, reply{status: 200, body: fixture(t, "browse/index.json", nil)})
	r.up.set(sec.Path, reply{status: 404})
	r.wantStatus("/tv/v2/browse/section?type=movies&section=moods", 404)
	r.up.set(idx.Path, reply{status: 404})
	r.clk.Advance(121 * time.Second)
	r.wantStatus("/tv/v2/browse/section?type=movies&section=moods", 503)
}
