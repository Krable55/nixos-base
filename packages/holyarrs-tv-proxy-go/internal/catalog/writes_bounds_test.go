package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/idmap"
	"holyarrs-tv-proxy-go/internal/route"
)

// Review M4: the write-rollout reads (request panel, release list, title actions) are reachable
// without a pairing token, so a burst over many titles must be refused like the title page's, while
// a TV polling one title keeps getting answers.

type readFamily struct {
	name   string
	target func(n int) string
	script func(r *rig, n int)
}

var readFamilies = []readFamily{
	{"title-actions", func(n int) string { return fmt.Sprintf("/tv/v2/title-actions/movie:%d", n) }, func(r *rig, n int) {
		r.up.set(fmt.Sprintf("/api/v1/titles/lookup?term=tmdb:%d", n), reply{status: 200, body: fmt.Sprintf(`{"movies":[{"ids":{"tmdb":"%d"}}]}`, n)})
		r.up.set(fmt.Sprintf("/api/v1/metadata/movie/%d/follow", n), reply{status: 200, body: `{"following":false}`})
	}},
	{"request", func(n int) string { return fmt.Sprintf("/tv/v2/request/movie:%d", n) }, func(r *rig, n int) {
		r.scriptRequest()
		r.up.set(fmt.Sprintf("/api/v1/titles/lookup?term=tmdb:%d", n), reply{status: 200,
			body: fmt.Sprintf(`{"movies":[{"name":"X","ids":{"tmdb":"%d"},"never_add":false}]}`, n)})
	}},
	{"releases", func(n int) string { return fmt.Sprintf("/tv/v2/releases/movie:%d", n) }, func(r *rig, n int) {
		r.up.set(fmt.Sprintf("/api/v1/titles/lookup?term=tmdb:%d", n), reply{status: 200,
			body: fmt.Sprintf(`{"movies":[{"ids":{"tmdb":"%d"},"title_id":%d}]}`, n, n)})
		r.up.set(fmt.Sprintf("/api/v1/titles/%d/releases?limit=100", n), reply{status: 200, body: relList})
	}},
}

func TestWriteReadsBurstRefused(t *testing.T) {
	for _, f := range readFamilies {
		t.Run(f.name, func(t *testing.T) {
			r := newWriteRig(t, everything)
			for n := 1; n <= 300; n++ {
				f.script(r, n)
			}
			codes := map[int]int{}
			for n := 1; n <= 300; n++ {
				a := r.ask(f.target(n))
				codes[a.Status]++
				if a.Status == 429 && (a.Errors[429].Code != "rate_limited" || !a.Errors[429].Retryable) {
					t.Fatalf("429 body %+v", a.Errors[429])
				}
			}
			// The title page's limiter: a bucket of 24, so at most 24 titles reach upstream (each read
			// makes at most 2 per-title calls, plus the request panel's 3 shared reads).
			if codes[429] == 0 || codes[200] > titleCapacity || r.up.total() > 2*titleCapacity+3 {
				t.Fatalf("300 reads at one instant: statuses %v, %d upstream calls", codes, r.up.total())
			}
			// Refilled, a read is answered again.
			r.clk.Advance(10 * time.Second)
			f.script(r, 1001)
			r.wantStatus(f.target(1001), 200)
		})
	}
}

// A TV on one title re-reading every second for two minutes is never refused.
func TestWriteReadsPollingAnswered(t *testing.T) {
	for _, f := range readFamilies {
		t.Run(f.name, func(t *testing.T) {
			r := newWriteRig(t, everything)
			f.script(r, 7)
			for i := 0; i < 120; i++ {
				if a := r.ask(f.target(7)); a.Status != 200 {
					t.Fatalf("poll %d: %d", i, a.Status)
				}
				r.clk.Advance(time.Second)
			}
		})
	}
}

