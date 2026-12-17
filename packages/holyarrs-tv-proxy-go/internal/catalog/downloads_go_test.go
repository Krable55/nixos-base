package catalog

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// G-05 through the catalog: writes on, the shown rows' HolyArrs titles are read one by one from
// GET /api/v1/titles/{id} through their own partition, at most 4 at once, inside the downloads
// request's own deadline.

var (
	titleCall = regexp.MustCompile(`^/api/v1/titles/[0-9]+$`)
	handle    = regexp.MustCompile(`dl-[0-9a-f]{16}`)
)

func titleCalls(r *rig) []string {
	var out []string
	for _, c := range r.up.callList() {
		if titleCall.MatchString(c) {
			out = append(out, c)
		}
	}
	return out
}

func nothingAllowed(string) bool { return false }

const title4030 = `{"id":4030,"kind":"movie","ids":{"tmdb":603,"imdb":"tt0133093"},"name":"Secret Name",` +
	`"path":"/media/secret","quality_profile":"q"}`

// R1, R4: every probe denied, the mapped row carries to and lists only go; nothing else of the
// title read reaches the body; the mapping is fresh for 24 h and kept in its own partition.
func TestDownloadsGoMappedThroughCatalog(t *testing.T) {
	r := newWriteRig(t, nothingAllowed)
	r.scriptDownloads()
	r.up.set("/api/v1/titles/4030", reply{status: 200, body: title4030})
	body := string(r.wantStatus(dlTarget, 200).Body)
	if !strings.Contains(body, `"to":"movie:603","actions":["go"]`) {
		t.Fatalf("mapped row lacks to/go: %s", body)
	}
	for _, leak := range []string{"4030", "Secret Name", "/media/secret", "tt0133093", "quality"} {
		if strings.Contains(body, leak) {
			t.Fatalf("%q leaked: %s", leak, body)
		}
	}
	if strings.Count(body, `"to":`) != 1 {
		t.Fatalf("unmapped rows (404) carry to: %s", body)
	}
	if !r.cat.parts[partDownloadsTitle].cache.Has("downloads title 4030") {
		t.Fatal("mapping not in the downloads-title partition")
	}
	for _, c := range titleCalls(r) {
		if !strings.HasPrefix(c, "/api/v1/titles/40") {
			t.Fatalf("unexpected title call %q", c)
		}
	}
	if r.up.count("/api/v1/titles") != 0 {
		t.Fatal("full library read")
	}
	r.clk.Advance(24*time.Hour - time.Second)
	if body := string(r.wantStatus(dlTarget, 200).Body); !strings.Contains(body, `"to":"movie:603"`) {
		t.Fatalf("fresh mapping lost: %s", body)
	}
	if n := r.up.count("/api/v1/titles/4030"); n != 1 {
		t.Fatalf("refetched while fresh: %d", n)
	}
	// Past 24 h it is refetched; a failed refetch serves the stale mapping (7 d).
	r.clk.Advance(time.Second)
	r.up.set("/api/v1/titles/4030", reply{status: 500})
	if body := string(r.wantStatus(dlTarget, 200).Body); !strings.Contains(body, `"to":"movie:603"`) {
		t.Fatalf("stale mapping not served: %s", body)
	}
	if n := r.up.count("/api/v1/titles/4030"); n != 2 {
		t.Fatalf("not refetched after 24 h: %d", n)
	}
	for _, line := range r.log.all() {
		if strings.Contains(line, "4030") || strings.Contains(line, "/api/v1/titles/") {
			t.Fatalf("log names a HolyArrs title: %q", line)
		}
	}
}

// Stale for 7 d, then gone: no to, no go, the row stays.
func TestDownloadsGoStaleWindow(t *testing.T) {
	r := newWriteRig(t, nothingAllowed)
	r.scriptDownloads()
	r.up.set("/api/v1/titles/4030", reply{status: 200, body: title4030})
	r.wantStatus(dlTarget, 200)
	r.up.set("/api/v1/titles/4030", reply{status: 500})
	r.clk.Advance(24*time.Hour + 7*24*time.Hour)
	body := string(r.wantStatus(dlTarget, 200).Body)
	if strings.Contains(body, `"to":`) || strings.Contains(body, `"go"`) {
		t.Fatalf("mapping past 7 d stale served: %s", body)
	}
	if !strings.Contains(body, r.cfg.DownloadIDs(30)) {
		t.Fatalf("row dropped: %s", body)
	}
}

