package catalog

import (
	"time"

	"holyarrs-tv-proxy-go/internal/cache"
	"holyarrs-tv-proxy-go/internal/upstream"
)

// part names a cache partition.
type part int

const (
	partHome            part = iota // explore head/tail/strip/top and the v1 rows
	partBrowse                      // browse category/genre/index/section, new and new rows
	partSearch                      // title, show and people lookups
	partShelf                       // the Library people shelf
	partTitle                       // title pages and seasons
	partDownloadsLive               // the downloads view
	partDownloadsSlow               // posters and free space
	partRequest                     // request.v2: title lookups, folders, pick rules, title defaults
	partReleases                    // releases.v2: release lists
	partDownloadsTitle              // G-05: shown download rows' title mappings (writes on only)
	partLibraryRecent               // library.v2: the count and the newest movies
	partLibraryContinue             // library.v2: the resumable movies
	partLibraryItem                 // library.v2: one movie, never kept
	partCount
)

// origin is the upstream, and so the credential, a partition reads with. The zero origin is none: New
// refuses a partition that does not say which it is.
type origin uint8

const (
	noOrigin origin = iota
	holyArrs
	mediaServer
)

// partition is the client, tiers and size of one cache partition (Python make_server). A partition
// with no Fresh time keeps nothing: its answers go to the request that asked and to no other.
type partition struct {
	name    string
	origin  origin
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

// partitions is plan §3.7, and the only place that says which client a partition uses: New gives each
// store that one client, and partLoad has no other. The flight timeout is also the upstream call's
// timeout.
var partitions = [partCount]partition{
	partHome:          {"home", holyArrs, cache.Policy{Fresh: 120 * second, Stale: 24 * hour, Timeout: 5 * second}, 512},
	partBrowse:        {"browse", holyArrs, cache.Policy{Fresh: 120 * second, Stale: 24 * hour, Timeout: 5 * second}, 64},
	partSearch:        {"search", holyArrs, cache.Policy{Fresh: 300 * second, Stale: hour, Timeout: 5 * second}, 256},
	partShelf:         {"shelf", holyArrs, cache.Policy{Fresh: 300 * second, Stale: hour, Timeout: 60 * second}, 1},
	partTitle:         {"title", holyArrs, cache.Policy{Fresh: 120 * second, Stale: 24 * hour, Timeout: 5 * second}, 128},
	partDownloadsLive: {"downloads-live", holyArrs, cache.Policy{Fresh: 5 * second, Stale: 120 * second, Timeout: 5 * second}, 1},
	partDownloadsSlow: {"downloads-slow", holyArrs, cache.Policy{Fresh: 300 * second, Stale: 24 * hour, Timeout: 5 * second}, 2},
	// Write panels show what the key may do now: briefly fresh, never served stale.
	partRequest: {"request", holyArrs, cache.Policy{Fresh: requestFresh, Stale: 0, Timeout: 5 * second}, 64},
	// Polled every 2 s while a search builds: at most one upstream call each 2 s per scope.
	partReleases: {"releases", holyArrs, cache.Policy{Fresh: releasesFresh, Stale: 0, Timeout: 5 * second}, 32},
	// G-05: a HolyArrs title's kind and tmdb id barely change. Room for every shown row (at most 70).
	partDownloadsTitle: {"downloads-title", holyArrs, cache.Policy{Fresh: 24 * hour, Stale: 7 * 24 * hour, Timeout: 5 * second}, 128},
	// library.v2 Freshness. The gate resolves one user, so each list part is one entry.
	partLibraryRecent:   {"library-recent", mediaServer, cache.Policy{Fresh: 120 * second, Stale: 24 * hour, Timeout: 5 * second}, 1},
	partLibraryContinue: {"library-continue", mediaServer, cache.Policy{Fresh: 5 * second, Stale: 0, Timeout: 5 * second}, 1},
	partLibraryItem:     {"library-item", mediaServer, cache.Policy{Fresh: 0, Stale: 0, Timeout: 5 * second}, 1},
}

// store is one built partition.
type store struct {
	spec  partition
	up    *upstream.Client // spec.origin's; nil for the media server when none is configured
	cache *cache.Cache[any]
}
