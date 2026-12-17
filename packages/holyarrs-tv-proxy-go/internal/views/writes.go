package views

import (
	"slices"
	"strconv"

	"holyarrs-tv-proxy-go/internal/contract"
)

// WritePlan is one upstream write of a TV write route, exactly as actions.v2, request.v2 and
// releases.v2 fix it: the upstream-map.v2 entry whose probe must be allowed, the method, the path,
// the body (nil: none is sent) and the upstream statuses that prove it succeeded. Building one
// does no I/O; nothing in it comes from the TV but validated enums and server-side ids.
type WritePlan struct {
	Entry   string
	Method  string
	Path    string
	Body    []byte
	Success []int
}

// Succeeded reports whether status proves the plan's write happened.
func (p WritePlan) Succeeded(status int) bool { return slices.Contains(p.Success, status) }

// DownloadWriteActions are actions.v2's downloadWriteAction enum: there is no retry, and choose
// and go are navigation.
var DownloadWriteActions = map[string]bool{"pause": true, "resume": true, "search": true, "keep": true,
	"cancel": true, "remove": true}

// DownloadActionEntries are the capability entries each download action's plan can use; DownloadPlan
// picks one by the row. An action none of whose entries is allowed is refused before the row is read.
var DownloadActionEntries = map[string][]string{
	"pause":  {"downloads.pause"},
	"resume": {"downloads.resume"},
	"search": {"downloads.search.review", "downloads.search.active_or_failed"},
	"keep":   {"downloads.keep"},
	"cancel": {"downloads.cancel"},
	"remove": {"downloads.remove"},
}

// DownloadActions is the row's listed write actions (downloads.v2 order and conditions), the set a
// write is checked against before any upstream call. go is navigation, never a write: it is left out.
func DownloadActions(row DownloadRow, allowed Allowed) []string {
	return downloadActions(row, allowed, false)
}

func id64(n int64) string { return strconv.FormatInt(n, 10) }

// The three remove bodies; every boolean is always sent (actions.v2).
var (
	removeSearchAgain = []byte(`{"delete_files":true,"turn_down":true,"search_again":true}`)
	removeCancel      = []byte(`{"delete_files":true,"turn_down":false,"search_again":false}`)
	removeFromList    = []byte(`{"delete_files":false,"turn_down":false,"search_again":false}`)
)

// DownloadPlan is the upstream write of action on row (upstream download id download) and the
// state result a success answers. ok is false when the action has no plan for this row: a Review
// keep or search on a row without exactly one slot, or keep outside Review.
func DownloadPlan(action string, download int64, row DownloadRow) (plan WritePlan, result string, ok bool) {
	base := "/api/v1/downloads/" + id64(download)
	review := row.Item.Stage == "decide"
	decide := func(entry, body string, status int) (WritePlan, bool) {
		if !review || len(row.Slots) != 1 {
			return WritePlan{}, false
		}
		return WritePlan{Entry: entry, Method: "POST", Path: "/api/v1/needs-decision/" + id64(row.Slots[0]) + "/decide",
			Body: []byte(body), Success: []int{status}}, true
	}
	switch action {
	case "pause", "resume":
		return WritePlan{Entry: "downloads." + action, Method: "POST", Path: base + "/" + action, Success: []int{200}},
			"accepted", true
	case "search":
		if review {
			plan, ok = decide("downloads.search.review", `{"action":"search"}`, 202)
			return plan, "searching", ok
		}
		return WritePlan{Entry: "downloads.search.active_or_failed", Method: "POST", Path: base + "/remove",
			Body: removeSearchAgain, Success: []int{200}}, "gone", true
	case "keep":
		plan, ok = decide("downloads.keep", `{"action":"stop"}`, 200)
		return plan, "kept", ok
	case "cancel":
		return WritePlan{Entry: "downloads.cancel", Method: "POST", Path: base + "/remove", Body: removeCancel,
			Success: []int{200}}, "gone", true
	case "remove":
		return WritePlan{Entry: "downloads.remove", Method: "POST", Path: base + "/remove", Body: removeFromList,
			Success: []int{200}}, "gone", true
	}
	return WritePlan{}, "", false
}

// DownloadState is downloadActionResponse.state.
type DownloadState struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	Result string `json:"result"`
}

