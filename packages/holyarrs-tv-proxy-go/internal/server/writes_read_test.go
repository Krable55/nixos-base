package server

import (
	"encoding/json"
	"strings"
	"testing"

	"holyarrs-tv-proxy-go/internal/idmap"
)

const dlViewPath = "/api/v1/downloads/view?limit=100&outside_limit=1"

func (r *rig) scriptDownloadView() {
	r.up.set(dlViewPath, answer{status: 200, body: `{"downloads":[` +
		`{"id":4242,"kind":"movie","phase":"failed","title":"Saltwater","title_id":9,"can_act":true},` +
		`{"id":77,"kind":"show","phase":"needs_a_decision","title":"Night Shift Nine","title_id":10,` +
		`"episodes":[{"slot_id":501,"season":1,"episode":2}]}]}`})
	r.up.set("/api/v1/titles?brief=1", answer{status: 200, body: `{"titles":[]}`})
	r.up.set("/api/v1/downloads/clients", answer{status: 200, body: `{"clients":[]}`})
}

type dlBody struct {
	AttentionCount *int `json:"attention_count"`
	Groups         []struct {
		Items []struct {
			ID      string    `json:"id"`
			Title   string    `json:"title"`
			Actions *[]string `json:"actions"`
		} `json:"items"`
	} `json:"groups"`
}

func decodeDownloads(t *testing.T, b []byte) dlBody {
	t.Helper()
	var v dlBody
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("downloads body: %v: %s", err, b)
	}
	return v
}

// Every dl- id the Downloads answer sends is a handle of the Server's one process-local id map,
// in its download scope, so a later write resolves it to the upstream download id.
func TestDownloadIDsAreSharedIDMapHandles(t *testing.T) {
	r := newRig(t)
	r.scriptDownloadView()
	got := r.get("/tv/v2/downloads?type=all")
	if got.status != 200 {
		t.Fatalf("status %d: %s", got.status, got.body)
	}
	if r.srv.ids == nil {
		t.Fatal("the Server holds no id map")
	}
	want := map[string]int64{"Saltwater": 4242, "Night Shift Nine": 77}
	seen := 0
	for _, g := range decodeDownloads(t, got.body).Groups {
		for _, it := range g.Items {
			tg, err := r.srv.ids.Resolve(it.ID, idmap.Download, DownloadScope)
			if err != nil {
				t.Fatalf("%s: %v", it.ID, err)
			}
			if tg.ID != want[it.Title] {
				t.Fatalf("%s resolves to the wrong download", it.Title)
			}
			seen++
		}
	}
	if seen != 2 {
		t.Fatalf("rows %d, want 2", seen)
	}
	if strings.Contains(string(got.body), "4242") || strings.Contains(string(got.body), "501") {
		t.Fatalf("upstream ids leak: %s", got.body)
	}
}

// Config.Writes and Config.Allowed reach the catalog; the defaults keep writes off.
func TestDownloadsWritesConfig(t *testing.T) {
	off := newRig(t)
	off.scriptDownloadView()
	if b := decodeDownloads(t, off.get("/tv/v2/downloads?type=all").body); b.AttentionCount != nil {
		t.Fatal("writes off by default, but attention_count is sent")
	}
	on := newRig(t, func(c *Config) { c.Writes, c.Allowed = true, func(string) bool { return true } })
	on.scriptDownloadView()
	b := decodeDownloads(t, on.get("/tv/v2/downloads?type=all").body)
	if b.AttentionCount == nil || *b.AttentionCount != 2 {
		t.Fatalf("attention_count %v, want 2", b.AttentionCount)
	}
	acts := map[string]string{}
	for _, g := range b.Groups {
		for _, it := range g.Items {
			if it.Actions == nil {
				t.Fatalf("%s: no actions", it.Title)
			}
			acts[it.Title] = strings.Join(*it.Actions, ",")
		}
	}
	if acts["Saltwater"] != "search,remove" || acts["Night Shift Nine"] != "choose" {
		t.Fatalf("actions %v", acts)
	}
}

func (r *rig) scriptRequestPanel() {
	r.up.set("/api/v1/titles/lookup?term=tmdb:438631", answer{status: 200,
		body: `{"movies":[{"ids":{"tmdb":"438631"},"never_add":false}]}`})
	r.up.set("/api/v1/library-folders", answer{status: 200, body: `{"library_folders":[{"id":1,"path":"/data/m",` +
		`"kind":"movie","label":"Movies","health":"ok","default_pick_rules_id":11}]}`})
	r.up.set("/api/v1/pick-rules", answer{status: 200, body: `{"pick_rules":[{"id":11,"name":"HD","kinds":[]}]}`})
	r.up.set("/api/v1/settings/title-defaults", answer{status: 200, body: `{"movie":{},"show":{}}`})
}

