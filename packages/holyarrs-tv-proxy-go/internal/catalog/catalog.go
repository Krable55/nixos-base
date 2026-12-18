// Package catalog serves the TV's JSON views from HolyArrs through bounded cache partitions:
// the Go form of the Python proxy's Catalog, Explore, NewPopular, Search, Titles and Downloads
// orchestration. It owns per-view deadlines, the search and title limits, the Absent/Unkept
// handling of parts and the mapping of view errors to HTTP statuses. It knows nothing of HTTP.
package catalog

import (
	"crypto/rand"
	"errors"
	"sync"

	"holyarrs-tv-proxy-go/internal/cache"
	"holyarrs-tv-proxy-go/internal/contract"
	"holyarrs-tv-proxy-go/internal/idmap"
	"holyarrs-tv-proxy-go/internal/upstream"
	"holyarrs-tv-proxy-go/internal/views"
)

// Level is the severity of a log line (Python's logging levels INFO, WARNING, ERROR).
type Level uint8

const (
	Info Level = iota
	Warning
	Error
)

// Config makes a Catalog. Every field is required.
type Config struct {
	Upstream    *upstream.Client
	Clock       cache.Clock // the one Mono/Wall/AfterFunc shared by caches, buckets and deadlines
	Log         func(level Level, msg string)
	SearchLabel views.SearchLabeler
	TitleLabel  views.TitleLabeler
	DownloadIDs views.DownloadIDs

	// Writes is writes.enable (pairing.v2): off, the write-rollout reads answer as if absent.
	Writes bool
	// Allowed is the capability probe reading by upstream-map entry; nil allows nothing.
	Allowed views.Allowed
	// GroupKey is the per-start release-group key (releases.v2 group_key); nil: New makes one.
	GroupKey views.GroupKeys
	// IDs is the process-local opaque handle map the write-rollout reads put op- and rl- handles
	// in (the Server's, shared with its writes). nil: New makes a private one.
	IDs *idmap.Map
	// WriteKey is the credential paired writes are sent with; the zero value makes every write an
	// outage (503) without a call.
	WriteKey upstream.WriteKey
	// Media is the media server the Library is read from. nil: not configured, and there is no Library.
	Media *MediaServer
}

// Answer is the reply to one view request.
type Answer struct {
	Status  int            // 200, or 400/403/404/410/429/500/501/503
	Body    []byte         // encoded 200 body
	Errors  contract.Table // table for a non-200: General, Search, Title, Releases or Library
	NoStore bool           // a new.v2 answer that may not be kept
}

// DownloadScope is the id-map scope of every dl- handle: a download id is global upstream.
const DownloadScope = ""

// ErrConfig is New's refusal of a Config with a missing field.
var ErrConfig = errors.New("catalog: incomplete config")

// Catalog is safe for concurrent use.
type Catalog struct {
	cfg   Config
	parts [partCount]*store
	once  sync.Once

	// titleLim is the one unauthenticated title budget: the title page and the title-scoped
	// write-rollout reads (request panel, release list, title actions) all draw on it.
	searchLim, titleLim *limiter

	library library

	epochs               epochs
	writeLim, searchWLim *writeLimiter

	// titleSlots are the places of the G-05 title reads in flight (downloadTitleSlots).
	titleSlots chan struct{}
}

// New makes a Catalog. It starts no goroutine and does no I/O.
func New(cfg Config) (*Catalog, error) {
	if cfg.Upstream == nil || cfg.Clock.Mono == nil || cfg.Clock.Wall == nil || cfg.Clock.AfterFunc == nil ||
		cfg.Log == nil || cfg.SearchLabel == nil || cfg.TitleLabel == nil || cfg.DownloadIDs == nil {
		return nil, ErrConfig
	}
	if cfg.IDs == nil {
		ids, err := idmap.New(idmap.Config{Now: cfg.Clock.Mono})
		if err != nil {
			return nil, ErrConfig
		}
		cfg.IDs = ids
	}
	if cfg.GroupKey == nil {
		var key [32]byte
		if _, err := rand.Read(key[:]); err != nil {
			return nil, ErrConfig
		}
		cfg.GroupKey = views.NewGroupKeys(key[:])
	}
	c := &Catalog{titleSlots: make(chan struct{}, downloadTitleSlots)}
	clients := map[origin]*upstream.Client{holyArrs: cfg.Upstream, mediaServer: nil}
	if m := cfg.Media; m != nil {
		if m.Client == nil || m.Gate == nil {
			return nil, ErrConfig
		}
		// Whatever key function the client came with, the Library is read with the gate's: the key the
		// round checked or none. The client as given is not kept.
		clients[mediaServer], c.library.gate = m.Client.WithKey(m.Gate.Key), m.Gate
		cfg.Media = nil
	}
	c.cfg = cfg
	for p := part(0); p < partCount; p++ {
		spec := partitions[p]
		up, ok := clients[spec.origin]
		if !ok {
			return nil, ErrConfig
		}
		c.parts[p] = &store{spec: spec, up: up, cache: cache.New[any](cache.Config{Policy: spec.policy, Entries: spec.entries,
			Clock: cfg.Clock, OnTimeout: c.timedOut})}
	}
	c.searchLim = newLimiter(searchCapacity, searchRate, searchSlots, c)
	c.titleLim = newLimiter(titleCapacity, titleRate, titleSlots, c)
	c.library.lim = newLimiter(libraryCapacity, libraryRate, librarySlots, c)
	c.writeLim = newWriteLimiter(writeBurst, writeRefill, writeInFlight, c)
	c.searchWLim = newWriteLimiter(searchBurst, searchRefill, 0, c)
	return c, nil
}

// timedOut logs a wait that ran out of time (Python Catalog.cached). key is a part name: a fixed
// label, a route-grammar id or a keyed digest, never a search term or a title.
func (c *Catalog) timedOut(key string) { c.cfg.Log(Warning, "upstream "+logName(key)+": timeout") }

// Close closes every partition and waits for its loaders. It is idempotent.
func (c *Catalog) Close() {
	c.once.Do(func() {
		for _, s := range c.parts {
			s.cache.Close()
		}
	})
	for _, s := range c.parts {
		s.cache.Wait()
	}
}

// allowed is the capability views list actions from: nil when writes are off, and a reading that
// allows nothing when no probe reading is configured.
func (c *Catalog) allowed() views.Allowed {
	switch {
	case !c.cfg.Writes:
		return nil
	case c.cfg.Allowed == nil:
		return func(string) bool { return false }
	}
	return c.cfg.Allowed
}

// IDs is the handle map the catalog's reads put handles in.
func (c *Catalog) IDs() *idmap.Map { return c.cfg.IDs }

// optionID is the op- handle of an upstream folder or pick-rules id bound to scope; "" if refused.
func (c *Catalog) optionID(id int64, scope string) string {
	h, err := c.cfg.IDs.Put(idmap.Target{Kind: idmap.Option, ID: id, Scope: scope})
	if err != nil {
		return ""
	}
	return h
}