// WriteOK is pairing.v2's write success envelope.
type WriteOK struct {
	SchemaVersion int  `json:"schema_version"`
	OK            bool `json:"ok"`
	State         any  `json:"state"`
}

// StateBytes caps a success state (pairing.v2: at most 1 KiB).
const StateBytes = 1024

// ReleaseSearchPlan is releases.v2's list-only search of Library title title: choose is always
// false, with the scope's season ("" for none) or slot (0 for none).
func ReleaseSearchPlan(title int64, season string, slot int64) WritePlan {
	body := `{"choose":false}`
	switch {
	case season != "":
		body = `{"choose":false,"season":` + season + `}`
	case slot > 0:
		body = `{"choose":false,"slot_id":` + id64(slot) + `}`
	}
	return WritePlan{Entry: "releases.search", Method: "POST", Path: "/api/v1/titles/" + id64(title) + "/search",
		Body: []byte(body), Success: []int{202}}
}

// PickPlan is Pick of upstream release release, never forced, with the download scope's slot (0
// for none).
func PickPlan(release, slot int64) WritePlan {
	body := `{"force":false}`
	if slot > 0 {
		body = `{"force":false,"slot_id":` + id64(slot) + `}`
	}
	return WritePlan{Entry: "releases.pick", Method: "POST", Path: "/api/v1/releases/" + id64(release) + "/choose",
		Body: []byte(body), Success: []int{200}}
}

// NeverPlan is "Never pick this one": a turn-down with no body, so no reason is ever sent.
func NeverPlan(release int64) WritePlan {
	return WritePlan{Entry: "releases.never", Method: "POST", Path: "/api/v1/releases/" + id64(release) + "/turn-down",
		Success: []int{200}}
}

// BlockPlan is Block group: a turn-down that also blocks the release's group upstream. The TV
// never sends group text; upstream parses the group itself.
func BlockPlan(release int64) WritePlan {
	return WritePlan{Entry: "releases.block_group", Method: "POST",
		Path: "/api/v1/releases/" + id64(release) + "/turn-down", Body: []byte(`{"block_group":true}`), Success: []int{200}}
}

// Group is the upstream group of release id in the list ("" when it has none or is not listed).
// Only a keyed digest of it may leave the proxy.
func (l *ReleaseList) Group(id int64) string {
	for _, u := range l.releases {
		if u.id == id {
			return str(u.read["group"])
		}
	}
	return ""
}

// SearchState, PickState, NeverState and BlockState are the releases.v2 success states.
type SearchState struct {
	Scope    string `json:"scope"`
	Building bool   `json:"building"`
}

type PickState struct {
	Release  string `json:"release"`
	Status   string `json:"status"`
	Delivery string `json:"delivery"`
}

type NeverState struct {
	Release string `json:"release"`
	Status  string `json:"status"`
}

type BlockState struct {
	Release  string `json:"release"`
	Status   string `json:"status"`
	GroupKey string `json:"group_key"`
}

// Enum rows of a show add and a show ask (request.v2): the TV sends one of a row's choices.
var (
	ShowSeasons    = map[string]bool{"all": true, "future": true, "latest": true, "none": true}
	ShowNewSeasons = map[string]bool{"all": true, "none": true}
	ShowOrders     = map[string]bool{"aired": true, "daily": true, "absolute": true}
	ShowDetails    = map[string]bool{"tmdb": true, "tvmaze": true, "tvdb": true}
	AskScopes      = map[string]bool{"all": true, "future": true}
	RequestModes   = map[string]bool{"add": true, "ask": true}
)

// ShowAdd is a show add's enum choices.
type ShowAdd struct{ Seasons, NewSeasons, Order, Details string }

type addBody struct {
	ID            string `json:"id"`
	Folder        int64  `json:"library_folder_id"`
	Rules         int64  `json:"pick_rules_id"`
	KeepUpToDate  bool   `json:"keep_up_to_date"`
	SearchOnAdd   bool   `json:"search_on_add"`
	Seasons       string `json:"seasons,omitempty"`
	NewSeasons    string `json:"new_seasons,omitempty"`
	EpisodeOrder  string `json:"episode_order,omitempty"`
	DetailsSource string `json:"details_source,omitempty"`
	Follow        bool   `json:"follow"`
}