// R2 and the cache rule: transport, status and body-shape failures are not cached (asked again on
// the next read) and change nothing; a valid title without a usable tmdb is cached as no mapping.
func TestDownloadsGoFailuresNotCached(t *testing.T) {
	cases := map[string]reply{
		"status 500":   {status: 500},
		"status 404":   {status: 404},
		"id mismatch":  {status: 200, body: `{"id":4031,"kind":"movie","ids":{"tmdb":603}}`},
		"kind invalid": {status: 200, body: `{"id":4030,"kind":"artist","ids":{"tmdb":603}}`},
		"not json":     {status: 200, body: `<html>`},
	}
	for name, rep := range cases {
		t.Run(name, func(t *testing.T) {
			r := newWriteRig(t, everything)
			r.scriptDownloads()
			base := newWriteRig(t, everything)
			base.scriptDownloads()
			r.up.set("/api/v1/titles/4030", rep)
			got := r.wantStatus(dlTarget, 200).Body
			want := base.wantStatus(dlTarget, 200).Body
			// Each rig's id map issues its own dl- handles.
			if handle.ReplaceAllString(string(got), "dl-") != handle.ReplaceAllString(string(want), "dl-") {
				t.Fatalf("failure changed the answer:\n%s\n%s", got, want)
			}
			r.wantStatus(dlTarget, 200)
			if n := r.up.count("/api/v1/titles/4030"); n != 2 {
				t.Fatalf("failure cached: %d calls", n)
			}
		})
	}
	for name, body := range map[string]string{
		"tmdb missing": `{"id":4030,"kind":"movie","ids":{}}`,
		"tmdb invalid": `{"id":4030,"kind":"movie","ids":{"tmdb":"0603"}}`,
		"kind differs": `{"id":4030,"kind":"show","ids":{"tmdb":603}}`, // valid, but not the row's kind
		"ids missing":  `{"id":4030,"kind":"movie"}`,                   // valid title, no ids: not re-read every poll
		"ids null":     `{"id":4030,"kind":"movie","ids":null}`,        // upstream nil SourceIDs
	} {
		t.Run(name, func(t *testing.T) {
			r := newWriteRig(t, everything)
			r.scriptDownloads()
			r.up.set("/api/v1/titles/4030", reply{status: 200, body: body})
			for i := 0; i < 2; i++ {
				if b := string(r.wantStatus(dlTarget, 200).Body); strings.Contains(b, `"to":`) || strings.Contains(b, `"go"`) {
					t.Fatalf("no-mapping title gave to/go: %s", b)
				}
			}
			if n := r.up.count("/api/v1/titles/4030"); n != 1 {
				t.Fatalf("valid no-mapping not cached: %d calls", n)
			}
		})
	}
}

// R3: writes off, no title is read and the answer is the read page.
func TestDownloadsGoWritesOffNoTitleCalls(t *testing.T) {
	r := newRig(t)
	r.scriptDownloads()
	r.up.set("/api/v1/titles/4030", reply{status: 200, body: title4030})
	body := string(r.wantStatus(dlTarget, 200).Body)
	if c := titleCalls(r); len(c) != 0 {
		t.Fatalf("writes off read titles: %v", c)
	}
	if strings.Contains(body, `"to"`) || strings.Contains(body, `"go"`) {
		t.Fatalf("writes off sent to/go: %s", body)
	}
	if got := len(r.up.callList()); got != 3 {
		t.Fatalf("writes off calls %v, want the three downloads parts", r.up.callList())
	}
}

