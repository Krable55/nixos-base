package catalog

import (
	"strings"
	"sync"

	"holyarrs-tv-proxy-go/internal/ratelimit"
)

// Write-side cache invalidation (pairing.v2: after any success the proxy drops its cached
// downloads view part, the affected title's parts and that title's release lists, so the TV's next
// read is live). The cache has no eviction call, so a drop moves the affected keys to a new epoch:
// a dropped part's key gains a suffix no earlier read used, its old entry is never read again and
// ages out of the LRU, and a flight that started before the drop publishes only under the old key.
// With no drop yet every key is the part's plain name, as before writes existed.

// epochSep joins a part name and its epoch in a cache key; no part name holds it.
const epochSep = "\x00"

// titleEpochsKept bounds the per-title epochs; past it they are forgotten and every title part
// moves to a new partition epoch instead, which is still a key no earlier read used.
const titleEpochsKept = 4096

type epochs struct {
	mu    sync.Mutex
	gen   uint64            // every epoch value ever handed out is a fresh gen
	part  [partCount]uint64 // partition-wide epochs
	title map[string]uint64 // by title token: "kind:tmdb" (request partition) and its title digest
}

// suffix is the epoch part of the cache key of name in partition p; "" while nothing was dropped.
func (e *epochs) suffix(p part, name string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	pe, te := e.part[p], uint64(0)
	if tok := titleToken(p, name); tok != "" {
		te = e.title[tok]
	}
	if pe == 0 && te == 0 {
		return ""
	}
	return epochSep + itoa(pe) + "." + itoa(te)
}

func itoa(n uint64) string {
	var b [20]byte
	i := len(b)
	for {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
		if n == 0 {
			return string(b[i:])
		}
	}
}

// titleToken is the title a part of p belongs to: the request lookup and follow parts end in
// "kind:tmdb"; a title or season part ends in its keyed title digest.
func titleToken(p part, name string) string {
	switch p {
	case partRequest:
		for _, prefix := range []string{"request lookup ", "request follow "} {
			if rest, ok := strings.CutPrefix(name, prefix); ok {
				return rest
			}
		}
	case partTitle:
		if i := strings.LastIndexByte(name, ' '); i >= 0 {
			return name[i+1:]
		}
	}
	return ""
}

func (e *epochs) bumpParts(ps ...part) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, p := range ps {
		e.gen++
		e.part[p] = e.gen
	}
}

func (e *epochs) bumpTitle(tokens ...string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.title == nil || len(e.title)+len(tokens) > titleEpochsKept {
		e.title = map[string]uint64{}
		e.gen++
		e.part[partTitle], e.part[partRequest] = e.gen, e.gen
	}
	e.gen++
	for _, t := range tokens {
		e.title[t] = e.gen
	}
}

// cacheKey is the cache key of part name in p now.
func (c *Catalog) cacheKey(p part, name string) string { return name + c.epochs.suffix(p, name) }

// partName is the part name of a cache key.
func partName(key string) string {
	name, _, _ := strings.Cut(key, epochSep)
	return name
}

// drop is what a successful write invalidates.
type drop struct {
	downloads, releases bool
	title               string // "kind:tmdb", or ""
	titles              bool   // every title's parts: the title is known only by its HolyArrs id
}

var (
	dropDownloads = drop{downloads: true}
	dropReleases  = drop{releases: true}
	dropTitles    = drop{titles: true}
)

func dropTitle(kind, tmdb string) drop { return drop{title: kind + ":" + tmdb} }

func (c *Catalog) drop(ds ...drop) {
	for _, d := range ds {
		if d.downloads {
			c.epochs.bumpParts(partDownloadsLive)
		}
		if d.releases {
			c.epochs.bumpParts(partReleases)
		}
		if d.titles {
			c.epochs.bumpParts(partTitle, partRequest)
		}
		if d.title != "" {
			kind, tmdb, _ := strings.Cut(d.title, ":")
			c.epochs.bumpTitle(d.title, titleToken(partTitle, c.cfg.TitleLabel("page", kind, tmdb)))
		}
	}
}

// Write limits (pairing.v2): writes share a bucket of 6 refilled 1 every 6 s, at most 2 in flight
// and at most 1 in flight per target; release searches have their own bucket of 3 refilled 1
// every 10 s and at most 1 in flight per title.
const (
	writeBurst, writeRefill, writeInFlight = 6, 1.0 / 6, 2
	searchBurst, searchRefill              = 3, 1.0 / 10
)

type writeLimiter struct {
	bucket *ratelimit.Bucket
	slots  *ratelimit.Slots // nil: no cap across targets

	mu   sync.Mutex
	busy map[string]bool
}

func newWriteLimiter(burst int, refill float64, inFlight int, c *Catalog) *writeLimiter {
	l := &writeLimiter{bucket: ratelimit.NewBucket(burst, refill, c.cfg.Clock.Mono), busy: map[string]bool{}}
	if inFlight > 0 {
		l.slots = ratelimit.NewSlots(inFlight)
	}
	return l
}

// acquire takes target's in-flight place, a shared slot and a token, in that order, spending
// nothing on a refusal. release gives back the place and the slot. A write acquires before its
// first upstream call, prerequisite reads included (pairing.v2 rule 10).
func (l *writeLimiter) acquire(target string) (release func(), ok bool) {
	free, ok := l.hold(target)
	if !ok {
		return nil, false
	}
	if l.slots != nil && !l.slots.TryAcquire() {
		free()
		return nil, false
	}
	if !l.bucket.Take() {
		if l.slots != nil {
			l.slots.Release()
		}
		free()
		return nil, false
	}
	return func() {
		if l.slots != nil {
			l.slots.Release()
		}
		free()
	}, true
}

// hold takes only target's in-flight place: no slot and no token. It is for a target known only
// after the reads an acquire already paid for (a release search's Library title).
func (l *writeLimiter) hold(target string) (release func(), ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.busy[target] {
		return nil, false
	}
	l.busy[target] = true
	return func() {
		l.mu.Lock()
		delete(l.busy, target)
		l.mu.Unlock()
	}, true
}
