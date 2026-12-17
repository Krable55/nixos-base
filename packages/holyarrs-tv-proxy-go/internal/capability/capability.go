// Package capability decides whether the proxy's current HolyArrs API key may use the full TV
// write rollout, and if so which fixed capability ids that enables. An Evaluator is one round;
// the Gate (gate.go) holds the live reading and runs a new round at start, every
// ReprobeEvery and after any upstream 401 or 403 (pairing.v2 Capability).
//
// Two steps, both through the bounded upstream client:
//
//  1. The cheap gate: GET /api/v1/auth/me with the read credential. A 200 proves the read
//     scope (it is a read-scope route). The account's role and permissions must pass
//     HolyArrs 7e27952's webserver.Caller.Has for every route of every capability, and a key
//     scope, if one is ever sent, must pass webserver.ScopesCover for every route.
//  2. The write gate probes (pairing.v2 Capability, upstream-map.v2.json probe_rule): one
//     non-mutating upstream-map probe per (permission, scope) class of the rollout's write
//     routes, sent once each with the write credential through Send. Only 400, the answer
//     each probe's 7e27952 handler gives after accounts.Gate let it through and before any
//     write, counts as allowed; 401 and 403 are denied; anything else is unknown.
//
// Every capability is enabled, or none is: any unknown, missing, partial or inconsistent
// input fails closed with a fixed Reason. No upstream text, header or secret is kept. The
// first result is cached for the life of the Evaluator; nothing is retried. The key must
// satisfy the whole action set, Hide (admin role and scope) included: the operator chose one
// key that does everything, so a key short of any action enables none.
package capability

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"sync"
	"unicode/utf8"

	"holyarrs-tv-proxy-go/internal/upstream"
)

// ID is one TV write capability; the values are upstream-map.v2.json entry keys.
type ID string

// Reason is the fixed outcome code of an evaluation. It never carries upstream text.
type Reason string

const (
	// ProbePath is the only upstream route the evaluator calls.
	ProbePath = "/api/v1/auth/me"
	// ProbeBodyCap bounds the probe answer; a larger one fails closed.
	ProbeBodyCap = 16 * 1024
)

const (
	ReasonOK                  Reason = "ok"                   // every capability allowed
	ReasonMisconfigured       Reason = "misconfigured"        // no evaluator or upstream client
	ReasonCanceled            Reason = "canceled"             // the caller's context ended first
	ReasonUpstreamTimeout     Reason = "upstream_timeout"     // the bounded call timed out
	ReasonUpstreamUnavailable Reason = "upstream_unavailable" // transport failure, oversized, not JSON, encoded
	ReasonUpstreamStatus      Reason = "upstream_status"      // an answer other than 200
	ReasonMalformed           Reason = "malformed"            // not one JSON object, wrong types, duplicates, inconsistent
	ReasonSourceOff           Reason = "source_off"           // a source_off answer
	ReasonUnknownField        Reason = "unknown_field"        // a top-level key 7e27952 does not send
	ReasonMissingField        Reason = "missing_field"        // a top-level key 7e27952 sends is absent
	ReasonUnknownValue        Reason = "unknown_value"        // a role, permission or scope 7e27952 does not define
	ReasonNotAPIKey           Reason = "not_api_key"          // via is not api_key, so key scopes are unknown
	ReasonTwoFactorRequired   Reason = "two_factor_required"  // the gate refuses every route but My account
	ReasonRoleInsufficient    Reason = "role_insufficient"    // role or permissions miss a route's need
	ReasonScopeInsufficient   Reason = "scope_insufficient"   // a sent key scope misses a route's scope
	ReasonProbeDenied         Reason = "probe_denied"         // a write gate probe answered 401 or 403
	ReasonProbeUnknown        Reason = "probe_unknown"        // a write gate probe answered anything but 400, 401, 403
	ReasonNotProbed           Reason = "not_probed"           // a Gate before its first reading
	ReasonUpstreamRefused     Reason = "upstream_refused"     // upstream refused a proxy call (401/403); re-probing
)

var allReasons = []Reason{
	ReasonOK, ReasonMisconfigured, ReasonCanceled, ReasonUpstreamTimeout, ReasonUpstreamUnavailable,
	ReasonUpstreamStatus, ReasonMalformed, ReasonSourceOff, ReasonUnknownField, ReasonMissingField,
	ReasonUnknownValue, ReasonNotAPIKey, ReasonTwoFactorRequired,
	ReasonRoleInsufficient, ReasonScopeInsufficient, ReasonProbeDenied, ReasonProbeUnknown,
	ReasonNotProbed, ReasonUpstreamRefused,
}