// Cold start: at most 4 title reads at once.
func TestDownloadsGoColdStartConcurrency(t *testing.T) {
	r := newWriteRig(t, nothingAllowed)
	r.scriptDownloads()
	r.up.starts = make(chan string, 256)
	release := r.up.holdAll() // every title read waits
	defer release()
	ch := r.askAsync(context.Background(), dlTarget)
	held := 0
	deadline := time.After(5 * time.Second)
	for held < 4 {
		select {
		case uri := <-r.up.starts:
			if titleCall.MatchString(uri) {
				held++
			}
		case <-deadline:
			t.Fatalf("only %d title reads started", held)
		}
	}
	select {
	case uri := <-r.up.starts:
		if titleCall.MatchString(uri) {
			t.Fatalf("a fifth title read started while 4 were held: %s", uri)
		}
	case <-time.After(200 * time.Millisecond):
	}
	release()
	select {
	case a := <-ch:
		if a.Status != 200 {
			t.Fatalf("status %d", a.Status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no answer after release")
	}
	if n := len(titleCalls(r)); n <= 4 {
		t.Fatalf("only %d title reads in all", n)
	}
}

// The title reads never extend the downloads request's deadline: the view arrives 3 s in, the
// title reads hang, and the answer comes at 5 s, not at the reads' own timeout.
func TestDownloadsGoKeepsRequestDeadline(t *testing.T) {
	r := newWriteRig(t, nothingAllowed)
	live, _ := r.scriptDownloads()
	view := make(chan struct{})
	r.up.set(live.Path, reply{status: 200, body: fixture(t, "downloads/view_mixed.json", nil), hold: view})
	r.up.starts = make(chan string, 256)
	hang := r.up.holdAll()
	defer hang()
	start := r.clk.Mono()
	ch := r.askAsync(context.Background(), dlTarget)
	waitStart(t, r, live.Path)
	r.clk.Advance(3 * time.Second)
	close(view)
	waitStart(t, r, "") // a title read
	waitTimer(t, r.clk, start+5*time.Second)
	r.clk.Advance(2 * time.Second)
	select {
	case a := <-ch:
		if a.Status != 200 || strings.Contains(string(a.Body), `"to":`) {
			t.Fatalf("answer %d %s", a.Status, a.Body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the title reads extended the downloads deadline")
	}
	assertTitleLogsRedacted(t, r.log.all())
}

// titleIDInLog is a HolyArrs title id after the title reads' log name.
var (
	titleIDInLog   = regexp.MustCompile(`downloads title[ :]*[0-9]`)
	fixtureTitleID = regexp.MustCompile(`\b40[0-9]{2}\b`) // view_mixed.json's title ids: 4000 to 4031
)

// assertTitleLogsRedacted fails unless lines hold at least one title-read timeout and none names a
// HolyArrs title id or its upstream path.
func assertTitleLogsRedacted(t *testing.T, lines []string) {
	t.Helper()
	timeouts := 0
	for _, line := range lines {
		if strings.Contains(line, "upstream downloads title: timeout") {
			timeouts++
		}
		if titleIDInLog.MatchString(line) || strings.Contains(line, "/api/v1/titles/") || fixtureTitleID.MatchString(line) {
			t.Errorf("log names a HolyArrs title: %q", line)
		}
	}
	if timeouts == 0 {
		t.Fatalf("no title-read timeout logged (the check would be vacuous): %q", lines)
	}
}

// waitStart waits for a call to path to start ("" for any title read).
func waitStart(t *testing.T, r *rig, path string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case uri := <-r.up.starts:
			if uri == path || path == "" && titleCall.MatchString(uri) {
				return
			}
		case <-deadline:
			t.Fatalf("no call to %q", path)
		}
	}
}

// waitTimer waits until a timer is armed at at (the request's wait on its deadline).
func waitTimer(t *testing.T, clk *fakeClock, at time.Duration) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if clk.timersAt(at) > 0 {
			return
		}
	}
	t.Fatal("no timer at the request deadline")
}

