package views

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"strconv"
	"time"
)

// The Downloads answer (downloads.v2), a port of downloads.py: HolyArrs' Downloads screen, read
// only, normalized and bounded for the TV. Three upstream reads feed it, in two cache partitions:
// the view (live: it changes by the second) and the Library's posters plus the Downloaders' free
// space (slow). Nothing private is sent: no release names, paths, hashes, trackers, Downloader
// names, kinds or ids, requesters, refusal reasons, HolyArrs ids or Downloader free text.

// DownloadsPath is the one downloads path. Its answers are never kept (no-store) and, like the
// other TV reads, readable by the TV page's Origin "null".
const DownloadsPath = "/tv/v2/downloads"

// DownloadsBytes is the cap of an encoded answer: below the TV's 32 KiB read cap.
const DownloadsBytes = 30 * 1024

var downloadsRoute = regexp.MustCompile(`^/tv/v2/downloads\?type=(all|movies|shows)\z`)

// DownloadsTarget is the type of a raw request target that is exactly a downloads target. Any other
// target is refused (the server words the refusal: 400 for this path with another query, else 404).
func DownloadsTarget(path string) (kind string, ok bool) {
	m := downloadsRoute.FindStringSubmatch(path)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// DownloadsCache is one cache partition: how long a part is fresh, how long after that a copy may
// still be served stale, and how many entries the partition holds.
type DownloadsCache struct {
	Fresh, Stale time.Duration
	Entries      int
}

// The two partitions, kept apart from every other view's cache so a TV left on Downloads cannot
// evict home's parts. DownloadsLive holds the view; DownloadsSlow the posters and free space.
var (
	DownloadsLive = DownloadsCache{Fresh: 5 * time.Second, Stale: 120 * time.Second, Entries: 1}
	DownloadsSlow = DownloadsCache{Fresh: 300 * time.Second, Stale: 24 * time.Hour, Entries: 2}
)

// DownloadIDs is a row's public id from its HolyArrs download id.
type DownloadIDs func(number int64) string

// NewDownloadIDs is downloads.Downloads.opaque: "dl-" and the first 16 hex digits of an
// HMAC-SHA256 of "download:<id>" under key. The key is new at each start; the ids are stable while
// the proxy runs. The function keeps its own copy of key.
func NewDownloadIDs(key []byte) DownloadIDs {
	key = append([]byte(nil), key...)
	return func(number int64) string {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte("download:" + strconv.FormatInt(number, 10)))
		return "dl-" + hex.EncodeToString(mac.Sum(nil))[:16]
	}
}

// Errors DownloadsPage returns before it reads anything.
var (
	// ErrNoDownloadIDs: no id function was given.
	ErrNoDownloadIDs = errors.New("views: no download ids")
	// ErrNoDownloadLoader: a partition's loader is missing.
	ErrNoDownloadLoader = errors.New("views: no download loader")
)

// DownloadsPage is Downloads.answer: it reads the slow partition (posters, free space) and the live
// one (the view) together, as Python's thread pool does, and builds the answer. Both loaders are
// called exactly once, each from its own goroutine, so they must be safe for concurrent use; they
// own the deadline, the caches and the upstream key. Without a view it is ErrUnavailable (503,
// contract.General); the slow parts only make the answer partial. The returned bytes are the body.
func DownloadsPage(kind string, ids DownloadIDs, live, slow Loader) (*DownloadsResponse, []byte, error) {
	return downloadsPage(kind, ids, live, slow, nil, nil)
}

// DownloadsPageActs is DownloadsPage with the write-rollout extensions (BuildDownloadsActs);
// allowed nil means writes are off.
func DownloadsPageActs(kind string, ids DownloadIDs, live, slow Loader, allowed Allowed) (*DownloadsResponse, []byte, error) {
	return downloadsPage(kind, ids, live, slow, allowed, nil)
}

// DownloadsPageGo is DownloadsPageActs that, writes on, also reads the shown rows' titles through
// titles after the view is read (BuildDownloadsGo). Writes off, titles is never called.
func DownloadsPageGo(kind string, ids DownloadIDs, live, slow Loader, titles DownloadTitles, allowed Allowed) (*DownloadsResponse, []byte, error) {
	return downloadsPage(kind, ids, live, slow, allowed, titles)
}

func downloadsPage(kind string, ids DownloadIDs, live, slow Loader, allowed Allowed, titles DownloadTitles) (*DownloadsResponse, []byte, error) {
	if _, ok := downloadKinds[kind]; !ok {
		return nil, nil, ErrBadType
	}
	if ids == nil {
		return nil, nil, ErrNoDownloadIDs
	}
	if live == nil || slow == nil {
		return nil, nil, ErrNoDownloadLoader
	}
	slowParts := make(chan map[string]Part, 1)
	go func() { slowParts <- slow(DownloadsSlowSpecs()) }()
	parts := map[string]Part{}
	for name, p := range live(DownloadsLiveSpecs(ids)) {
		parts[name] = p
	}
	for name, p := range <-slowParts {
		parts[name] = p
	}
	return buildDownloadsGo(kind, parts, DownloadsBytes, allowed, titles)
}