// AllReasons lists every Reason an evaluation can give.
func AllReasons() []Reason { return slices.Clone(allReasons) }

// allIDs is the fixed rollout allowlist, in contract order: the supported write entries of
// upstream-map.v2.json (actions.v2, request.v2, releases.v2).
var allIDs = []ID{
	"downloads.pause", "downloads.resume", "downloads.search.active_or_failed", "downloads.search.review",
	"downloads.keep", "downloads.cancel", "downloads.remove",
	"request.add_movie", "request.add_show", "request.ask",
	"releases.search", "releases.pick", "releases.never", "releases.block_group",
	"title.follow", "title.unfollow", "title.hide", "title.delete",
}

// AllIDs lists every capability id, in a fixed order.
func AllIDs() []ID { return slices.Clone(allIDs) }

// Result is an immutable evaluation outcome. The zero Result allows nothing.
type Result struct {
	reason Reason
	ids    []ID
}

// Allowed reports whether the full rollout is allowed.
func (r Result) Allowed() bool { return r.reason == ReasonOK && len(r.ids) == len(allIDs) }

// Reason is the fixed outcome code.
func (r Result) Reason() Reason { return r.reason }

// IDs returns a copy of the allowed capability ids: all of AllIDs, or none.
func (r Result) IDs() []ID {
	if !r.Allowed() {
		return nil
	}
	return slices.Clone(r.ids)
}

// Has reports whether id is allowed.
func (r Result) Has(id ID) bool { return r.Allowed() && slices.Contains(r.ids, id) }

func deny(reason Reason) Result { return Result{reason: reason} }

// Denied is a closed reading with a fixed reason, for a round that gave no Result (a timeout or
// a stop). Even Denied(ReasonOK) allows nothing: only an Evaluator round can allow.
func Denied(reason Reason) Result { return deny(reason) }

// Evaluator probes once and caches its Result for its lifetime.
type Evaluator struct {
	client *upstream.Client
	write  upstream.WriteKey
	once   sync.Once
	res    Result
}

// New returns an Evaluator that reads /auth/me through client, the bounded upstream client
// holding the read credential, and sends the write gate probes with write.
func New(client *upstream.Client, write upstream.WriteKey) *Evaluator {
	return &Evaluator{client: client, write: write}
}

// Evaluate returns the cached Result, probing upstream on the first call only. Concurrent
// first calls share one probe round, made under the first caller's ctx and the client's
// timeout per call. A failed round is cached too: there is no retry.
func (e *Evaluator) Evaluate(ctx context.Context) Result {
	if e == nil || e.client == nil {
		return deny(ReasonMisconfigured)
	}
	e.once.Do(func() {
		e.res = deny(ReasonUpstreamUnavailable) // kept if the round panics
		defer func() { _ = recover() }()
		e.res = e.round(ctx)
	})
	return e.res
}

func (e *Evaluator) round(ctx context.Context) Result {
	ctx = markProbe(ctx) // the refusals these calls draw are answers, not a reason to re-probe
	resp, err := e.client.Do(ctx, upstream.Request{
		Path: ProbePath, Cap: ProbeBodyCap, Types: []string{"application/json"}, SingleType: true,
	})
	if err != nil {
		return deny(callReason(err))
	}
	if r := meGate(resp.Body); r != ReasonOK {
		return deny(r)
	}
	for _, p := range gateProbes {
		res, err := e.client.Send(ctx, e.write, upstream.SendRequest{
			Method: p.method, Path: p.path, Body: p.body, Timeout: e.client.Timeout(),
		})
		if err != nil {
			return deny(callReason(err))
		}
		switch res.Status {
		case 400:
			continue
		case 401, 403:
			return deny(ReasonProbeDenied)
		}
		return deny(ReasonProbeUnknown)
	}
	return Result{reason: ReasonOK, ids: slices.Clone(allIDs)}
}

// callReason classifies an upstream call that gave no usable answer, or a non-200 /auth/me.
func callReason(err error) Reason {
	var ue *upstream.Error
	switch {
	case !errors.As(err, &ue):
		return ReasonUpstreamUnavailable
	case errors.Is(err, context.Canceled):
		return ReasonCanceled
	case ue.Status != 0:
		return ReasonUpstreamStatus
	case ue.Kind == upstream.KindTimeout:
		return ReasonUpstreamTimeout
	}
	return ReasonUpstreamUnavailable
}