// AddPlan is request.v2's add of kind:tmdb into upstream folder and pick rules, with the saved
// keep_up_to_date and search_on_add sent explicitly and follow always true. show is used for a show
// only. release_gate, gate_delay_days, more_versions, tags, quality and four_k are never sent.
func AddPlan(kind, tmdb string, folder, rules int64, keep, search bool, show ShowAdd) (WritePlan, error) {
	b := addBody{ID: "tmdb:" + tmdb, Folder: folder, Rules: rules, KeepUpToDate: keep, SearchOnAdd: search, Follow: true}
	path, entry := "/api/v1/titles", "request.add_movie"
	if kind == "show" {
		path, entry = "/api/v1/shows", "request.add_show"
		b.Seasons, b.NewSeasons, b.EpisodeOrder, b.DetailsSource = show.Seasons, show.NewSeasons, show.Order, show.Details
	}
	body, err := contract.Encode(b)
	if err != nil {
		return WritePlan{}, err
	}
	return WritePlan{Entry: entry, Method: "POST", Path: path, Body: body, Success: []int{201}}, nil
}

// AskPlan is request.v2's ask for kind:tmdb: a whole show (seasons: []) unless future, which asks
// for future seasons only. follow is always true.
func AskPlan(kind, tmdb string, future bool) WritePlan {
	body := `{"id":"tmdb:` + tmdb + `","kind":"` + kind + `"`
	switch {
	case kind == "show" && future:
		body += `,"future_only":true`
	case kind == "show":
		body += `,"seasons":[]`
	}
	body += `,"follow":true}`
	return WritePlan{Entry: "request.ask", Method: "POST", Path: "/api/v1/asks", Body: []byte(body), Success: []int{200, 201}}
}

// HasChoice reports whether the panel row id offers value.
func (p *RequestPanel) HasChoice(id, value string) bool {
	for _, r := range p.Rows {
		if r.ID != id {
			continue
		}
		switch cs := r.Choices.(type) {
		case []OptionChoice:
			for _, c := range cs {
				if c.Value == value {
					return true
				}
			}
		case []string:
			for _, c := range cs {
				if c == value {
					return true
				}
			}
		}
	}
	return false
}

// RequestState is requestResponse.state.
type RequestState struct {
	Title string `json:"title"`
	Mark  string `json:"mark"`
	Via   string `json:"via"`
}

// FollowPlan follows (PUT) or unfollows (DELETE) kind:tmdb on the key's account; no body.
func FollowPlan(kind, tmdb string, follow bool) WritePlan {
	p := WritePlan{Entry: "title.follow", Method: "PUT", Path: "/api/v1/metadata/" + kind + "/" + tmdb + "/follow",
		Success: []int{200}}
	if !follow {
		p.Entry, p.Method = "title.unfollow", "DELETE"
	}
	return p
}

// HidePlan hides kind:tmdb for the whole household: kind and tmdb_id only, no name, no user_id.
func HidePlan(kind, tmdb string) WritePlan {
	return WritePlan{Entry: "title.hide", Method: "POST", Path: "/api/v1/hidden",
		Body: []byte(`{"kind":"` + kind + `","tmdb_id":"` + tmdb + `"}`), Success: []int{200, 201}}
}

// DeletePlan applies the delete of Library title title: files go to holding, never_add is false and
// protection is never acknowledged.
func DeletePlan(title int64) WritePlan {
	return WritePlan{Entry: "title.delete", Method: "POST", Path: "/api/v1/titles/" + id64(title) + "/delete",
		Body:    []byte(`{"apply":true,"delete_files":true,"never_add":false,"acknowledge_protection":false}`),
		Success: []int{200}}
}

// FollowState, HideState and DeleteState are the actions.v2 success states.
type FollowState struct {
	Title     string `json:"title"`
	Following bool   `json:"following"`
}

type HideState struct {
	Title  string `json:"title"`
	Hidden bool   `json:"hidden"`
}

type DeleteState struct {
	Title string `json:"title"`
	Mark  string `json:"mark"`
	Files string `json:"files"`
	// ActiveDownloads is the plan's count of downloads left in the Downloader, when upstream gave
	// one in range; absent otherwise.
	ActiveDownloads *int64 `json:"active_downloads,omitempty"`
}

