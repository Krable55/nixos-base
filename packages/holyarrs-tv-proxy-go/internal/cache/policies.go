package cache

import "time"

// The tiers and bounds of the Python proxy's caches (proxy.py, search.py).
var (
	// HomePolicy serves home parts, browse pages and title pages.
	HomePolicy = Policy{Fresh: 120 * time.Second, Stale: 24 * time.Hour, Timeout: 5 * time.Second}
	// SearchPolicy serves search lookups: queries are rarely repeated.
	SearchPolicy = Policy{Fresh: 300 * time.Second, Stale: time.Hour, Timeout: 5 * time.Second}
	// ShelfPolicy serves the Library people shelf, whose call may outlast a request.
	ShelfPolicy = Policy{Fresh: 300 * time.Second, Stale: time.Hour, Timeout: 60 * time.Second}
	// DownloadsLivePolicy serves the download queue, which changes by the second.
	DownloadsLivePolicy = Policy{Fresh: 5 * time.Second, Stale: 120 * time.Second, Timeout: 5 * time.Second}
	// DownloadsSlowPolicy serves posters and free space, which rarely change.
	DownloadsSlowPolicy = Policy{Fresh: 300 * time.Second, Stale: 24 * time.Hour, Timeout: 5 * time.Second}
)

// Entry bounds of the Python proxy's caches, one Cache each so one view cannot evict another's parts.
const (
	HomeEntries          = 512
	BrowseEntries        = 64
	TitleEntries         = 128
	SearchEntries        = 256
	ShelfEntries         = 1
	DownloadsLiveEntries = 1
	DownloadsSlowEntries = 2
)
