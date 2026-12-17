package catalog

import (
	"encoding/json"
	"errors"

	"holyarrs-tv-proxy-go/internal/idmap"
	"holyarrs-tv-proxy-go/internal/route"
	"holyarrs-tv-proxy-go/internal/views"
)

// releases.v2 writes: the list-only search, Pick, Never pick this one and Block group.

var (
	searchMapping = mapping{bad: codeInternal, missing: codeGone, clash: codeConflict}
	pickMapping   = mapping{bad: codeConflict, missing: codeGone, clash: codeConflict, needsForce: true}
	turnMapping   = mapping{bad: codeConflict, missing: codeGone, clash: codeConflict}
)

// scopeRoute is scope parsed by the releases.v2 read grammar: the same exact pattern, so a scope a
// write accepts is one the panel could have listed.
func scopeRoute(scope string) (route.Result, bool) {
	r := route.Classify("/tv/v2/releases/" + scope)
	return r, r.Kind == route.KindReleases && arg(r, 0) == scope
}

// scopeCode maps a failed scope resolution.
func scopeCode(err error) code {
	switch {
	case errors.Is(err, errUnsupported):
		return codeUnsupported
	case errors.Is(err, errGone):
		return codeGone
	}
	return readCode(err)
}

// dropTitleOf is what a success under a resolved scope invalidates: the Downloads view, every
// release list and, when the scope names one, that title's parts.
func dropTitleOf(rs resolvedScope) []drop {
	ds := []drop{dropDownloads, dropReleases}
	if rs.titleRef != "" {
		ds = append(ds, drop{title: rs.titleRef})
	}
	return ds
}

// releaseSearch is POST /tv/v2/releases/search.
func (q *request) releaseSearch(fields map[string]json.RawMessage) Answer {
	c := q.c
	scope, ok := fields["scope"], false
	var s string
	if len(scope) > 0 && scope[0] == '"' && json.Unmarshal(scope, &s) == nil {
		_, ok = scopeRoute(s)
	}
	if !ok {
		return refuse(codeBadRequest)
	}
	r, _ := scopeRoute(s)
	if arg(r, 4) != "" {
		return refuse(codeUnsupported) // G-06
	}
	if !c.can("releases.search") {
		return refuse(codeNotAllowed)
	}
	// Rule 10 before any upstream call: the bucket token (and the scope's place) before the scope's
	// read, then the Library title's one in-flight place once the read names it.
	release, ok := c.searchWLim.acquire("scope:" + s)
	if !ok {
		return refuse(codeRateLimited)
	}
	defer release()
	rs, err := q.releaseScope(r, true)
	if err != nil {
		return refuse(scopeCode(err))
	}
	unhold, ok := c.searchWLim.hold("title:" + itoa(uint64(rs.title)))
	if !ok {
		return refuse(codeRateLimited)
	}
	defer unhold()
	plan := views.ReleaseSearchPlan(rs.title, rs.season, rs.slot)
	res, sent := q.send(plan)
	if cd := outcome(plan, res, sent, searchMapping); cd != codeOK {
		return refuse(cd)
	}
	c.drop(dropTitleOf(rs)...)
	return c.success(views.SearchState{Scope: s, Building: true})
}

// releaseWrite is POST /tv/v2/releases/{pick,never,block-group}: the rl- id resolves to the upstream
// release and the scope it was listed under, never to anything the TV sends.
func (q *request) releaseWrite(kind route.Kind, fields map[string]json.RawMessage) Answer {
	c := q.c
	id, ok := str(fields, "release", releaseHandle)
	if !ok {
		return refuse(codeBadRequest)
	}
	target, err := c.cfg.IDs.ResolveAny(id, idmap.Release)
	if err != nil {
		return refuse(handleCode(err))
	}
	r, ok := scopeRoute(target.Scope)
	if !ok {
		return refuse(codeGone)
	}
	entry := map[route.Kind]string{route.KindReleasePick: "releases.pick", route.KindReleaseNever: "releases.never",
		route.KindReleaseBlock: "releases.block_group"}[kind]
	if !c.can(entry) {
		return refuse(codeNotAllowed)
	}
	// Rule 10 before any upstream call, the scope's reads included.
	release, ok := c.writeLim.acquire(id)
	if !ok {
		return refuse(codeRateLimited)
	}
	defer release()
	var plan views.WritePlan
	var rs resolvedScope
	group := ""
	switch kind {
	case route.KindReleasePick:
		// Only a download scope needs a read: its row's one slot.
		if arg(r, 1) == "download" {
			if rs, err = q.releaseScope(r, true); err != nil {
				return refuse(scopeCode(err))
			}
		} else {
			rs.titleRef = arg(r, 1) + ":" + arg(r, 2)
		}
		plan = views.PickPlan(target.ID, rs.slot)
	case route.KindReleaseNever:
		if arg(r, 1) != "download" {
			rs.titleRef = arg(r, 1) + ":" + arg(r, 2)
		}
		plan = views.NeverPlan(target.ID)
	case route.KindReleaseBlock:
		// The group is read from the scope's list: a release with none has no Block group.
		var p views.Part
		if p, rs, err = q.releaseList(r, true); err != nil {
			return refuse(scopeCode(err))
		}
		if list, _ := p.Value.(*views.ReleaseList); list != nil {
			group = list.Group(target.ID)
		}
		if group == "" {
			return refuse(codeConflict)
		}
		plan = views.BlockPlan(target.ID)
	}
	m := turnMapping
	if kind == route.KindReleasePick {
		m = pickMapping
	}
	res, sent := q.send(plan)
	if cd := outcome(plan, res, sent, m); cd != codeOK {
		return refuse(cd)
	}
	c.drop(dropTitleOf(rs)...)
	switch kind {
	case route.KindReleasePick:
		delivery := "sent"
		switch {
		case res.HasNotSent:
			delivery = "refused" // the Downloader's text is never relayed
		case res.Sending:
			delivery = "sending"
		}
		return c.success(views.PickState{Release: id, Status: "chosen", Delivery: delivery})
	case route.KindReleaseNever:
		return c.success(views.NeverState{Release: id, Status: "never"})
	}
	return c.success(views.BlockState{Release: id, Status: "blocked", GroupKey: c.cfg.GroupKey(group)})
}
