package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"

	"holyarrs-tv-proxy-go/internal/contract"
	"holyarrs-tv-proxy-go/internal/idmap"
	"holyarrs-tv-proxy-go/internal/route"
	"holyarrs-tv-proxy-go/internal/upstream"
	"holyarrs-tv-proxy-go/internal/views"
)

// Paired writes (actions.v2, request.v2, releases.v2). The server has already applied pairing.v2
// write rules 1 to 8 (method, guards, target, type, framing, the route's exact keys, a live
// pairing token, writes on); fields holds the body's other members undecoded. Each write then:
// validates every value against its allowlist, resolves opaque handles to upstream ids
// server-side, checks the capability (rule 9) and takes its rate-limit tokens (rule 10) before any
// upstream call, then reads the state it depends on through the read caches, checks the state
// precondition, makes exactly one upstream call (never retried) and maps the answer to a fixed code. Caches are dropped only after
// an answer that proves success. Nothing upstream says reaches the answer but allowlisted enums.

// WriteErrors is the write contracts' error table: fixed codes and fixed proxy text. Statuses that
// carry several codes (409, 429) are reworded per answer by writeCode.
var WriteErrors = contract.Table{
	400: {Code: "bad_request", Message: "The request is not allowed.", Retryable: false},
	401: {Code: "unpaired", Message: "Pair this TV to make changes.", Retryable: false},
	403: {Code: "not_allowed", Message: "This TV can't do that.", Retryable: false},
	404: {Code: "not_found", Message: "Not found.", Retryable: false},
	405: {Code: "method_not_allowed", Message: "Only POST is allowed.", Retryable: false},
	409: {Code: "conflict", Message: "That changed. Refresh and try again.", Retryable: false},
	410: {Code: "gone", Message: "That is no longer available.", Retryable: false},
	411: {Code: "length_required", Message: "The request needs a length.", Retryable: false},
	413: {Code: "payload_too_large", Message: "The request is too large.", Retryable: false},
	415: {Code: "unsupported_media_type", Message: "The request type is not allowed.", Retryable: false},
	429: {Code: "rate_limited", Message: "Too many changes. Try again shortly.", Retryable: true},
	500: {Code: "internal", Message: "The proxy failed.", Retryable: false},
	501: {Code: "unsupported", Message: "That is not supported.", Retryable: false},
	503: {Code: "upstream_unavailable", Message: "HolyArrs is temporarily unavailable.", Retryable: true},
}

// code is a pairing.v2 error code; "" is success.
type code string

const (
	codeOK            code = ""
	codeBadRequest    code = "bad_request"
	codeNotAllowed    code = "not_allowed"
	codeGone          code = "gone"
	codeConflict      code = "conflict"
	codeNeedsForce    code = "needs_force"
	codeInLibrary     code = "already_in_library"
	codeFolder        code = "folder_unavailable"
	codeFeatureOff    code = "feature_off"
	codeAskLimit      code = "ask_limit"
	codeRateLimited   code = "rate_limited"
	codeUnsupported   code = "unsupported"
	codeUnavailable   code = "upstream_unavailable"
	codeInternal      code = "internal"
	codeNotFoundWrite code = "not_found"
)

// codeErrors are the statuses and fixed texts of the codes that share a status with another code.
var codeErrors = map[code]struct {
	status int
	err    contract.Error
}{
	codeNeedsForce: {409, contract.Error{Code: "needs_force", Message: "That release can't be picked from the TV."}},
	codeInLibrary:  {409, contract.Error{Code: "already_in_library", Message: "That is already in the library."}},
	codeFolder:     {409, contract.Error{Code: "folder_unavailable", Message: "That library folder is unavailable."}},
	codeFeatureOff: {409, contract.Error{Code: "feature_off", Message: "That part of HolyArrs is off."}},
	codeAskLimit:   {429, contract.Error{Code: "ask_limit", Message: "The ask limit is reached."}},
}

var codeStatus = map[code]int{codeBadRequest: 400, codeNotAllowed: 403, codeGone: 410, codeConflict: 409,
	codeRateLimited: 429, codeUnsupported: 501, codeUnavailable: 503, codeInternal: 500, codeNotFoundWrite: 404}

// refuse is the Answer of a refusal code.
func refuse(c code) Answer {
	if e, ok := codeErrors[c]; ok {
		return Answer{Status: e.status, Errors: WriteErrors.With(contract.Table{e.status: e.err})}
	}
	if s, ok := codeStatus[c]; ok {
		return Answer{Status: s, Errors: WriteErrors}
	}
	return Answer{Status: 500, Errors: WriteErrors}
}

// success encodes the write success envelope around state (at most StateBytes).
func (c *Catalog) success(state any) Answer {
	st, err := contract.Encode(state)
	if err != nil || len(st) > views.StateBytes {
		c.cfg.Log(Error, "internal error: state")
		return refuse(codeInternal)
	}
	body, err := contract.Encode(views.WriteOK{SchemaVersion: 2, OK: true, State: state})
	if err != nil {
		c.cfg.Log(Error, "internal error: state")
		return refuse(codeInternal)
	}
	return Answer{Status: 200, Body: body}
}