// Upstream vocabulary at 7e27952 (BE internal/core/webserver/perms.go, caller.go;
// internal/accounts/scopes.go Scopes).
const (
	roleOwner  = "owner"
	roleAdmin  = "admin"
	roleMember = "member"

	needSignedIn = "signed_in"
	needUsers    = "users"
	permAsk      = "ask"
	permManage   = "manage_library"

	scopeHealthRead = "health_read"
	scopeRead       = "read"
	scopeWrite      = "write"
	scopeAdmin      = "admin"
	scopeControl    = "control"
	scopeAll        = "all"
	scopeMCP        = "mcp"
	scopeCompat     = "compat"
)

// allPerms is webserver.AllPerms; an owner's Effective() lists exactly these.
var allPerms = []string{"ask", "ask_four_k", "auto_approve", "auto_approve_four_k", "approve", "manage_library", "settings", "save_files"}

var knownScopes = []string{scopeHealthRead, scopeRead, scopeWrite, scopeAdmin, scopeControl, scopeAll, scopeMCP, scopeCompat}

var knownRoles = []string{roleOwner, roleAdmin, roleMember}

// meFields is the exact top-level key set of GET /api/v1/auth/me at 7e27952
// (BE internal/accounts/signin.go:302-306; unchanged through 1.3.28).
var meFields = []string{
	"id", "name", "via", "csrf", "role", "perms", "two_factor", "must_two_factor", "auth_method",
	"local_recent", "outside_recent", "setup_recent", "recent_proof", "setup_open", "setup_skipped",
	"has_password", "avatar", "safe_mode", "held", "max_rating", "rating_country", "views", "opens_on", "hands_off",
}

// scopeField is a key scope /auth/me might send one day. No HolyArrs release through 1.3.28
// sends it (upstream gap G-02); when absent, the write gate probes decide the key's scope.
const scopeField = "api_key_scope"

const sourceOffField = "source_off"

// route is one upstream mux pattern with the permission and scope accounts.Gate requires,
// as 7e27952's accounts.RoutePerms and accounts.RouteScope give them
// (testdata/gate-7e27952.txt pins every row).
type route struct{ method, pattern, perm, scope string }

var (
	rDownloadsView = route{"GET", "/api/v1/downloads/view", needSignedIn, scopeRead}
	rNeedsDecision = route{"GET", "/api/v1/needs-decision", permManage, scopeRead}
	rPause         = route{"POST", "/api/v1/downloads/{id}/pause", permManage, scopeWrite}
	rResume        = route{"POST", "/api/v1/downloads/{id}/resume", permManage, scopeWrite}
	rRemove        = route{"POST", "/api/v1/downloads/{id}/remove", permManage, scopeWrite}
	rDecide        = route{"POST", "/api/v1/needs-decision/{id}/decide", permManage, scopeWrite}

	rTitleLookup   = route{"GET", "/api/v1/titles/lookup", needSignedIn, scopeRead}
	rShowLookup    = route{"GET", "/api/v1/shows/lookup", needSignedIn, scopeRead}
	rFolders       = route{"GET", "/api/v1/library-folders", permManage, scopeRead}
	rPickRules     = route{"GET", "/api/v1/pick-rules", permManage, scopeRead}
	rTitleDefaults = route{"GET", "/api/v1/settings/title-defaults", permManage, scopeRead}
	rAsksLimit     = route{"GET", "/api/v1/asks/limit", permAsk, scopeRead}
	rAddTitle      = route{"POST", "/api/v1/titles", permManage, scopeWrite}
	rAddShow       = route{"POST", "/api/v1/shows", permManage, scopeWrite}
	rAsk           = route{"POST", "/api/v1/asks", permAsk, scopeWrite}

	rReleases = route{"GET", "/api/v1/titles/{id}/releases", permManage, scopeRead}
	rSearch   = route{"POST", "/api/v1/titles/{id}/search", permManage, scopeWrite}
	rChoose   = route{"POST", "/api/v1/releases/{id}/choose", permManage, scopeWrite}
	rTurnDown = route{"POST", "/api/v1/releases/{id}/turn-down", permManage, scopeWrite}

	rFollowGetMovie = route{"GET", "/api/v1/metadata/movie/{tmdb_id}/follow", needSignedIn, scopeRead}
	rFollowGetShow  = route{"GET", "/api/v1/metadata/show/{tmdb_id}/follow", needSignedIn, scopeRead}
	rFollowMovie    = route{"PUT", "/api/v1/metadata/movie/{tmdb_id}/follow", needSignedIn, scopeWrite}
	rFollowShow     = route{"PUT", "/api/v1/metadata/show/{tmdb_id}/follow", needSignedIn, scopeWrite}
	rUnfollowMovie  = route{"DELETE", "/api/v1/metadata/movie/{tmdb_id}/follow", needSignedIn, scopeWrite}
	rUnfollowShow   = route{"DELETE", "/api/v1/metadata/show/{tmdb_id}/follow", needSignedIn, scopeWrite}
	rHide           = route{"POST", "/api/v1/hidden", needUsers, scopeAdmin}
	rDelete         = route{"POST", "/api/v1/titles/{id}/delete", permManage, scopeWrite}
)

