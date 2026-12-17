package catalog

import (
	"context"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/views"
)

func (r *rig) scriptDownloads() (live views.Spec, slow []views.Spec) {
	live = views.DownloadsLiveSpecs(r.cfg.DownloadIDs)[0]
	slow = views.DownloadsSlowSpecs()
	r.up.set(live.Path, reply{status: 200, body: fixture(r.t, "downloads/view_mixed.json", nil)})
	r.up.set(slow[0].Path, reply{status: 200, body: fixture(r.t, "downloads/titles_mixed.json", nil)})
	r.up.set(slow[1].Path, reply{status: 200, body: fixture(r.t, "downloads/clients.json", nil)})
	return
}

const dlTarget = "/tv/v2/downloads?type=all"

func TestDownloadsPartitions(t *testing.T) {
	r := newRig(t)
	live, slow := r.scriptDownloads()
	r.wantSource(dlTarget, "live", "")
	if !r.cat.parts[partDownloadsLive].cache.Has(live.Name) {
		t.Fatal("view not in the live partition")
	}
	for _, s := range slow {
		if !r.cat.parts[partDownloadsSlow].cache.Has(s.Name) {
			t.Fatalf("%q not in the slow partition", s.Name)
		}
	}
	// Live is fresh for 5 s, slow for 300 s.
	r.clk.Advance(5*time.Second - time.Nanosecond)
	r.wantStatus(dlTarget, 200)
	if r.up.count(live.Path) != 1 {
		t.Fatal("live refetched while fresh")
	}
	r.clk.Advance(time.Nanosecond)
	r.wantStatus(dlTarget, 200)
	if r.up.count(live.Path) != 2 || r.up.count(slow[0].Path) != 1 || r.up.count(slow[1].Path) != 1 {
		t.Fatalf("calls %v", r.up.callList())
	}
	// Live stale for 120 s after that.
	r.clk.Advance(5 * time.Second)
	r.up.set(live.Path, reply{status: 500})
	r.wantSource(dlTarget, "stale", "")
	r.clk.Advance(121 * time.Second)
	r.wantStatus(dlTarget, 503)
}

func TestDownloadsSlowMissingIsPartial(t *testing.T) {
	r := newRig(t)
	live, slow := r.scriptDownloads()
	r.up.set(slow[1].Path, reply{status: 404})
	r.wantSource(dlTarget, "partial", "")
	r.up.set(live.Path, reply{status: 404}) // plain: an outage, not a 404
	r.clk.Advance(5 * time.Second)
	r.clk.Advance(121 * time.Second)
	r.wantStatus(dlTarget, 503)
}

// The live and slow partitions are read together.
func TestDownloadsConcurrent(t *testing.T) {
	r := newRig(t)
	live, slow := r.scriptDownloads()
	hold := make(chan struct{})
	r.up.set(slow[0].Path, reply{status: 200, body: fixture(t, "downloads/titles_mixed.json", nil), hold: hold})
	r.up.starts = make(chan string, 8)
	ch := r.askAsync(context.Background(), dlTarget)
	seen := map[string]bool{}
	for len(seen) < 3 {
		seen[r.up.started(t)] = true
	}
	if !seen[live.Path] {
		t.Fatalf("live not read while slow held: %v", seen)
	}
	close(hold)
	if a := <-ch; a.Status != 200 {
		t.Fatalf("status %d", a.Status)
	}
}

func TestDeadlinesDownloads(t *testing.T) {
	checkDeadline(t, dlTarget, 5*time.Second, 503)
	checkDeadline(t, "/tv/v2/downloads?type=shows", 5*time.Second, 503)
}
