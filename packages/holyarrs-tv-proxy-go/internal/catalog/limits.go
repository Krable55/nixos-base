package catalog

import (
	"holyarrs-tv-proxy-go/internal/ratelimit"
	"holyarrs-tv-proxy-go/internal/upstream"
)

// Limits of the Python proxy: search.Search and title.Titles each have their own bucket, slots and
// refusal counter. The shelf pays the search bucket but takes no slot.
const (
	searchCapacity, searchRate, searchSlots = 6, 1.5, 4
	titleCapacity, titleRate, titleSlots    = 24, 6.0, 12
	// library.v2 Freshness: the detail's own limit. The list has none: its cache bounds its calls.
	libraryCapacity, libraryRate, librarySlots = 24, 6.0, 12
	refusalsKept                               = 1024
)

type limiter struct {
	bucket   *ratelimit.Bucket
	slots    *ratelimit.Slots
	refusals *ratelimit.Refusals
}

func newLimiter(capacity int, rate float64, slots int, c *Catalog) *limiter {
	return &limiter{bucket: ratelimit.NewBucket(capacity, rate, c.cfg.Clock.Mono), slots: ratelimit.NewSlots(slots),
		refusals: ratelimit.NewRefusals(refusalsKept)}
}

// refuse counts a refused fetch of name; the error makes the cache serve a stale copy, if any.
func (l *limiter) refuse(name string) error {
	l.refusals.Add(name)
	return &upstream.Error{Kind: upstream.KindRateLimited}
}

// limit is how one loader's fetches are limited: none, or a limiter with or without a slot.
type limit struct {
	lim  *limiter
	slot bool
}