// MaxActiveDownloads is actions.v2's largest active_downloads.
const MaxActiveDownloads = 1000

// TitleActionsBytes caps a title-actions answer (actions.v2: at most 2 KiB).
const TitleActionsBytes = 2 * 1024

// TitleActionsResponse is actions.v2's titleActionsResponse.
type TitleActionsResponse struct {
	SchemaVersion int      `json:"schema_version"`
	GeneratedAt   string   `json:"generated_at"`
	ID            string   `json:"id"`
	InLibrary     bool     `json:"in_library"`
	Asked         *bool    `json:"asked,omitempty"`
	Following     *bool    `json:"following,omitempty"`
	Actions       []string `json:"actions"`
}

// NoStore and CORS: a capability answer is never kept and is readable by Origin null.
func (*TitleActionsResponse) NoStore() bool { return true }
func (*TitleActionsResponse) CORS() bool    { return true }

// followState is the parsed follow read of one title.
type followState struct{ following bool }

// FollowSpec is the follow read of kind:tmdb for the key's account; its value is a follow state, or
// nil (the part is left out) when "following" is not a boolean.
func FollowSpec(kind, tmdb string) Spec {
	return Spec{"request follow " + kind + ":" + tmdb, "/api/v1/metadata/" + kind + "/" + tmdb + "/follow",
		func(raw any) any {
			obj, _ := raw.(map[string]any)
			if b, ok := obj["following"].(bool); ok {
				return &followState{following: b}
			}
			return nil
		}}
}

// TitleActions is the title-actions answer of kind:tmdb: the lookup is required (ErrMissing when
// it has no such title), the follow read optional. Actions follow actions.v2's table and order.
func TitleActions(kind, tmdb string, allowed Allowed, load Loader) (*TitleActionsResponse, []byte, error) {
	k, ok := requestKinds[kind]
	if !ok || allowed == nil || load == nil {
		return nil, nil, ErrBadType
	}
	lspec, fspec := LookupSpec(kind, tmdb), FollowSpec(kind, tmdb)
	got := load([]Spec{lspec, fspec})
	lp, ok := got[lspec.Name]
	if !ok {
		return nil, nil, ErrUnavailable
	}
	if _, absent := lp.Value.(Absent); absent {
		return nil, nil, ErrMissing
	}
	lookup, ok := lp.Value.(*RequestLookup)
	if !ok {
		return nil, nil, ErrUnavailable
	}
	used := map[string]Part{lspec.Name: lp}
	r := &TitleActionsResponse{SchemaVersion: 2, ID: kind + ":" + tmdb, InLibrary: lookup.TitleID > 0, Actions: []string{}}
	if lookup.AskMine {
		t := true
		r.Asked = &t
	}
	if fp, ok := got[fspec.Name]; ok {
		if f, ok := fp.Value.(*followState); ok {
			used[fspec.Name] = fp
			following := f.following
			r.Following = &following
		}
	}
	add := !r.InLibrary && !lookup.NeverAdd && allowed(k.add)
	if add {
		r.Actions = append(r.Actions, "add")
	}
	if !r.InLibrary && !add && !lookup.AskMine && allowed("request.ask") {
		r.Actions = append(r.Actions, "ask")
	}
	if r.InLibrary && allowed("releases.search") && allowed("releases.pick") {
		r.Actions = append(r.Actions, "choose")
	}
	if r.Following != nil && !*r.Following && allowed("title.follow") {
		r.Actions = append(r.Actions, "follow")
	}
	if r.Following != nil && *r.Following && allowed("title.unfollow") {
		r.Actions = append(r.Actions, "unfollow")
	}
	if allowed("title.hide") {
		r.Actions = append(r.Actions, "hide")
	}
	if r.InLibrary && allowed("title.delete") {
		r.Actions = append(r.Actions, "delete")
	}
	r.GeneratedAt, _ = Envelope(used, false)
	body, err := contract.Encode(r)
	if err != nil {
		return nil, nil, err
	}
	if len(body) > TitleActionsBytes {
		return nil, nil, ErrTooLarge
	}
	return r, body, nil
}
