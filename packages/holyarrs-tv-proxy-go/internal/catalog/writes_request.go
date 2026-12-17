package catalog

import (
	"encoding/json"
	"errors"

	"holyarrs-tv-proxy-go/internal/idmap"
	"holyarrs-tv-proxy-go/internal/views"
)

// request.v2 POST /tv/v2/request: add or ask, checked against the panel as the key sees it now.

var (
	addMapping = mapping{bad: codeInternal, missing: codeGone, clash: codeConflict, library: true}
	askMapping = mapping{bad: codeInternal, missing: codeGone, clash: codeConflict, library: true, askLimit: true}
)

// requestKeys are the exact body keys (besides pairing_token) of each mode and kind.
var requestKeys = map[[2]string][]string{
	{"add", "movie"}: {"mode", "title", "folder", "rules"},
	{"add", "show"}:  {"mode", "title", "folder", "rules", "seasons", "new_seasons", "order", "details"},
	{"ask", "movie"}: {"mode", "title"},
	{"ask", "show"}:  {"mode", "title", "scope"},
}

// titleOf is the kind and TMDB number of a titleId body value.
func titleOf(fields map[string]json.RawMessage) (kind, tmdb string, ok bool) {
	v, ok := str(fields, "title", titleValue)
	if !ok {
		return "", "", false
	}
	m := titleValue.FindStringSubmatch(v)
	return m[1], m[2], true
}

func (q *request) requestWrite(fields map[string]json.RawMessage) Answer {
	c := q.c
	mode, ok1 := enum(fields, "mode", views.RequestModes)
	kind, tmdb, ok2 := titleOf(fields)
	if !ok1 || !ok2 || !sameKeys(fields, requestKeys[[2]string{mode, kind}]) {
		return refuse(codeBadRequest)
	}
	// Every value against its allowlist, before anything is resolved.
	var folderH, rulesH string
	var show views.ShowAdd
	future := false
	switch {
	case mode == "add":
		var ok3, ok4 bool
		folderH, ok3 = str(fields, "folder", optionHandle)
		rulesH, ok4 = str(fields, "rules", optionHandle)
		if !ok3 || !ok4 {
			return refuse(codeBadRequest)
		}
		if kind == "show" {
			var a, b, cc, d bool
			show.Seasons, a = enum(fields, "seasons", views.ShowSeasons)
			show.NewSeasons, b = enum(fields, "new_seasons", views.ShowNewSeasons)
			show.Order, cc = enum(fields, "order", views.ShowOrders)
			show.Details, d = enum(fields, "details", views.ShowDetails)
			if !a || !b || !cc || !d {
				return refuse(codeBadRequest)
			}
		}
	case kind == "show":
		scope, ok := enum(fields, "scope", views.AskScopes)
		if !ok {
			return refuse(codeBadRequest)
		}
		future = scope == "future"
	}
	entry := "request.ask"
	if mode == "add" {
		entry = "request.add_" + kind
	}
	if !c.can(entry) {
		return refuse(codeNotAllowed)
	}
	// op- values: bound to this kind and row, resolved server-side.
	var folder, rules idmap.Target
	if mode == "add" {
		var err error
		if folder, err = c.cfg.IDs.Resolve(folderH, idmap.Option, kind+"/folder"); err != nil {
			return refuse(handleCode(err))
		}
		if rules, err = c.cfg.IDs.Resolve(rulesH, idmap.Option, kind+"/rules"); err != nil {
			return refuse(handleCode(err))
		}
	}
	// Rule 10 before any upstream call, the panel's reads included.
	release, ok := c.writeLim.acquire("title:" + kind + ":" + tmdb)
	if !ok {
		return refuse(codeRateLimited)
	}
	defer release()
	state, err := views.RequestWriteState(kind, tmdb, c.allowed(), c.optionID, q.loader(partRequest, plain))
	switch {
	case q.failed() != nil:
		c.cfg.Log(Error, "internal error: cache")
		return refuse(codeInternal)
	case errors.Is(err, views.ErrMissing):
		return refuse(codeGone)
	case err != nil:
		return refuse(codeUnavailable)
	}
	// The mode must be the panel's now, and every choice one the panel offers now.
	if state.Panel.Mode != mode {
		return refuse(codeConflict)
	}
	var plan views.WritePlan
	m := askMapping
	if mode == "add" {
		if !state.Panel.HasChoice("folder", folderH) || !state.Panel.HasChoice("rules", rulesH) {
			return refuse(codeConflict)
		}
		if state.Keep == nil || state.Search == nil {
			return refuse(codeUnavailable) // never leave them out: upstream would apply unsaved defaults
		}
		if plan, err = views.AddPlan(kind, tmdb, folder.ID, rules.ID, *state.Keep, *state.Search, show); err != nil {
			return refuse(codeInternal)
		}
		m = addMapping
	} else {
		plan = views.AskPlan(kind, tmdb, future)
	}
	res, sent := q.send(plan)
	cd := outcome(plan, res, sent, m)
	if cd == codeOK && res.SourceOff {
		cd = codeUnavailable
	}
	if cd != codeOK {
		return refuse(cd)
	}
	c.drop(dropDownloads, dropReleases, dropTitle(kind, tmdb))
	via := mode
	if mode == "ask" && res.Status == 200 && (res.Joined || res.Already) {
		via = "joined"
	}
	return c.success(views.RequestState{Title: kind + ":" + tmdb, Mark: "requested", Via: via})
}

// sameKeys: fields holds exactly keys.
func sameKeys(fields map[string]json.RawMessage, keys []string) bool {
	if keys == nil || len(fields) != len(keys) {
		return false
	}
	for _, k := range keys {
		if _, ok := fields[k]; !ok {
			return false
		}
	}
	return true
}