// Write serves one paired write route. Any other kind is a 500 (an invariant violation, logged).
// ctx is detached; instead the reads and the one upstream call share WriteDeadline, so the write
// ends (and the upstream call is abandoned) before the TV stops waiting.
func (c *Catalog) Write(ctx context.Context, kind route.Kind, fields map[string]json.RawMessage) Answer {
	if !c.cfg.Writes {
		return refuse(codeNotFoundWrite)
	}
	q := c.newRequest(ctx, kind)
	q.writeUntil = c.cfg.Clock.Mono() + WriteDeadline
	if q.until > q.writeUntil {
		q.until = q.writeUntil // the reads wait 5 s at most today; this keeps them inside the write
	}
	switch kind {
	case route.KindDownloadAction:
		return q.downloadAction(fields)
	case route.KindRequestWrite:
		return q.requestWrite(fields)
	case route.KindReleaseSearch:
		return q.releaseSearch(fields)
	case route.KindReleasePick, route.KindReleaseNever, route.KindReleaseBlock:
		return q.releaseWrite(kind, fields)
	case route.KindTitleFollow, route.KindTitleHide, route.KindTitleDelete:
		return q.titleWrite(kind, fields)
	}
	c.cfg.Log(Error, "internal error: kind")
	return refuse(codeInternal)
}

// Body value allowlists.
var (
	downloadHandle = regexp.MustCompile(`^dl-[0-9a-f]{16}\z`)
	releaseHandle  = regexp.MustCompile(`^rl-[0-9a-f]{16}\z`)
	optionHandle   = regexp.MustCompile(`^op-[0-9a-f]{16}\z`)
	titleValue     = regexp.MustCompile(`^(movie|show):([1-9][0-9]{0,11})\z`)
)

// str is the string member key of fields when it matches re.
func str(fields map[string]json.RawMessage, key string, re *regexp.Regexp) (string, bool) {
	raw, ok := fields[key]
	if !ok || len(raw) == 0 || raw[0] != '"' {
		return "", false
	}
	var v string
	if json.Unmarshal(raw, &v) != nil || !re.MatchString(v) {
		return "", false
	}
	return v, true
}

// enum is the string member key of fields when it is one of allowed.
func enum(fields map[string]json.RawMessage, key string, allowed map[string]bool) (string, bool) {
	raw, ok := fields[key]
	if !ok || len(raw) == 0 || raw[0] != '"' {
		return "", false
	}
	var v string
	if json.Unmarshal(raw, &v) != nil || !allowed[v] {
		return "", false
	}
	return v, true
}

