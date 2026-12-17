package cache

import (
	"testing"
	"time"
)

// The tiers and bounds of proxy.py and search.py, pinned.
func TestPythonTiersArePinned(t *testing.T) {
	s := time.Second
	cases := []struct {
		name    string
		got     Policy
		entries int
		want    Policy
		wantN   int
	}{
		{"home", HomePolicy, HomeEntries, Policy{120 * s, 24 * 3600 * s, 5 * s}, 512},
		{"browse", HomePolicy, BrowseEntries, Policy{120 * s, 24 * 3600 * s, 5 * s}, 64},
		{"title", HomePolicy, TitleEntries, Policy{120 * s, 24 * 3600 * s, 5 * s}, 128},
		{"search", SearchPolicy, SearchEntries, Policy{300 * s, 3600 * s, 5 * s}, 256},
		{"shelf", ShelfPolicy, ShelfEntries, Policy{300 * s, 3600 * s, 60 * s}, 1},
		{"downloads live", DownloadsLivePolicy, DownloadsLiveEntries, Policy{5 * s, 120 * s, 5 * s}, 1},
		{"downloads slow", DownloadsSlowPolicy, DownloadsSlowEntries, Policy{300 * s, 24 * 3600 * s, 5 * s}, 2},
	}
	for _, tc := range cases {
		if tc.got != tc.want || tc.entries != tc.wantN {
			t.Errorf("%s: %+v / %d, want %+v / %d", tc.name, tc.got, tc.entries, tc.want, tc.wantN)
		}
	}
}
