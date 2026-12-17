package catalog

import (
	"time"

	"holyarrs-tv-proxy-go/internal/cache"
)

// part names a cache partition.
type part int

const (
	partHome           part = iota // explore head/tail/strip/top and the v1 rows
	partBrowse                     // browse category/genre/index/section, new and new rows
	partSearch                     // title, show and people lookups
	partShelf                      // the Library people shelf
	partTitle                      // title pages and seasons
	partDownloadsLive              // the downloads view
	partDownloadsSlow              // posters and free space
	partRequest                    // request.v2: title lookups, folders, pick rules, title defaults
	partReleases                   // releases.v2: release lists
	partDownloadsTitle             // G-05: shown download rows' title mappings (writes on only)
	partCount
)

// partition is the tiers and size of one cache partition (Python make_server).
type partition struct {
	name    string
	policy  cache.Policy
	entries int
}

// releasesFresh is how long a release list is served without a call (releases.v2: 2 s).
const releasesFresh = 2 * time.Second

// requestFresh is how long a request-panel or lookup part is served without a call.
const requestFresh = 5 * time.Second

const (
	second = time.Second
	hour   = time.Hour
)

// partitions is plan §3.7. The flight timeout is also the upstream call's timeout.
var partitions = [partCount]partition{
	partHome:          {"home", cache.Policy{Fresh: 120 * second, Stale: 24 * hour, Timeout: 5 * second}, 512},
	partBrowse:        {"browse", cache.Policy{Fresh: 120 * second, Stale: 24 * hour, Timeout: 5 * second}, 64},
	partSearch:        {"search", cache.Policy{Fresh: 300 * second, Stale: hour, Timeout: 5 * second}, 256},
	partShelf:         {"shelf", cache.Policy{Fresh: 300 * second, Stale: hour, Timeout: 60 * second}, 1},
	partTitle:         {"title", cache.Policy{Fresh: 120 * second, Stale: 24 * hour, Timeout: 5 * second}, 128},
	partDownloadsLive: {"downloads-live", cache.Policy{Fresh: 5 * second, Stale: 120 * second, Timeout: 5 * second}, 1},
	partDownloadsSlow: {"downloads-slow", cache.Policy{Fresh: 300 * second, Stale: 24 * hour, Timeout: 5 * second}, 2},
	// Write panels show what the key may do now: briefly fresh, never served stale.
	partRequest: {"request", cache.Policy{Fresh: requestFresh, Stale: 0, Timeout: 5 * second}, 64},
	// Polled every 2 s while a search builds: at most one upstream call each 2 s per scope.
	partReleases: {"releases", cache.Policy{Fresh: releasesFresh, Stale: 0, Timeout: 5 * second}, 32},
	// G-05: a HolyArrs title's kind and tmdb id barely change. Room for every shown row (at most 70).
	partDownloadsTitle: {"downloads-title", cache.Policy{Fresh: 24 * hour, Stale: 7 * 24 * hour, Timeout: 5 * second}, 128},
}

// store is one built partition.
type store struct {
	spec  partition
	cache *cache.Cache[any]
}