// HolyArrs TrustedTMDB: a show whose tmdb equals its own tvdb or tvmaze id has no usable tmdb (it
// names another show on TMDB). The row gets no to and no go, and the title is cached as no mapping.
func TestDownloadsGoUntrustedShowTMDB(t *testing.T) {
	for name, body := range map[string]string{
		"tmdb is tvdb":   `{"id":4031,"kind":"show","ids":{"tmdb":"81189","tvdb":"81189","tvmaze":"169"}}`,
		"tmdb is tvmaze": `{"id":4031,"kind":"show","ids":{"tmdb":"169","tvdb":"81189","tvmaze":"169"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			r := newWriteRig(t, nothingAllowed)
			r.scriptDownloads()
			r.up.set("/api/v1/titles/4031", reply{status: 200, body: body})
			for i := 0; i < 2; i++ {
				if b := string(r.wantStatus(dlTarget, 200).Body); strings.Contains(b, `"to":"show:`) {
					t.Fatalf("untrusted show tmdb gave to: %s", b)
				}
			}
			if n := r.up.count("/api/v1/titles/4031"); n != 1 {
				t.Fatalf("untrusted show tmdb not cached as no mapping: %d calls", n)
			}
		})
	}
	// Control: a distinct show tmdb maps.
	r := newWriteRig(t, nothingAllowed)
	r.scriptDownloads()
	r.up.set("/api/v1/titles/4031", reply{status: 200, body: `{"id":4031,"kind":"show","ids":{"tmdb":"1396","tvdb":"81189","tvmaze":"169"}}`})
	if b := string(r.wantStatus(dlTarget, 200).Body); !strings.Contains(b, `"to":"show:1396","actions":["go"]`) {
		t.Fatalf("trusted show tmdb lacks to/go: %s", b)
	}
}

// A refused key (401 or 403) on a title read drops the cached mapping (Revoke), as every other
// partition does: it is not served stale, and a later outage has nothing to fall back to.
func TestDownloadsGoRefusedKeyDropsMapping(t *testing.T) {
	for _, status := range []int{401, 403} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			r := newWriteRig(t, nothingAllowed)
			r.scriptDownloads()
			r.up.set("/api/v1/titles/4030", reply{status: 200, body: title4030})
			if b := string(r.wantStatus(dlTarget, 200).Body); !strings.Contains(b, `"to":"movie:603"`) {
				t.Fatalf("not mapped: %s", b)
			}
			r.clk.Advance(24 * time.Hour)
			r.up.set("/api/v1/titles/4030", reply{status: status})
			if b := string(r.wantStatus(dlTarget, 200).Body); strings.Contains(b, `"to":"movie:603"`) {
				t.Fatalf("refused key served the stale mapping: %s", b)
			}
			if r.cat.parts[partDownloadsTitle].cache.Has("downloads title 4030") {
				t.Fatal("refused key kept the mapping")
			}
			r.up.set("/api/v1/titles/4030", reply{status: 500})
			if b := string(r.wantStatus(dlTarget, 200).Body); strings.Contains(b, `"to":"movie:603"`) {
				t.Fatalf("revoked mapping came back on an outage: %s", b)
			}
		})
	}
}

// The stale bound is exactly 7 d after the read: served at 7 d, gone 1 s later.
func TestDownloadsGoStaleBoundary(t *testing.T) {
	r := newWriteRig(t, nothingAllowed)
	r.scriptDownloads()
	r.up.set("/api/v1/titles/4030", reply{status: 200, body: title4030})
	r.wantStatus(dlTarget, 200)
	r.up.set("/api/v1/titles/4030", reply{status: 500})
	r.clk.Advance(7 * 24 * time.Hour)
	if b := string(r.wantStatus(dlTarget, 200).Body); !strings.Contains(b, `"to":"movie:603"`) {
		t.Fatalf("stale mapping not served at exactly 7 d: %s", b)
	}
	r.clk.Advance(time.Second)
	if b := string(r.wantStatus(dlTarget, 200).Body); strings.Contains(b, `"to":`) {
		t.Fatalf("stale mapping served at 7 d + 1 s: %s", b)
	}
}
