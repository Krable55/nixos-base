package catalog

import (
	"context"
	"strconv"
	"strings"

	"holyarrs-tv-proxy-go/internal/cache"
	"holyarrs-tv-proxy-go/internal/upstream"
	"holyarrs-tv-proxy-go/internal/views"
)

// G-05: writes on, the Downloads answer reads each shown row's HolyArrs title from
// GET /api/v1/titles/{id} (never the whole Library) through the downloads-title partition, to send
// the row's to and list go. A title read:
//   - waits for one of downloadTitleSlots places, shared by every request, so a cold start makes
//     at most 4 calls at once;
//   - is waited for only until the downloads request's own deadline, never longer: a read still
//     running then goes on and fills the cache for the next answer;
//   - is cached only when it is a valid title (with or without a usable tmdb id); a transport,
//     status or body-shape failure keeps nothing new (an older copy may still be served stale,
//     except after a refused key, which drops it) and never fails the answer or changes its source;
//   - is logged under the fixed name "downloads title", never with the HolyArrs id.

// downloadTitleName is the fixed log name of every title read; its cache keys add the id.
const downloadTitleName = "downloads title"

// downloadTitleSlots bounds the title reads in flight across the whole proxy.
const downloadTitleSlots = 4

// downloadTitleKey is the downloads-title cache key of HolyArrs title id.
func downloadTitleKey(id int64) string { return downloadTitleName + " " + strconv.FormatInt(id, 10) }

// logName is the name a cache key is logged under: a title read's fixed name, else its part name.
func logName(key string) string {
	name := partName(key)
	if strings.HasPrefix(name, downloadTitleName+" ") {
		return downloadTitleName
	}
	return name
}

// downloadTitles is the views.DownloadTitles of this request: the mapped titles among ids that
// could be read (or served stale) by the request's deadline.
func (q *request) downloadTitles(ids []int64) map[int64]views.DownloadTitle {
	c := q.c
	s := c.parts[partDownloadsTitle]
	items := make([]cache.Item[any], 0, len(ids))
	byKey := make(map[string]int64, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		key := downloadTitleKey(id)
		if _, dup := byKey[key]; dup {
			continue
		}
		byKey[key] = id
		items = append(items, cache.Item[any]{Key: key, Load: c.downloadTitleLoad(s, id)})
	}
	if len(items) == 0 {
		return nil
	}
	rows, err := s.cache.Get(q.ctx, items, q.until)
	if err != nil {
		return nil // only Close or a loader bug: the answer goes on without to
	}
	out := make(map[int64]views.DownloadTitle, len(rows))
	for key, e := range rows {
		if t, ok := e.Value.(*views.DownloadTitle); ok && t != nil {
			out[byKey[key]] = *t
		}
	}
	return out
}

// downloadTitleLoad is the cache loader of title id. A refused key (401 or 403) is Revoke: it
// evicts the copy, as in every other partition. Every other failure is an outage (Fallback): it
// never evicts. Neither reaches the other titles' waiters nor is kept.
func (c *Catalog) downloadTitleLoad(s *store, id int64) cache.Loader[any] {
	return func(ctx context.Context) (any, error) {
		select {
		case c.titleSlots <- struct{}{}:
		case <-ctx.Done():
			return nil, cache.WithVerdict(ctx.Err(), cache.Fallback)
		}
		defer func() { <-c.titleSlots }()
		resp, err := c.cfg.Upstream.Do(ctx, upstream.Request{Path: views.DownloadTitlePath(id), Timeout: s.spec.policy.Timeout})
		if err != nil {
			ue := asUpstream(err)
			c.warn(downloadTitleName, ue.Kind)
			if ue.Kind == upstream.KindAuth {
				return nil, cache.WithVerdict(err, cache.Revoke) // a refused key drops the copy
			}
			return nil, cache.WithVerdict(err, cache.Fallback)
		}
		var t *views.DownloadTitle
		if raw, derr := views.Decode(resp.Body); derr == nil {
			t = views.ParseDownloadTitle(id, raw)
		}
		if t == nil {
			c.warn(downloadTitleName, upstream.KindUnavailable)
			return nil, cache.WithVerdict(&upstream.Error{Kind: upstream.KindUnavailable}, cache.Fallback)
		}
		return t, nil
	}
}