// Review M5: a write's prerequisite reads and its one upstream call share one deadline from the
// start of the write, so the TV (which gives up after 10 s) always has the proxy's answer first and
// nothing is applied upstream after it gave up. The call gets what is left, never a fresh 8 s.
func TestWriteSharedDeadline(t *testing.T) {
	for _, x := range []struct {
		name    string
		allowed func(string) bool
		lookup  string
		write   string
		answer  reply
		kind    route.Kind
		fields  string
	}{
		{"delete", everything, `{"movies":[{"ids":{"tmdb":"438631"},"title_id":9}]}`, "/api/v1/titles/9/delete",
			reply{status: 200, body: `{"held":[],"kept":[]}`}, route.KindTitleDelete, `{"title":"movie:438631"}`},
		{"ask", func(e string) bool { return e != "request.add_movie" },
			`{"movies":[{"name":"X","ids":{"tmdb":"438631"},"never_add":false}]}`, "/api/v1/asks",
			reply{status: 201, body: `{}`}, route.KindRequestWrite, `{"mode":"ask","title":"movie:438631"}`},
	} {
		t.Run(x.name, func(t *testing.T) {
			r := newWriteRig(t, x.allowed)
			r.scriptRequest()
			r.up.starts = make(chan string, 64)
			hold := make(chan struct{})
			r.up.set(reqLookup, reply{status: 200, body: x.lookup, hold: hold})
			r.up.set(x.write, x.answer)
			var fields map[string]json.RawMessage
			if err := json.Unmarshal([]byte(x.fields), &fields); err != nil {
				t.Fatal(err)
			}
			done := make(chan Answer, 1)
			go func() { done <- r.cat.Write(context.Background(), x.kind, fields) }()
			if uri := r.up.started(t); uri != reqLookup {
				t.Fatalf("first call %q", uri)
			}
			const spent = 4500 * time.Millisecond // the lookup took 4.5 s of the TV's 10 s
			r.clk.Advance(spent)
			close(hold)
			var a Answer
			select {
			case a = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("write did not return")
			}
			if a.Status != 200 {
				t.Fatalf("status %d; logs %v; calls %v", a.Status, r.log.all(), r.up.callList())
			}
			r.up.mu.Lock()
			d := r.up.deadlines[x.write]
			r.up.mu.Unlock()
			if left := time.Until(d); d.IsZero() || left > 8*time.Second-spent {
				t.Fatalf("upstream write got %v after %v of reads; the shared deadline leaves at most %v",
					left, spent, 8*time.Second-spent)
			}
		})
	}
}

// The write-rollout reads and the title page draw on one title budget: emptied by either, the
// other is refused too, so a LAN host cannot double its unauthenticated title reads.
func TestWriteReadsShareTitleBudget(t *testing.T) {
	titlePage := func(n int) string { return fmt.Sprintf("/tv/v2/title/movie:%d", n) }
	burst := func(r *rig, target func(int) string, from int) {
		for n := from; n < from+300; n++ {
			r.ask(target(n))
		}
	}
	for _, f := range readFamilies {
		t.Run("title page then "+f.name, func(t *testing.T) {
			r := newWriteRig(t, everything)
			burst(r, titlePage, 1)
			f.script(r, 7)
			calls := r.up.total()
			if a := r.ask(f.target(7)); a.Status != 429 || r.up.total() != calls {
				t.Fatalf("after a title-page burst: %d, %d new upstream calls", a.Status, r.up.total()-calls)
			}
		})
		t.Run(f.name+" then title page", func(t *testing.T) {
			r := newWriteRig(t, everything)
			for n := 1; n <= 300; n++ {
				f.script(r, n)
			}
			burst(r, f.target, 1)
			calls := r.up.total()
			if a := r.ask(titlePage(5000)); a.Status != 429 || r.up.total() != calls {
				t.Fatalf("after a %s burst: %d, %d new upstream calls", f.name, a.Status, r.up.total()-calls)
			}
		})
	}
}

// Review N-M1: pairing.v2 checks rule 10 (rate limits) before any upstream call, so a write the
// buckets refuse costs upstream nothing, prerequisite reads included.