// boolean is the boolean member key of fields.
func boolean(fields map[string]json.RawMessage, key string) (bool, bool) {
	switch string(fields[key]) {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	return false, false
}

// handleCode maps an id-map refusal: a malformed handle is the TV's error, anything else is gone.
func handleCode(err error) code {
	if errors.Is(err, idmap.ErrMalformed) {
		return codeBadRequest
	}
	return codeGone
}

// can reports whether the plan's capability probe answered allowed.
func (c *Catalog) can(entry string) bool {
	a := c.allowed()
	return a != nil && a(entry)
}

// canAny reports whether at least one of entries is allowed.
func (c *Catalog) canAny(entries []string) bool {
	for _, e := range entries {
		if c.can(e) {
			return true
		}
	}
	return false
}

// WriteDeadline is one write's whole budget from its start: every prerequisite read and the
// upstream call share it. The TV gives up after 10 s (pairing.v2); within 8 s it always has the
// proxy's answer first, and the upstream call is abandoned before the TV stops waiting. The
// server's shutdown drain covers it, so an accepted write is never cut off mid-call.
const WriteDeadline = 8 * second

// planReplies are the plans whose upstream answer (success or refusal) is a plan naming every file:
// it is read as a stream under upstream.SendPlanReplyCap, never relayed.
var planReplies = map[string]bool{"title.delete": true}

// send makes the plan's one upstream write with what is left of the write's deadline; with nothing
// left it is not made. An error is an outage: nothing usable came back.
func (q *request) send(p views.WritePlan) (*upstream.SendResult, bool) {
	c := q.c
	left := q.writeUntil - c.cfg.Clock.Mono()
	if left <= 0 {
		c.cfg.Log(Warning, "upstream write "+p.Entry+": timeout")
		return nil, false
	}
	res, err := c.cfg.Upstream.Send(q.ctx, c.cfg.WriteKey, upstream.SendRequest{Method: p.Method, Path: p.Path,
		Body: p.Body, Timeout: left, Plan: planReplies[p.Entry]})
	if err != nil {
		c.cfg.Log(Warning, "upstream write "+p.Entry+": unavailable")
		return nil, false
	}
	if !p.Succeeded(res.Status) {
		c.cfg.Log(Warning, "upstream write "+p.Entry+": "+string(res.Class))
	}
	return res, true
}

// mapping is how one route family reads an upstream refusal (actions.v2, request.v2, releases.v2).
// Every family maps 401 and 403 to not_allowed, a 409 with part to feature_off, and anything else
// (5xx, redirects, a 2xx that is not the plan's success, a 429 outside ask) to upstream_unavailable.
type mapping struct {
	bad, missing, clash code // plain 400, 404 and 409
	needsForce          bool // 409 with needs_force: needs_force
	library             bool // 409 with title_id: already_in_library; with health: folder_unavailable
	askLimit            bool // 429: ask_limit
}

// outcome is the code of an upstream answer to plan p under m; codeOK only for a proven success.
func outcome(p views.WritePlan, res *upstream.SendResult, ok bool, m mapping) code {
	if !ok {
		return codeUnavailable
	}
	if p.Succeeded(res.Status) {
		return codeOK
	}
	switch res.Status {
	case 400:
		return m.bad
	case 401, 403:
		return codeNotAllowed
	case 404:
		return m.missing
	case 409:
		switch {
		case m.needsForce && res.NeedsForce:
			return codeNeedsForce
		case m.library && res.HasTitleID:
			return codeInLibrary
		case m.library && res.HasHealth:
			return codeFolder
		case res.HasPart:
			return codeFeatureOff
		}
		return m.clash
	case 429:
		if m.askLimit {
			return codeAskLimit
		}
	}
	return codeUnavailable
}

var downloadMapping = mapping{bad: codeConflict, missing: codeConflict, clash: codeConflict}

// downloadAction is POST /tv/v2/downloads/action.
func (q *request) downloadAction(fields map[string]json.RawMessage) Answer {
	c := q.c
	id, ok1 := str(fields, "id", downloadHandle)
	action, ok2 := enum(fields, "action", views.DownloadWriteActions)
	if !ok1 || !ok2 {
		return refuse(codeBadRequest)
	}
	// Rule 9 before anything is read: the plan's entry depends on the row, so an action none of
	// whose possible entries is allowed (the gate closed) is refused first.
	if !c.canAny(views.DownloadActionEntries[action]) {
		return refuse(codeNotAllowed)
	}
	target, err := c.cfg.IDs.Resolve(id, idmap.Download, DownloadScope)
	if err != nil {
		return refuse(handleCode(err))
	}
	// Rule 10 before any upstream call, the row's read included.
	release, ok := c.writeLim.acquire(id)
	if !ok {
		return refuse(codeRateLimited)
	}
	defer release()
	row, err := q.downloadRow(id, false)
	if err != nil {
		return refuse(readCode(err))
	}
	plan, result, ok := views.DownloadPlan(action, target.ID, row)
	if !ok {
		return refuse(codeConflict)
	}
	if !c.can(plan.Entry) {
		return refuse(codeNotAllowed)
	}
	if !contains(views.DownloadActions(row, c.allowed()), action) {
		return refuse(codeConflict)
	}
	res, sent := q.send(plan)
	if cd := outcome(plan, res, sent, downloadMapping); cd != codeOK {
		return refuse(cd)
	}
	// The row names its title by HolyArrs id only (never kind:tmdb), so every title's parts are
	// dropped: the affected title's among them (pairing.v2 success envelope).
	c.drop(dropDownloads, dropReleases, dropTitles)
	return c.success(views.DownloadState{ID: id, Action: action, Result: result})
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// readCode maps a failed state read: gone stays gone, anything else is an outage.
func readCode(err error) code {
	if errors.Is(err, errGone) {
		return codeGone
	}
	if q := (*cacheFault)(nil); errors.As(err, &q) {
		return codeInternal
	}
	return codeUnavailable
}

// cacheFault is a state read that failed inside the cache rather than upstream.
type cacheFault struct{ err error }

func (f *cacheFault) Error() string { return "catalog: cache fault" }

// downloadRow is the current Downloads row of the dl- handle id, read through the live partition.
// errGone when the view no longer lists it. A write never acts on a stale copy (one upstream could
// not confirm); a read may, as before writes existed.
func (q *request) downloadRow(id string, stale bool) (views.DownloadRow, error) {
	spec := views.DownloadsLiveSpecs(q.c.cfg.DownloadIDs)[0]
	p, ok := q.loader(partDownloadsLive, plain)([]views.Spec{spec})[spec.Name]
	if fault := q.failed(); fault != nil {
		return views.DownloadRow{}, &cacheFault{fault}
	}
	if !ok {
		return views.DownloadRow{}, views.ErrUnavailable
	}
	rows, _ := p.Value.(*views.DownloadRows)
	if rows == nil || p.Stale && !stale {
		return views.DownloadRow{}, views.ErrUnavailable
	}
	for _, x := range rows.Rows {
		if x.Item.ID == id {
			return x, nil
		}
	}
	return views.DownloadRow{}, errGone
}