// requirements lists every upstream route, read or write, that each capability's plan uses
// (upstream-map.v2.json entries plus the reads their TV routes make first).
var requirements = map[ID][]route{
	"downloads.pause":                   {rDownloadsView, rNeedsDecision, rPause},
	"downloads.resume":                  {rDownloadsView, rNeedsDecision, rResume},
	"downloads.search.active_or_failed": {rDownloadsView, rNeedsDecision, rRemove},
	"downloads.search.review":           {rDownloadsView, rNeedsDecision, rDecide},
	"downloads.keep":                    {rDownloadsView, rNeedsDecision, rDecide},
	"downloads.cancel":                  {rDownloadsView, rNeedsDecision, rRemove},
	"downloads.remove":                  {rDownloadsView, rNeedsDecision, rRemove},

	"request.add_movie": {rTitleLookup, rFolders, rPickRules, rTitleDefaults, rAddTitle},
	"request.add_show":  {rShowLookup, rFolders, rPickRules, rTitleDefaults, rAddShow},
	"request.ask":       {rTitleLookup, rShowLookup, rAsksLimit, rAsk},

	"releases.search":      {rTitleLookup, rShowLookup, rDownloadsView, rReleases, rSearch},
	"releases.pick":        {rTitleLookup, rShowLookup, rDownloadsView, rReleases, rChoose},
	"releases.never":       {rTitleLookup, rShowLookup, rDownloadsView, rReleases, rTurnDown},
	"releases.block_group": {rTitleLookup, rShowLookup, rDownloadsView, rReleases, rTurnDown},

	"title.follow":   {rTitleLookup, rShowLookup, rFollowGetMovie, rFollowGetShow, rFollowMovie, rFollowShow},
	"title.unfollow": {rTitleLookup, rShowLookup, rFollowGetMovie, rFollowGetShow, rUnfollowMovie, rUnfollowShow},
	"title.hide":     {rTitleLookup, rShowLookup, rHide},
	"title.delete":   {rTitleLookup, rShowLookup, rDelete},
}

// caller is the part of /auth/me the gate decision reads.
type caller struct {
	role   string
	perms  map[string]bool
	scopes map[string]bool
}

// has is webserver.Caller.Has at 7e27952 for the needs the requirements use. NeedOwner and
// save_files are never required, so their branches are not encoded.
func (c caller) has(need string) bool {
	switch {
	case c.role == roleOwner:
		return true
	case need == needSignedIn:
		return true
	case need == needUsers:
		return c.role == roleAdmin
	}
	return c.perms[need]
}

// covers is webserver.ScopesCover at 7e27952.
func (c caller) covers(scope string) bool {
	if c.scopes[scope] {
		return true
	}
	if scope == scopeHealthRead && c.scopes[scopeRead] {
		return true
	}
	return scope != scopeControl && scope != scopeMCP && scope != scopeCompat && c.scopes[scopeAll]
}

// probe is one write gate probe: an upstream-map.v2.json probe for route, the representative
// of its (permission, scope) class.
type probe struct {
	method, path string
	body         []byte
	route        route
}