// GET /tv/v2/request/…: absent while writes are off; with writes on a no-store answer readable by
// Origin null whose op- values are handles of the Server's shared map.
func TestRequestPanelRoute(t *testing.T) {
	off := newRig(t)
	off.scriptRequestPanel()
	got := off.get("/tv/v2/request/movie:438631")
	if got.status != 404 || off.up.total() != 0 {
		t.Fatalf("writes off: %d, %d upstream calls", got.status, off.up.total())
	}
	on := newRig(t, func(c *Config) { c.Writes, c.Allowed = true, func(string) bool { return true } })
	on.scriptRequestPanel()
	got = on.get("/tv/v2/request/movie:438631", "Origin: null")
	if got.status != 200 || got.header.Get("Cache-Control") != "no-store" ||
		got.header.Get("Access-Control-Allow-Origin") != "null" {
		t.Fatalf("%d %v %s", got.status, got.header, got.body)
	}
	var p struct {
		Rows []struct {
			Selected string `json:"selected"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(got.body, &p); err != nil || len(p.Rows) != 2 {
		t.Fatalf("%v %s", err, got.body)
	}
	if tg, err := on.srv.ids.Resolve(p.Rows[0].Selected, idmap.Option, "movie/folder"); err != nil || tg.ID != 1 {
		t.Fatalf("op- handle not in the shared map: %v", err)
	}
}

// GET /tv/v2/releases/…: absent while writes are off; the episode scope is 501 unsupported; a
// Review row's choose scope lists releases whose rl- ids live in the shared map under that scope.
func TestReleasesRoute(t *testing.T) {
	off := newRig(t)
	if got := off.get("/tv/v2/releases/movie:1"); got.status != 404 || off.up.total() != 0 {
		t.Fatalf("writes off: %d", got.status)
	}
	on := newRig(t, func(c *Config) { c.Writes, c.Allowed = true, func(string) bool { return true } })
	got := on.get("/tv/v2/releases/show:9/season/1/episode/2")
	wantError(t, got, 501, map[int]string{501: errorBody("unsupported", "That is not supported.", false)})
	on.scriptDownloadView()
	on.up.set("/api/v1/titles/10/releases?slot_id=501&limit=100", answer{status: 200, body: `{"releases":[` +
		`{"id":31337,"name":"Night.Shift.Nine.S01E02-GRP","state":"judged","passed":true,"rank":1,"points":2,` +
		`"read":{"group":"GRP"},"reasons":[]}],"total":1,"running_job_ids":[]}`})
	var choose string
	for _, g := range decodeDownloads(t, on.get("/tv/v2/downloads?type=all").body).Groups {
		for _, it := range g.Items {
			if it.Title == "Night Shift Nine" {
				choose = it.ID
			}
		}
	}
	scope := "download/" + choose
	got = on.get("/tv/v2/releases/"+scope, "Origin: null")
	if got.status != 200 || got.header.Get("Cache-Control") != "no-store" ||
		got.header.Get("Access-Control-Allow-Origin") != "null" {
		t.Fatalf("%d %v %s", got.status, got.header, got.body)
	}
	var v struct {
		Releases []struct {
			ID       string `json:"id"`
			GroupKey string `json:"group_key"`
		} `json:"releases"`
	}
	if err := json.Unmarshal(got.body, &v); err != nil || len(v.Releases) != 1 || v.Releases[0].GroupKey == "" {
		t.Fatalf("%v %s", err, got.body)
	}
	if tg, err := on.srv.ids.Resolve(v.Releases[0].ID, idmap.Release, scope); err != nil || tg.ID != 31337 {
		t.Fatalf("rl- handle not in the shared map: %v", err)
	}
	for _, bad := range []string{"GRP", "31337", "501", "Night"} {
		if strings.Contains(string(got.body), bad) {
			t.Fatalf("leak %q: %s", bad, got.body)
		}
	}
}

// The release-group key is drawn per Server start: two Servers key one group differently.
func TestGroupKeyPerStart(t *testing.T) {
	a, b := newRig(t), newRig(t)
	if a.srv.groupKey("GRP") == b.srv.groupKey("GRP") || a.srv.groupKey("GRP") != a.srv.groupKey("grp") {
		t.Fatal("group key is not per start, or not case-folded")
	}
}
