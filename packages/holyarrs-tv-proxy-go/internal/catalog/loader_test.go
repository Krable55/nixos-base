package catalog

import (
	"testing"
	"time"
)

const (
	catTarget = "/tv/v2/browse?type=movies&cat=action"
	catPath   = "/api/v1/explore/browse/category?type=movies&id=action"
	catLabel  = "browse cat movies action"
)

func catBody(name string) string {
	return `{"name":"` + name + `","items":[{"tmdb_id":"7","kind":"movie","name":"First","overview":"one"}]}`
}

func (r *rig) wantStatus(target string, status int) Answer {
	r.t.Helper()
	a := r.ask(target)
	if a.Status != status {
		r.t.Fatalf("%s: status %d, want %d (body %q)", target, a.Status, status, a.Body)
	}
	return a
}

func (r *rig) wantSource(target, source, name string) {
	r.t.Helper()
	a := r.wantStatus(target, 200)
	v := decodeBody(r.t, a.Body)
	if v["source"] != source {
		r.t.Fatalf("%s: source %v, want %s", target, v["source"], source)
	}
	if name != "" && v["name"] != name {
		r.t.Fatalf("%s: name %v, want %s", target, v["name"], name)
	}
}

func TestPartLoaderFreshThenCached(t *testing.T) {
	r := newRig(t)
	r.up.set(catPath, reply{status: 200, body: catBody("Action")})
	r.wantSource(catTarget, "live", "Action")
	r.clk.Advance(119 * time.Second)
	r.wantSource(catTarget, "live", "Action")
	if n := r.up.count(catPath); n != 1 {
		t.Fatalf("upstream calls = %d, want 1 (fresh hit)", n)
	}
	r.clk.Advance(time.Second) // age 120 s: no longer fresh
	r.up.set(catPath, reply{status: 200, body: catBody("Action 2")})
	r.wantSource(catTarget, "live", "Action 2")
	if n := r.up.count(catPath); n != 2 {
		t.Fatalf("upstream calls = %d, want 2", n)
	}
}

// Every failure that is an outage serves the stale copy, and logs the kind (not_found as unavailable).
func TestPartLoaderOutagesFallBackToStale(t *testing.T) {
	cases := []struct {
		name string
		r    reply
		log  string
	}{
		{"5xx", reply{status: 502}, "WARNING upstream " + catLabel + ": unavailable"},
		{"429", reply{status: 429}, "WARNING upstream " + catLabel + ": rate_limited"},
		{"409", reply{status: 409}, "WARNING upstream " + catLabel + ": unavailable"},
		{"not json", reply{status: 200, body: "<html>"}, "WARNING upstream " + catLabel + ": unavailable"},
		{"trailing", reply{status: 200, body: catBody("X") + " {}"}, "WARNING upstream " + catLabel + ": unavailable"},
		{"parse nil", reply{status: 200, body: `{"name":"","items":[]}`}, "WARNING upstream " + catLabel + ": unavailable"},
		{"transport panic", reply{panic: true}, "WARNING upstream " + catLabel + ": unavailable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.up.set(catPath, reply{status: 200, body: catBody("Action")})
			r.wantSource(catTarget, "live", "Action")
			r.clk.Advance(121 * time.Second)
			r.up.set(catPath, tc.r)
			r.wantSource(catTarget, "stale", "Action")
			if !r.log.has(tc.log) {
				t.Fatalf("logs %q, want %q", r.log.all(), tc.log)
			}
			// Beyond the stale tier there is nothing to serve.
			r.clk.Advance(24 * time.Hour)
			r.wantStatus(catTarget, 503)
		})
	}
}

// C5: an auth failure evicts: no stale copy is ever served afterwards.
func TestPartLoaderAuthEvicts(t *testing.T) {
	for _, status := range []int{401, 403} {
		r := newRig(t)
		r.up.set(catPath, reply{status: 200, body: catBody("Action")})
		r.wantSource(catTarget, "live", "Action")
		r.clk.Advance(121 * time.Second)
		r.up.set(catPath, reply{status: status})
		a := r.wantStatus(catTarget, 503)
		if string(a.Errors[503].Code) != "upstream_unavailable" {
			t.Fatalf("errors table %v", a.Errors)
		}
		if !r.log.has("WARNING upstream " + catLabel + ": auth") {
			t.Fatalf("logs %q", r.log.all())
		}
		r.up.set(catPath, reply{status: 502})
		r.wantStatus(catTarget, 503) // the copy is gone
		if r.cat.parts[partBrowse].cache.Has(catLabel) {
			t.Fatal("auth failure kept the entry")
		}
	}
}

// With nothing kept, an outage is a 503 with the General table.
func TestPartLoaderNoCopyIs503(t *testing.T) {
	r := newRig(t)
	r.up.set(catPath, reply{status: 500})
	a := r.wantStatus(catTarget, 503)
	if body, ok := a.Errors.Body(503); !ok || len(body) == 0 || a.Body != nil {
		t.Fatalf("answer %+v", a)
	}
}