// gateProbes cover every (permission, scope) class of the rollout's write routes. accounts.Gate
// decides an api_key request from that pair alone, so one probe per class answers for every
// route in it (probes_test.go holds the proof; testdata/probes-7e27952.txt the live run). Each
// one's 7e27952 handler answers 400 before any write:
//   - POST /api/v1/hidden {}: checkHide refuses kind "" (BE internal/discover/hidden_routes.go:51-65)
//   - POST /api/v1/titles {}: id "" refused after a read-only defaults lookup (BE internal/discover/title_routes.go:68-86)
//   - POST /api/v1/asks {}: id "" refused (BE internal/requests/routes_asks.go:224-270)
//   - PUT /api/v1/metadata/movie/0/follow: tmdbIDOK("0") is false (BE internal/requests/follows_tmdb.go:23-26,122-125)
//
// 404 is never allowed: the mux (no such route) and the Kid gate
// (BE internal/mediafiles/kid.go:358-389) answer 404 before accounts.Gate. The most
// restrictive class goes first.
var gateProbes = []probe{
	{"POST", "/api/v1/hidden", []byte("{}"), rHide},
	{"POST", "/api/v1/titles", []byte("{}"), rAddTitle},
	{"POST", "/api/v1/asks", []byte("{}"), rAsk},
	{"PUT", "/api/v1/metadata/movie/0/follow", nil, rFollowMovie},
}

// meGate is the cheap gate on one 200 /auth/me body: ReasonOK lets the write probes run.
func meGate(body []byte) Reason {
	if !utf8.Valid(body) {
		return ReasonMalformed
	}
	obj, ok := topLevel(body)
	if !ok {
		return ReasonMalformed
	}
	if _, off := obj[sourceOffField]; off {
		return ReasonSourceOff
	}
	for k := range obj {
		if k != scopeField && !slices.Contains(meFields, k) {
			return ReasonUnknownField
		}
	}
	for _, k := range meFields {
		if _, ok := obj[k]; !ok {
			return ReasonMissingField
		}
	}

	via, ok1 := jsonString(obj["via"])
	role, ok2 := jsonString(obj["role"])
	perms, ok3 := stringSet(obj["perms"])
	mustTwoFactor, ok4 := jsonBool(obj["must_two_factor"])
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return ReasonMalformed
	}
	rawScope, scopeSent := obj[scopeField]
	var scopes map[string]bool
	if scopeSent {
		if scopes, ok = stringSet(rawScope); !ok {
			return ReasonMalformed
		}
	}
	if !slices.Contains(knownRoles, role) {
		return ReasonUnknownValue
	}
	for p := range perms {
		if !slices.Contains(allPerms, p) {
			return ReasonUnknownValue
		}
	}
	for s := range scopes {
		if !slices.Contains(knownScopes, s) {
			return ReasonUnknownValue
		}
	}
	// An owner's Effective() is every permission; anything less is not a 7e27952 answer.
	if role == roleOwner && len(perms) != len(allPerms) {
		return ReasonMalformed
	}
	if via != "api_key" {
		return ReasonNotAPIKey
	}
	if mustTwoFactor {
		return ReasonTwoFactorRequired
	}

	c := caller{role: role, perms: perms, scopes: scopes}
	for _, id := range allIDs {
		for _, r := range requirements[id] {
			if !c.has(r.perm) {
				return ReasonRoleInsufficient
			}
		}
	}
	if scopeSent {
		for _, id := range allIDs {
			for _, r := range requirements[id] {
				if !c.covers(r.scope) {
					return ReasonScopeInsufficient
				}
			}
		}
	}
	return ReasonOK
}

// topLevel splits one JSON object into its raw member values. Duplicate keys, trailing data
// or anything but an object fail.
func topLevel(body []byte) (map[string]json.RawMessage, bool) {
	dec := json.NewDecoder(bytes.NewReader(body))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, false
	}
	out := map[string]json.RawMessage{}
	for dec.More() {
		tok, err := dec.Token()
		key, isKey := tok.(string)
		if err != nil || !isKey {
			return nil, false
		}
		if _, dup := out[key]; dup {
			return nil, false
		}
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			return nil, false
		}
		out[key] = v
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, false
	}
	return out, true
}

func jsonString(v json.RawMessage) (string, bool) {
	var s string
	if len(v) == 0 || v[0] != '"' || json.Unmarshal(v, &s) != nil {
		return "", false
	}
	return s, true
}

func jsonBool(v json.RawMessage) (bool, bool) {
	switch string(v) {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	return false, false
}

// stringSet reads a JSON array of distinct strings.
func stringSet(v json.RawMessage) (map[string]bool, bool) {
	var items []json.RawMessage
	if len(v) == 0 || v[0] != '[' || json.Unmarshal(v, &items) != nil {
		return nil, false
	}
	out := make(map[string]bool, len(items))
	for _, it := range items {
		s, ok := jsonString(it)
		if !ok || out[s] {
			return nil, false
		}
		out[s] = true
	}
	return out, true
}