func writeFields(t testing.TB, body string) map[string]json.RawMessage {
	t.Helper()
	var f map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &f); err != nil {
		t.Fatal(err)
	}
	return f
}

// The review probe's shape: 200 paired deletes of distinct titles at one instant. Only the bucket's
// 6 reach upstream (one lookup and one delete each); every 429 makes no upstream call.
func TestWriteLimitBeforeDeleteLookup(t *testing.T) {
	r := newWriteRig(t, everything)
	for n := 1; n <= 200; n++ {
		r.up.set(fmt.Sprintf("/api/v1/titles/lookup?term=tmdb:%d", n), reply{status: 200,
			body: fmt.Sprintf(`{"movies":[{"ids":{"tmdb":"%d"},"title_id":%d}]}`, n, n)})
		r.up.set(fmt.Sprintf("/api/v1/titles/%d/delete", n), reply{status: 200, body: `{"held":[],"kept":[]}`})
	}
	codes := map[int]int{}
	for n := 1; n <= 200; n++ {
		before := r.up.total()
		a := r.cat.Write(context.Background(), route.KindTitleDelete, writeFields(t, fmt.Sprintf(`{"title":"movie:%d"}`, n)))
		codes[a.Status]++
		if a.Status == 429 {
			wantCode(t, a, 429, "rate_limited")
			if r.up.total() != before {
				t.Fatalf("delete %d refused 429 after %d upstream calls: %v", n, r.up.total()-before, r.up.callList()[before:])
			}
		}
	}
	if codes[200] != writeBurst || codes[429] != 200-writeBurst || r.up.total() != 2*writeBurst {
		t.Fatalf("statuses %v; %d upstream calls, want %d", codes, r.up.total(), 2*writeBurst)
	}
}

// With the shared write bucket empty, every write family that reads state first is refused 429
// with no upstream call: the delete lookup, the request panel reads, a release's scope or list and
// a download's row.
func TestWriteLimitBeforeEveryPrerequisiteRead(t *testing.T) {
	families := []struct {
		name string
		kind route.Kind
		body func(r *rig) string
	}{
		{"title delete", route.KindTitleDelete, func(*rig) string { return `{"title":"movie:438631"}` }},
		{"request ask", route.KindRequestWrite, func(*rig) string { return `{"mode":"ask","title":"movie:438631"}` }},
		{"request add", route.KindRequestWrite, func(r *rig) string {
			folder, _ := r.cat.IDs().Put(idmap.Target{Kind: idmap.Option, ID: 1, Scope: "movie/folder"})
			rules, _ := r.cat.IDs().Put(idmap.Target{Kind: idmap.Option, ID: 11, Scope: "movie/rules"})
			return `{"mode":"add","title":"movie:438631","folder":"` + folder + `","rules":"` + rules + `"}`
		}},
		{"release block", route.KindReleaseBlock, func(r *rig) string {
			h, _ := r.cat.IDs().Put(idmap.Target{Kind: idmap.Release, ID: 1001, Scope: "movie:438631"})
			return `{"release":"` + h + `"}`
		}},
		{"release pick in a download scope", route.KindReleasePick, func(r *rig) string {
			h, _ := r.cat.IDs().Put(idmap.Target{Kind: idmap.Release, ID: 1001, Scope: "download/" + r.cfg.DownloadIDs(24)})
			return `{"release":"` + h + `"}`
		}},
		{"download action", route.KindDownloadAction, func(r *rig) string {
			return `{"id":"` + r.cfg.DownloadIDs(30) + `","action":"pause"}`
		}},
	}
	for _, f := range families {
		t.Run(f.name, func(t *testing.T) {
			r := newWriteRig(t, everything)
			r.scriptRequest()
			r.scriptReleases()
			r.scriptDownloads()
			r.up.set("/api/v1/hidden", reply{status: 200, body: `{}`})
			for i := 0; i < writeBurst; i++ { // a hide reads nothing first: it only spends the bucket
				a := r.cat.Write(context.Background(), route.KindTitleHide, writeFields(t, fmt.Sprintf(`{"title":"movie:%d"}`, 9000+i)))
				if a.Status != 200 {
					t.Fatalf("hide %d: %d", i, a.Status)
				}
			}
			body := f.body(r)
			calls := r.up.total()
			a := r.cat.Write(context.Background(), f.kind, writeFields(t, body))
			wantCode(t, a, 429, "rate_limited")
			if r.up.total() != calls {
				t.Fatalf("refused 429 after %d upstream calls: %v", r.up.total()-calls, r.up.callList()[calls:])
			}
		})
	}
}

