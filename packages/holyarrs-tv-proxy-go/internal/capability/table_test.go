package capability

import (
	"bufio"
	"os"
	"slices"
	"strings"
	"testing"
)

// gateTable reads testdata/gate-7e27952.txt: the perm and scope that HolyArrs 7e27952's own
// accounts.RoutePerms and accounts.RouteScope return for each route pattern.
func gateTable(t *testing.T) map[string][2]string {
	t.Helper()
	f, err := os.Open("testdata/gate-7e27952.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := map[string][2]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 4 {
			t.Fatalf("bad gate line %q", line)
		}
		out[f[0]+" "+f[1]] = [2]string{f[2], f[3]}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// Every route the encoded requirements name matches upstream's gate exactly, and every
// rollout route in the upstream table is required by at least one capability.
func TestRequirementsMatchUpstreamGate(t *testing.T) {
	gate := gateTable(t)
	used := map[string]bool{}
	if len(requirements) != len(wantIDs) {
		t.Fatalf("requirements cover %d ids, want %d", len(requirements), len(wantIDs))
	}
	for _, id := range wantIDs {
		routes := requirements[id]
		if len(routes) == 0 {
			t.Fatalf("%s has no routes", id)
		}
		hasWrite := false
		for _, r := range routes {
			key := r.method + " " + r.pattern
			want, ok := gate[key]
			if !ok {
				t.Fatalf("%s: %s not in upstream gate table", id, key)
			}
			if r.perm != want[0] || r.scope != want[1] {
				t.Fatalf("%s: %s encoded %s/%s, upstream %s/%s", id, key, r.perm, r.scope, want[0], want[1])
			}
			if r.method != "GET" {
				hasWrite = true
			}
			used[key] = true
		}
		if !hasWrite {
			t.Fatalf("%s needs no write route", id)
		}
	}
	for key := range gate {
		if key == "GET /api/v1/auth/me" {
			continue // the probe itself
		}
		if !used[key] {
			t.Errorf("upstream route %s is required by no capability", key)
		}
	}
}

// The exact write route each capability uses, from upstream-map.v2.json at 7e27952.
func TestEachCapabilityNamesItsWrite(t *testing.T) {
	writes := map[ID]string{
		"downloads.pause":                   "POST /api/v1/downloads/{id}/pause",
		"downloads.resume":                  "POST /api/v1/downloads/{id}/resume",
		"downloads.search.active_or_failed": "POST /api/v1/downloads/{id}/remove",
		"downloads.search.review":           "POST /api/v1/needs-decision/{id}/decide",
		"downloads.keep":                    "POST /api/v1/needs-decision/{id}/decide",
		"downloads.cancel":                  "POST /api/v1/downloads/{id}/remove",
		"downloads.remove":                  "POST /api/v1/downloads/{id}/remove",
		"request.add_movie":                 "POST /api/v1/titles",
		"request.add_show":                  "POST /api/v1/shows",
		"request.ask":                       "POST /api/v1/asks",
		"releases.search":                   "POST /api/v1/titles/{id}/search",
		"releases.pick":                     "POST /api/v1/releases/{id}/choose",
		"releases.never":                    "POST /api/v1/releases/{id}/turn-down",
		"releases.block_group":              "POST /api/v1/releases/{id}/turn-down",
		"title.follow":                      "PUT /api/v1/metadata/movie/{tmdb_id}/follow",
		"title.unfollow":                    "DELETE /api/v1/metadata/movie/{tmdb_id}/follow",
		"title.hide":                        "POST /api/v1/hidden",
		"title.delete":                      "POST /api/v1/titles/{id}/delete",
	}
	for id, w := range writes {
		var keys []string
		for _, r := range requirements[id] {
			keys = append(keys, r.method+" "+r.pattern)
		}
		if !slices.Contains(keys, w) {
			t.Errorf("%s does not require %s (has %v)", id, w, keys)
		}
	}
}
