package catalog

import (
	"encoding/json"

	"holyarrs-tv-proxy-go/internal/route"
	"holyarrs-tv-proxy-go/internal/views"
)

// actions.v2 title writes: follow, hide and delete.

var (
	followMapping = mapping{bad: codeConflict, missing: codeGone, clash: codeConflict}
	hideMapping   = mapping{bad: codeConflict, missing: codeConflict, clash: codeConflict}
	deleteMapping = mapping{bad: codeInternal, missing: codeGone, clash: codeConflict}
)

func (q *request) titleWrite(kind route.Kind, fields map[string]json.RawMessage) Answer {
	c := q.c
	tk, tmdb, ok := titleOf(fields)
	follow := false
	if ok && kind == route.KindTitleFollow {
		follow, ok = boolean(fields, "follow")
	}
	if !ok {
		return refuse(codeBadRequest)
	}
	var plan views.WritePlan
	switch kind {
	case route.KindTitleFollow:
		plan = views.FollowPlan(tk, tmdb, follow)
	case route.KindTitleHide:
		plan = views.HidePlan(tk, tmdb)
	case route.KindTitleDelete:
		plan = views.DeletePlan(0) // the entry; the path needs the Library id below
	}
	if !c.can(plan.Entry) {
		return refuse(codeNotAllowed)
	}
	// Rule 10 before any upstream call, the delete's lookup included.
	release, ok := c.writeLim.acquire("title:" + tk + ":" + tmdb)
	if !ok {
		return refuse(codeRateLimited)
	}
	defer release()
	m := map[route.Kind]mapping{route.KindTitleFollow: followMapping, route.KindTitleHide: hideMapping,
		route.KindTitleDelete: deleteMapping}[kind]
	if kind == route.KindTitleDelete {
		// The Library id comes from the lookup; a title outside the Library is gone.
		spec := views.LookupSpec(tk, tmdb)
		p, ok := q.loader(partRequest, plain)([]views.Spec{spec})[spec.Name]
		if q.failed() != nil {
			c.cfg.Log(Error, "internal error: cache")
			return refuse(codeInternal)
		}
		if !ok {
			return refuse(codeUnavailable)
		}
		lookup, _ := p.Value.(*views.RequestLookup)
		if lookup == nil || lookup.TitleID == 0 {
			return refuse(codeGone)
		}
		plan = views.DeletePlan(lookup.TitleID)
	}
	res, sent := q.send(plan)
	if cd := outcome(plan, res, sent, m); cd != codeOK {
		return refuse(cd)
	}
	c.drop(dropDownloads, dropReleases, dropTitle(tk, tmdb))
	title := tk + ":" + tmdb
	switch kind {
	case route.KindTitleFollow:
		following := follow
		if res.HasFollowing {
			following = res.Following
		}
		return c.success(views.FollowState{Title: title, Following: following})
	case route.KindTitleHide:
		return c.success(views.HideState{Title: title, Hidden: true})
	}
	files := "none"
	switch {
	case res.HeldAny:
		files = "held"
	case res.KeptAny:
		files = "kept" // hands-off mode, never-imported files or a look-only folder: kept on disk
	}
	st := views.DeleteState{Title: title, Mark: "none", Files: files}
	if res.HasActiveDownloads && res.ActiveDownloads <= views.MaxActiveDownloads {
		n := res.ActiveDownloads
		st.ActiveDownloads = &n // actions.v2: passed through; out of range is left out, never clamped
	}
	return c.success(st)
}
