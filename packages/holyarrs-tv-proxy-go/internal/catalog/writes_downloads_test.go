package catalog

import (
	"context"
	"strings"
	"testing"

	"holyarrs-tv-proxy-go/internal/idmap"
	"holyarrs-tv-proxy-go/internal/route"
	"holyarrs-tv-proxy-go/internal/upstream"
	"holyarrs-tv-proxy-go/internal/views"
)

// newWriteRig is newRig with writes on and the given capability.
func newWriteRig(t testing.TB, allowed func(string) bool) *rig {
	t.Helper()
	r := &rig{t: t, clk: newClock(), up: newUp(t), log: &logs{}}
	r.cfg = testConfig(t, r.clk, r.up, r.log)
	r.cfg.Writes, r.cfg.Allowed = true, allowed
	r.cfg.WriteKey = upstream.NewWriteKey(func() string { return testKey })
	ids, err := idmap.New(idmap.Config{Now: r.clk.Mono})
	if err != nil {
		t.Fatal(err)
	}
	r.cfg.IDs = ids
	r.cfg.DownloadIDs = func(n int64) string {
		h, _ := ids.Put(idmap.Target{Kind: idmap.Download, ID: n, Scope: DownloadScope})
		return h
	}
	cat, err := New(r.cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	r.cat = cat
	t.Cleanup(cat.Close)
	return r
}

func everything(string) bool { return true }

// Writes on: attention_count and every item's actions; writes off: neither (the read page).
func TestDownloadsWritesExtensions(t *testing.T) {
	on := newWriteRig(t, everything)
	on.scriptDownloads()
	body := string(on.wantStatus(dlTarget, 200).Body)
	if !strings.Contains(body, `"attention_count":`) || !strings.Contains(body, `"actions":[`) {
		t.Fatalf("writes on, extensions missing: %s", body)
	}
	off := newRig(t)
	off.scriptDownloads()
	body = string(off.wantStatus(dlTarget, 200).Body)
	if strings.Contains(body, "attention_count") || strings.Contains(body, "actions") {
		t.Fatalf("writes off, extensions sent: %s", body)
	}
}

// Writes on with no capability known: every row is read only, but the page is the write page.
func TestDownloadsWritesNothingAllowed(t *testing.T) {
	r := newWriteRig(t, nil)
	r.scriptDownloads()
	body := string(r.wantStatus(dlTarget, 200).Body)
	if !strings.Contains(body, `"attention_count":`) {
		t.Fatalf("no attention_count: %s", body)
	}
	for _, a := range []string{"pause", "resume", "search", "choose", "cancel", "remove"} {
		if strings.Contains(body, `"`+a+`"`) {
			t.Fatalf("action %q listed with nothing allowed: %s", a, body)
		}
	}
}

// Review N-L1: with the all-or-nothing gate closed (no capability known, or every probe refused),
// every download action is 403 not_allowed before the row is read: no upstream call at all, and the
// write bucket is left untouched.
func TestDownloadActionClosedGateNoUpstream(t *testing.T) {
	for name, allowed := range map[string]func(string) bool{"unknown": nil, "refused": func(string) bool { return false }} {
		for action := range views.DownloadWriteActions {
			t.Run(name+"/"+action, func(t *testing.T) {
				r := newWriteRig(t, allowed)
				r.scriptDownloads()
				for _, row := range []int64{30, 24} { // an active row and a Review row
					a := r.cat.Write(context.Background(), route.KindDownloadAction,
						writeFields(t, `{"id":"`+r.cfg.DownloadIDs(row)+`","action":"`+action+`"}`))
					wantCode(t, a, 403, "not_allowed")
				}
				if r.up.total() != 0 {
					t.Fatalf("upstream calls during refused writes: %v", r.up.callList())
				}
				if !r.cat.writeLim.bucket.Take() {
					t.Fatal("a refused write spent the write bucket")
				}
			})
		}
	}
}

// Carried low 1 (pairing.v2 success envelope): after a proven download action success the
// affected title's parts are dropped too, not only Downloads and release lists. The downloads view
// names a row's title by its HolyArrs id only, never by kind:tmdb, so every title's parts move to a
// new epoch: the next title page and title-actions reads are live. A failed write drops nothing.
func TestDownloadActionDropsTitleParts(t *testing.T) {
	r := newWriteRig(t, everything)
	r.scriptDownloads()
	specs := r.scriptMovie501()
	readFamilies[0].script(r, 7)
	actions, lookup := readFamilies[0].target(7), "/api/v1/titles/lookup?term=tmdb:7"
	r.wantStatus("/tv/v2/title/movie:501", 200)
	r.wantStatus(actions, 200)
	pause := func(status int) Answer {
		r.up.set("/api/v1/downloads/30/pause", reply{status: status, body: `{"ok":true}`})
		return r.cat.Write(context.Background(), route.KindDownloadAction,
			writeFields(t, `{"id":"`+r.cfg.DownloadIDs(30)+`","action":"pause"}`))
	}
	if a := pause(500); a.Status != 503 {
		t.Fatalf("failed pause: %d", a.Status)
	}
	r.wantStatus("/tv/v2/title/movie:501", 200)
	r.wantStatus(actions, 200)
	if p, l := r.up.count(specs[0].Path), r.up.count(lookup); p != 1 || l != 1 {
		t.Fatalf("a failed write dropped title parts: page reads %d, lookups %d", p, l)
	}
	if a := pause(200); a.Status != 200 {
		t.Fatalf("pause: %d %s", a.Status, a.Body)
	}
	r.wantStatus("/tv/v2/title/movie:501", 200)
	r.wantStatus(actions, 200)
	if p, l := r.up.count(specs[0].Path), r.up.count(lookup); p != 2 || l != 2 {
		t.Fatalf("after a success the title parts were served from cache: page reads %d, lookups %d", p, l)
	}
}
