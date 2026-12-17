package catalog

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/idmap"
	"holyarrs-tv-proxy-go/internal/views"
)

const (
	relMovie      = "/tv/v2/releases/movie:438631"
	relMovieList  = "/api/v1/titles/55/releases?limit=100"
	relShowLookup = "/api/v1/shows/lookup?term=tmdb:90228"
	relList       = `{"releases":[{"id":1001,"name":"Dune.2160p-FLUX","state":"judged","passed":true,"rank":1,` +
		`"points":3,"step":"2160p_web","protocol":"usenet","read":{"resolution":2160,"group":"FLUX"},` +
		`"reasons":[{"code":"rank.first","effect":"rank","text":"FLUX wins"}]}],"total":1,"running_job_ids":[]}`
)

func (r *rig) scriptReleases() {
	r.up.set(reqLookup, reply{status: 200, body: `{"movies":[{"ids":{"tmdb":"438631"},"title_id":55}]}`})
	r.up.set(relMovieList, reply{status: 200, body: relList})
}

type relAnswer struct {
	Scope    string `json:"scope"`
	Releases []struct {
		ID       string   `json:"id"`
		GroupKey string   `json:"group_key"`
		Actions  []string `json:"actions"`
	} `json:"releases"`
}

func decodeReleases(t *testing.T, b []byte) relAnswer {
	t.Helper()
	var v relAnswer
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	return v
}

func wantCode(t *testing.T, a Answer, status int, code string) {
	t.Helper()
	if a.Status != status || a.Errors[status].Code != code {
		t.Fatalf("status %d code %q, want %d %q", a.Status, a.Errors[a.Status].Code, status, code)
	}
}

func TestReleasesWritesOff(t *testing.T) {
	r := newRig(t)
	r.scriptReleases()
	r.wantStatus(relMovie, 404)
	if r.up.total() != 0 {
		t.Fatalf("calls %v", r.up.callList())
	}
}

func TestReleasesMovie(t *testing.T) {
	r := newWriteRig(t, everything)
	r.scriptReleases()
	a := r.wantStatus(relMovie, 200)
	v := decodeReleases(t, a.Body)
	if v.Scope != "movie:438631" || len(v.Releases) != 1 || strings.Join(v.Releases[0].Actions, ",") != "pick,never,block" {
		t.Fatalf("%s", a.Body)
	}
	tg, err := r.cat.IDs().Resolve(v.Releases[0].ID, idmap.Release, "movie:438631")
	if err != nil || tg.ID != 1001 {
		t.Fatalf("rl- handle: %v %+v", err, tg)
	}
	if _, err := r.cat.IDs().Resolve(v.Releases[0].ID, idmap.Release, "show:1/season/1"); err != idmap.ErrGone {
		t.Fatalf("rl- handle accepted under another scope: %v", err)
	}
	if strings.Contains(string(a.Body), "FLUX") || strings.Contains(string(a.Body), "1001") {
		t.Fatalf("leak: %s", a.Body)
	}
	// The same group gives the same key on the next read.
	r.clk.Advance(releasesFresh)
	if again := decodeReleases(t, r.wantStatus(relMovie, 200).Body); again.Releases[0].GroupKey != v.Releases[0].GroupKey {
		t.Fatal("group key changed within one start")
	}
}

// Fresh for 2 s: polling costs at most one upstream list call each 2 s; never served stale.
func TestReleasesPolling(t *testing.T) {
	r := newWriteRig(t, everything)
	r.scriptReleases()
	r.wantStatus(relMovie, 200)
	r.clk.Advance(releasesFresh - time.Nanosecond)
	r.wantStatus(relMovie, 200)
	if n := r.up.count(relMovieList); n != 1 {
		t.Fatalf("list calls %d within 2 s", n)
	}
	r.clk.Advance(time.Nanosecond)
	r.wantStatus(relMovie, 200)
	if n := r.up.count(relMovieList); n != 2 {
		t.Fatalf("list calls %d after 2 s", n)
	}
	r.clk.Advance(releasesFresh)
	r.up.set(relMovieList, reply{status: 500})
	r.wantStatus(relMovie, 503)
}

