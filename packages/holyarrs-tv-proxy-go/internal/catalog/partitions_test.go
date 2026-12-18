package catalog

import (
	"errors"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/cache"
)

// C2: the partition table equals plan §3.7 (Python make_server) exactly.
func TestPartitionTablePinned(t *testing.T) {
	s, h := time.Second, time.Hour
	want := [partCount]partition{
		partHome:          {"home", holyArrs, cache.Policy{Fresh: 120 * s, Stale: 24 * h, Timeout: 5 * s}, 512},
		partBrowse:        {"browse", holyArrs, cache.Policy{Fresh: 120 * s, Stale: 24 * h, Timeout: 5 * s}, 64},
		partSearch:        {"search", holyArrs, cache.Policy{Fresh: 300 * s, Stale: 1 * h, Timeout: 5 * s}, 256},
		partShelf:         {"shelf", holyArrs, cache.Policy{Fresh: 300 * s, Stale: 1 * h, Timeout: 60 * s}, 1},
		partTitle:         {"title", holyArrs, cache.Policy{Fresh: 120 * s, Stale: 24 * h, Timeout: 5 * s}, 128},
		partDownloadsLive: {"downloads-live", holyArrs, cache.Policy{Fresh: 5 * s, Stale: 120 * s, Timeout: 5 * s}, 1},
		partDownloadsSlow: {"downloads-slow", holyArrs, cache.Policy{Fresh: 300 * s, Stale: 24 * h, Timeout: 5 * s}, 2},
		// Write-rollout reads (request.v2, releases.v2): briefly fresh, never stale.
		partRequest:  {"request", holyArrs, cache.Policy{Fresh: 5 * s, Stale: 0, Timeout: 5 * s}, 64},
		partReleases: {"releases", holyArrs, cache.Policy{Fresh: 2 * s, Stale: 0, Timeout: 5 * s}, 32},
		// G-05: shown download rows' title mappings (writes on only).
		partDownloadsTitle: {"downloads-title", holyArrs, cache.Policy{Fresh: 24 * h, Stale: 7 * 24 * h, Timeout: 5 * s}, 128},
		// library.v2 Freshness: the only parts read from the media server.
		partLibraryRecent:   {"library-recent", mediaServer, cache.Policy{Fresh: 120 * s, Stale: 24 * h, Timeout: 5 * s}, 1},
		partLibraryContinue: {"library-continue", mediaServer, cache.Policy{Fresh: 5 * s, Stale: 0, Timeout: 5 * s}, 1},
		partLibraryItem:     {"library-item", mediaServer, cache.Policy{Fresh: 0, Stale: 0, Timeout: 5 * s}, 1},
	}
	if partitions != want {
		t.Fatalf("partitions = %+v\nwant %+v", partitions, want)
	}
}

func TestNewRefusesIncompleteConfig(t *testing.T) {
	r := &rig{t: t, clk: newClock(), up: newUp(t), log: &logs{}}
	full := testConfig(t, r.clk, r.up, r.log)
	cases := map[string]func(*Config){
		"upstream":    func(c *Config) { c.Upstream = nil },
		"mono":        func(c *Config) { c.Clock.Mono = nil },
		"wall":        func(c *Config) { c.Clock.Wall = nil },
		"afterfunc":   func(c *Config) { c.Clock.AfterFunc = nil },
		"log":         func(c *Config) { c.Log = nil },
		"searchlabel": func(c *Config) { c.SearchLabel = nil },
		"titlelabel":  func(c *Config) { c.TitleLabel = nil },
		"downloadids": func(c *Config) { c.DownloadIDs = nil },
	}
	for name, mutate := range cases {
		cfg := full
		mutate(&cfg)
		cat, err := New(cfg)
		if !errors.Is(err, ErrConfig) || cat != nil {
			t.Errorf("%s: New = %v, %v; want nil, ErrConfig", name, cat, err)
		}
	}
	cat, err := New(full)
	if err != nil || cat == nil {
		t.Fatalf("full config: %v", err)
	}
	cat.Close()
	cat.Close() // idempotent
}

// Each partition is its own cache with its own policy and bound: built from the table.
func TestPartitionsBuiltFromTable(t *testing.T) {
	r := newRig(t)
	for p := part(0); p < partCount; p++ {
		got := r.cat.parts[p]
		if got == nil {
			t.Fatalf("partition %d missing", p)
		}
		if got.spec != partitions[p] {
			t.Errorf("partition %d spec = %+v", p, got.spec)
		}
		for q := part(0); q < p; q++ {
			if r.cat.parts[q].cache == got.cache {
				t.Errorf("partitions %d and %d share a cache", q, p)
			}
		}
	}
}