// The release search bucket (3, 1 every 10 s) is taken before the scope's lookup: a fourth search
// at one instant, on another title, is refused with no upstream call.
func TestReleaseSearchLimitBeforeScopeRead(t *testing.T) {
	r := newWriteRig(t, everything)
	for n := 1; n <= 4; n++ {
		r.up.set(fmt.Sprintf("/api/v1/titles/lookup?term=tmdb:%d", n), reply{status: 200,
			body: fmt.Sprintf(`{"movies":[{"ids":{"tmdb":"%d"},"title_id":%d}]}`, n, n)})
		r.up.set(fmt.Sprintf("/api/v1/titles/%d/search", n), reply{status: 202, body: `{}`})
	}
	for n := 1; n <= searchBurst; n++ {
		a := r.cat.Write(context.Background(), route.KindReleaseSearch, writeFields(t, fmt.Sprintf(`{"scope":"movie:%d"}`, n)))
		if a.Status != 200 {
			t.Fatalf("search %d: %d", n, a.Status)
		}
	}
	calls := r.up.total()
	a := r.cat.Write(context.Background(), route.KindReleaseSearch, writeFields(t, `{"scope":"movie:4"}`))
	wantCode(t, a, 429, "rate_limited")
	if r.up.total() != calls {
		t.Fatalf("refused 429 after %d upstream calls: %v", r.up.total()-calls, r.up.callList()[calls:])
	}
	r.clk.Advance(10 * time.Second) // refilled: answered again
	if a := r.cat.Write(context.Background(), route.KindReleaseSearch, writeFields(t, `{"scope":"movie:4"}`)); a.Status != 200 {
		t.Fatalf("after refill: %d", a.Status)
	}
}

// Still at most one release search in flight per title, whatever scope names it: two seasons of
// one show resolve to one Library title.
func TestReleaseSearchOnePerTitle(t *testing.T) {
	r := newWriteRig(t, everything)
	r.up.set(relShowLookup, reply{status: 200, body: `{"shows":[{"ids":{"tmdb":"90228"},"title_id":66}]}`})
	r.up.starts = make(chan string, 64)
	hold := make(chan struct{})
	r.up.set("/api/v1/titles/66/search", reply{status: 202, body: `{}`, hold: hold})
	done := make(chan Answer, 1)
	go func() {
		done <- r.cat.Write(context.Background(), route.KindReleaseSearch, writeFields(t, `{"scope":"show:90228/season/0"}`))
	}()
	for uri := r.up.started(t); uri != "/api/v1/titles/66/search"; uri = r.up.started(t) {
	}
	a := r.cat.Write(context.Background(), route.KindReleaseSearch, writeFields(t, `{"scope":"show:90228/season/1"}`))
	wantCode(t, a, 429, "rate_limited")
	close(hold)
	if a := <-done; a.Status != 200 {
		t.Fatalf("first search: %d", a.Status)
	}
	if n := r.up.count("/api/v1/titles/66/search"); n != 1 {
		t.Fatalf("searches sent %d", n)
	}
}