func TestReleasesErrors(t *testing.T) {
	cases := []struct {
		name   string
		script func(r *rig)
		target string
		status int
		code   string
	}{
		{"episode scope", nil, "/tv/v2/releases/show:90228/season/1/episode/2", 501, "unsupported"},
		{"not in library", func(r *rig) {
			r.up.set(reqLookup, reply{status: 200, body: `{"movies":[{"ids":{"tmdb":"438631"}}]}`})
		}, relMovie, 410, "gone"},
		{"no such title", func(r *rig) { r.up.set(reqLookup, reply{status: 200, body: `{"movies":[]}`}) }, relMovie, 410, "gone"},
		{"lookup down", func(r *rig) { r.up.set(reqLookup, reply{status: 502}) }, relMovie, 503, "upstream_unavailable"},
		{"list gone", func(r *rig) { r.up.set(relMovieList, reply{status: 404}) }, relMovie, 410, "gone"},
		{"list refused", func(r *rig) { r.up.set(relMovieList, reply{status: 403}) }, relMovie, 503, "upstream_unavailable"},
		{"list unusable", func(r *rig) { r.up.set(relMovieList, reply{status: 200, body: `{"x":1}`}) }, relMovie, 503,
			"upstream_unavailable"},
		{"unknown download", nil, "/tv/v2/releases/download/dl-0123456789abcdef", 410, "gone"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newWriteRig(t, everything)
			r.scriptReleases()
			if c.script != nil {
				c.script(r)
			}
			wantCode(t, r.ask(c.target), c.status, c.code)
			if c.status == 501 && r.up.total() != 0 {
				t.Fatalf("calls %v", r.up.callList())
			}
		})
	}
}

func TestReleasesSeason(t *testing.T) {
	r := newWriteRig(t, everything)
	r.up.set(relShowLookup, reply{status: 200, body: `{"shows":[{"ids":{"tmdb":"90228"},"title_id":66}]}`})
	r.up.set("/api/v1/titles/66/releases?season=0&limit=100", reply{status: 200, body: relList})
	v := decodeReleases(t, r.wantStatus("/tv/v2/releases/show:90228/season/0", 200).Body)
	if v.Scope != "show:90228/season/0" || len(v.Releases) != 1 {
		t.Fatalf("%+v", v)
	}
	if _, err := r.cat.IDs().Resolve(v.Releases[0].ID, idmap.Release, "show:90228/season/0"); err != nil {
		t.Fatal(err)
	}
}

// A Review download's scope: its dl- handle, its title and its single slot from the downloads view.
func TestReleasesDownloadScope(t *testing.T) {
	r := newWriteRig(t, everything)
	live := views.DownloadsLiveSpecs(r.cat.cfg.DownloadIDs)[0]
	r.up.set(live.Path, reply{status: 200, body: `{"downloads":[` +
		`{"id":77,"kind":"show","phase":"needs_a_decision","title":"A","title_id":66,"episodes":[{"slot_id":501}]},` +
		`{"id":78,"kind":"show","phase":"needs_a_decision","title":"B","title_id":66,"episodes":[{"slot_id":502},{"slot_id":503}]},` +
		`{"id":79,"kind":"movie","phase":"needs_a_decision","title":"C","title_id":67}]}`})
	r.up.set("/api/v1/titles/66/releases?slot_id=501&limit=100", reply{status: 200, body: relList})
	// The write rig issues dl- handles from the shared map, as the Server does.
	one, many, movie := r.cat.cfg.DownloadIDs(77), r.cat.cfg.DownloadIDs(78), r.cat.cfg.DownloadIDs(79)
	scope := "download/" + one
	v := decodeReleases(t, r.wantStatus("/tv/v2/releases/"+scope, 200).Body)
	if v.Scope != scope || len(v.Releases) != 1 {
		t.Fatalf("%+v", v)
	}
	if _, err := r.cat.IDs().Resolve(v.Releases[0].ID, idmap.Release, scope); err != nil {
		t.Fatal(err)
	}
	wantCode(t, r.ask("/tv/v2/releases/download/"+many), 410, "gone")
	wantCode(t, r.ask("/tv/v2/releases/download/"+movie), 410, "gone")
}
