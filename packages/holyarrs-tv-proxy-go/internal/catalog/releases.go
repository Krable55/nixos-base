package catalog

import (
	"errors"
	"strconv"

	"holyarrs-tv-proxy-go/internal/contract"
	"holyarrs-tv-proxy-go/internal/idmap"
	"holyarrs-tv-proxy-go/internal/route"
	"holyarrs-tv-proxy-go/internal/views"
)

// Releases is the errors table of the release-list read: the title read envelope (its 429 is the
// title limit's) with pairing.v2's stable codes for a scope that no longer resolves (410 gone) and
// the episode scope (501).
var Releases = contract.Title.With(contract.Table{
	410: {Code: "gone", Message: "That is no longer available.", Retryable: false},
	501: {Code: "unsupported", Message: "That is not supported.", Retryable: false},
})

// Errors the release flow maps to statuses (finish maps the views' own errors).
var (
	errGone        = errors.New("catalog: scope gone")
	errUnsupported = errors.New("catalog: scope unsupported")
)

// releases answers GET /tv/v2/releases/{scope}. Args (route): scope, kind, number or dl- handle,
// season, episode. The scope is resolved to a Library title id (and a slot for a download) from
// cached reads only, then its list is read through the 2 s partition.
func (q *request) releases(r route.Result) ([]byte, error) {
	scope := arg(r, 0)
	list, _, err := q.releaseList(r, false)
	if err != nil {
		return nil, err
	}
	_, body, err := views.BuildReleases(scope, list, q.c.allowed(), q.c.releaseID, q.c.cfg.GroupKey)
	return body, err
}

// releaseList is the scope's list part, read through the 2 s partition, and the scope it resolved
// to. errGone when upstream no longer has the title.
func (q *request) releaseList(r route.Result, write bool) (views.Part, resolvedScope, error) {
	rs, err := q.releaseScope(r, write)
	if err != nil {
		return views.Part{}, rs, err
	}
	spec := views.ReleasesSpec(arg(r, 0), rs.title, rs.query)
	p, ok := q.readLoader(partReleases, gone)([]views.Spec{spec})[spec.Name]
	if !ok {
		return views.Part{}, rs, views.ErrUnavailable
	}
	if _, absent := p.Value.(views.Absent); absent {
		return views.Part{}, rs, errGone // upstream 404: the title is gone
	}
	return p, rs, nil
}

// resolvedScope is a release scope resolved server-side: the Library title, the list query, the
// download slot (0 for none) and the season ("" for none). titleRef is "kind:tmdb" for a movie or
// show scope and "" for a download scope.
type resolvedScope struct {
	title    int64
	query    string
	slot     int64
	season   string
	titleRef string
}

// releaseScope resolves route Args (scope, kind, number or dl- handle, season, episode) from cached
// reads only: errUnsupported for an episode, errGone when the title is not in the Library or the
// download row has no single-slot release scope.
func (q *request) releaseScope(r route.Result, write bool) (resolvedScope, error) {
	c := q.c
	kind, id, season, episode := arg(r, 1), arg(r, 2), arg(r, 3), arg(r, 4)
	if episode != "" {
		return resolvedScope{}, errUnsupported // G-06: no honest upstream mapping
	}
	switch kind {
	case "movie", "show":
		spec := views.LookupSpec(kind, id)
		p, ok := q.readLoader(partRequest, plain)([]views.Spec{spec})[spec.Name]
		if !ok {
			return resolvedScope{}, views.ErrUnavailable
		}
		lookup, ok := p.Value.(*views.RequestLookup)
		if !ok || lookup.TitleID == 0 {
			return resolvedScope{}, errGone // no such title, or not in the Library
		}
		rs := resolvedScope{title: lookup.TitleID, titleRef: kind + ":" + id}
		if kind == "show" {
			rs.query, rs.season = "season="+season, season
		}
		return rs, nil
	case "download":
		if _, err := c.cfg.IDs.Resolve(id, idmap.Download, DownloadScope); err != nil {
			return resolvedScope{}, errGone
		}
		row, err := q.downloadRow(id, !write)
		if err != nil {
			return resolvedScope{}, err
		}
		// Only a row with a Library title and exactly one slot has a release scope.
		if row.Title == 0 || len(row.Slots) != 1 {
			return resolvedScope{}, errGone
		}
		return resolvedScope{title: row.Title, query: "slot_id=" + strconv.FormatInt(row.Slots[0], 10),
			slot: row.Slots[0]}, nil
	}
	return resolvedScope{}, errGone
}

// releaseID is the rl- handle of an upstream release id listed under scope; "" if refused.
func (c *Catalog) releaseID(id int64, scope string) string {
	h, err := c.cfg.IDs.Put(idmap.Target{Kind: idmap.Release, ID: id, Scope: scope})
	if err != nil {
		return ""
	}
	return h
}