// Still at most one write in flight per target: a second delete of a title whose first delete is
// still reading is refused at once, with no upstream call; another title is still admitted.
func TestWriteOnePerTargetBeforeReads(t *testing.T) {
	r := newWriteRig(t, everything)
	r.up.starts = make(chan string, 64)
	hold := make(chan struct{})
	r.up.set(reqLookup, reply{status: 200, body: `{"movies":[{"ids":{"tmdb":"438631"},"title_id":9}]}`, hold: hold})
	r.up.set("/api/v1/titles/9/delete", reply{status: 200, body: `{"held":[],"kept":[]}`})
	r.up.set("/api/v1/titles/lookup?term=tmdb:7", reply{status: 200, body: `{"movies":[{"ids":{"tmdb":"7"},"title_id":7}]}`})
	r.up.set("/api/v1/titles/7/delete", reply{status: 200, body: `{"held":[],"kept":[]}`})
	done := make(chan Answer, 1)
	go func() {
		done <- r.cat.Write(context.Background(), route.KindTitleDelete, writeFields(t, `{"title":"movie:438631"}`))
	}()
	if uri := r.up.started(t); uri != reqLookup {
		t.Fatalf("first call %q", uri)
	}
	calls := r.up.total()
	wantCode(t, r.cat.Write(context.Background(), route.KindTitleDelete, writeFields(t, `{"title":"movie:438631"}`)), 429, "rate_limited")
	if r.up.total() != calls {
		t.Fatalf("same-target refusal made %d upstream calls", r.up.total()-calls)
	}
	if a := r.cat.Write(context.Background(), route.KindTitleDelete, writeFields(t, `{"title":"movie:7"}`)); a.Status != 200 {
		t.Fatalf("other title: %d", a.Status)
	}
	close(hold)
	if a := <-done; a.Status != 200 {
		t.Fatalf("first delete: %d", a.Status)
	}
}

// Carried low 2 (actions.v2 title delete): active_downloads passes the plan's count of downloads
// left in the Downloader through to the state, as an integer 0 to 1000 (the schema's range). Any
// other value, or none, leaves it out: the key is optional and nothing else is guessed.
func TestTitleDeleteActiveDownloads(t *testing.T) {
	for _, x := range []struct {
		upstream, want string // want "" means absent
	}{
		{`,"active_downloads":2`, "2"},
		{`,"active_downloads":0`, "0"},
		{`,"active_downloads":1000`, "1000"},
		{``, ""},
		{`,"active_downloads":null`, ""},
		{`,"active_downloads":1001`, ""},
		{`,"active_downloads":-1`, ""},
		{`,"active_downloads":1.5`, ""},
		{`,"active_downloads":1e2`, ""},
		{`,"active_downloads":"2"`, ""},
		{`,"active_downloads":[2]`, ""},
	} {
		t.Run(x.upstream, func(t *testing.T) {
			r := newWriteRig(t, everything)
			r.up.set(reqLookup, reply{status: 200, body: `{"movies":[{"ids":{"tmdb":"438631"},"title_id":9}]}`})
			r.up.set("/api/v1/titles/9/delete", reply{status: 200,
				body: `{"held":[{"path":"/data/a.mkv"}],"kept":[]` + x.upstream + `}`})
			a := r.cat.Write(context.Background(), route.KindTitleDelete, writeFields(t, `{"title":"movie:438631"}`))
			if a.Status != 200 {
				t.Fatalf("status %d", a.Status)
			}
			var env struct {
				State map[string]json.RawMessage `json:"state"`
			}
			if err := json.Unmarshal(a.Body, &env); err != nil {
				t.Fatal(err)
			}
			got, ok := env.State["active_downloads"]
			switch {
			case x.want == "" && ok:
				t.Fatalf("active_downloads %s sent for upstream %q: %s", got, x.upstream, a.Body)
			case x.want != "" && string(got) != x.want:
				t.Fatalf("active_downloads %q, want %s: %s", got, x.want, a.Body)
			}
			if string(env.State["files"]) != `"held"` || len(env.State) > 4 {
				t.Fatalf("state %s", a.Body)
			}
		})
	}
}
