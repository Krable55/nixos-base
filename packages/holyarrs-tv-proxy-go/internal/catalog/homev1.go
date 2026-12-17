package catalog

import (
	"context"

	"holyarrs-tv-proxy-go/internal/cache"
	"holyarrs-tv-proxy-go/internal/upstream"
	"holyarrs-tv-proxy-go/internal/views"
)

// homeV1 is Python Catalog.home: the legacy rows, kept in the home partition by row id.
func (q *request) homeV1() ([]byte, error) {
	s := q.c.parts[partHome]
	items := make([]cache.Item[any], len(views.V1Rows))
	for i, row := range views.V1Rows {
		items[i] = cache.Item[any]{Key: row.ID, Load: q.c.v1Load(s, row)}
	}
	rows, err := s.cache.Get(q.ctx, items, q.until)
	if err != nil {
		q.setFault(err)
		return nil, views.ErrUnavailable
	}
	results := make(map[string]views.V1Result, len(rows))
	for id, e := range rows {
		list, _ := e.Value.([]views.V1Title)
		results[id] = views.V1Result{Fetched: e.Fetched, Stale: e.Stale, Items: list}
	}
	_, body, err := views.HomeV1(results)
	return body, err
}

// v1Load is Python Catalog.row: one /discover call, its first twenty usable titles.
func (c *Catalog) v1Load(s *store, row views.V1Row) cache.Loader[any] {
	return func(ctx context.Context) (any, error) {
		resp, err := c.cfg.Upstream.Do(ctx, upstream.Request{Path: row.Path, Timeout: s.spec.policy.Timeout})
		if err != nil {
			ue := asUpstream(err)
			c.warn(row.ID, ue.Kind)
			return nil, ue
		}
		var list []views.V1Title
		raw, derr := views.Decode(resp.Body)
		if derr == nil {
			list, derr = views.ParseV1Items(raw)
		}
		if derr != nil {
			c.warn(row.ID, upstream.KindUnavailable)
			return nil, &upstream.Error{Kind: upstream.KindUnavailable}
		}
		return list, nil
	}
}
