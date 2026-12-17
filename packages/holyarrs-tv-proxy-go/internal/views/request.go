package views

import (
	"errors"
	"regexp"
	"slices"
	"strconv"

	"holyarrs-tv-proxy-go/internal/contract"
	"holyarrs-tv-proxy-go/internal/text"
)

// The Add / Ask panel (request.v2, GET /tv/v2/request/{movie|show}:{tmdb}): one title's request
// status, what the key may do with it, and for an add the folder and pick-rules choices with the
// account's saved defaults preselected. Nothing private is sent: a choice is an opaque op- value
// and a label that passes the safe-label pattern and the credential and address filter, else a
// positional label. Folder paths, health text and free space are never read into the answer.

// RequestBytes is the cap of an encoded request panel (request.v2: at most 8 KiB).
const RequestBytes = 8 * 1024

// requestChoiceCap is the most choices a folder or rules row offers.
const requestChoiceCap = 12

// OptionIDs issues the op- handle of an upstream folder or pick-rules id bound to scope (the
// title's kind and the row, as "movie/folder"); "" when no handle can be issued.
type OptionIDs func(id int64, scope string) string

// OptionChoice is one folder or rules choice: an op- value and a privacy-safe label.
type OptionChoice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// RequestRow is one panel row. Choices is []OptionChoice for folder and rules, else []string
// (enum rows carry no labels: the TV owns their copy).
type RequestRow struct {
	ID       string `json:"id"`
	Choices  any    `json:"choices"`
	Selected string `json:"selected"`
}

// RequestPanel is request.v2's requestPanelResponse.
type RequestPanel struct {
	SchemaVersion int          `json:"schema_version"`
	GeneratedAt   string       `json:"generated_at"`
	ID            string       `json:"id"`
	Status        string       `json:"status"`
	Mode          string       `json:"mode"`
	Rows          []RequestRow `json:"rows"`
}

// NoStore is true: the panel says what the key may do now (Cache-Control: no-store).
func (*RequestPanel) NoStore() bool { return true }

// CORS is true: the TV page (Origin "null") reads it.
func (*RequestPanel) CORS() bool { return true }

// ErrTooLarge: an answer that cannot fit its cap (a 500: the proxy failed).
var ErrTooLarge = errors.New("views: answer over its cap")

// requestKinds are the title kinds, their lookup path and list key, and their add entry.
var requestKinds = map[string]struct{ lookup, list, add string }{
	"movie": {"/api/v1/titles/lookup?term=tmdb:", "movies", "request.add_movie"},
	"show":  {"/api/v1/shows/lookup?term=tmdb:", "shows", "request.add_show"},
}

// RequestLookup is the lookup of one title by TMDB id: what the Library knows of it.
type RequestLookup struct {
	TitleID  int64 // the Library title id; 0 when not in the Library
	NeverAdd bool
	AskMine  bool // an open ask exists and the key's account made it
}

// LookupSpec is the lookup part of a title (shared by the request panel and release lists). Its
// value is *RequestLookup, or Absent when the answer has no entry with this TMDB id.
func LookupSpec(kind, tmdb string) Spec {
	k := requestKinds[kind]
	return Spec{"request lookup " + kind + ":" + tmdb, k.lookup + tmdb,
		func(raw any) any { return parseLookup(raw, k.list, tmdb) }}
}

func parseLookup(raw any, list, tmdb string) any {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	if _, ok := obj[list].([]any); !ok {
		return nil
	}
	for _, e := range objects(obj[list]) {
		ids, _ := e["ids"].(map[string]any)
		if ids == nil || ids["tmdb"] != tmdb {
			continue
		}
		out := &RequestLookup{NeverAdd: e["never_add"] == true}
		out.TitleID, _ = downloadWhole(e["title_id"], 1, downloadBytesCap)
		if ask, ok := e["ask"].(map[string]any); ok {
			out.AskMine = ask["mine"] == true
		}
		return out
	}
	return Absent{}
}

// requestFolder, requestRules and requestDefaults are the parsed add parts; only the fields the
// panel uses are kept.
type requestFolder struct {
	id, rules   int64
	kind, label string
	ok          bool // health is "ok"
}

type requestRule struct {
	id    int64
	name  string
	kinds []string
}

type requestFolders struct{ list []requestFolder }
type requestRules struct{ list []requestRule }

// requestDefaults are the saved folder and rules ids by kind (0: none saved), and the saved
// keep_up_to_date and search_on_add by kind (present only when upstream sends a boolean).
type requestDefaults struct {
	folder, rules map[string]int64
	keep, search  map[string]*bool
}

const (
	foldersName  = "request folders"
	rulesName    = "request pick rules"
	defaultsName = "request title defaults"
)

func requestAddSpecs() []Spec {
	return []Spec{
		{foldersName, "/api/v1/library-folders", func(raw any) any { return nilless(parseFolders(raw)) }},
		{rulesName, "/api/v1/pick-rules", func(raw any) any { return nilless(parseRules(raw)) }},
		{defaultsName, "/api/v1/settings/title-defaults", func(raw any) any { return nilless(parseDefaults(raw)) }},
	}
}

func parseFolders(raw any) *requestFolders {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	if _, ok := obj["library_folders"].([]any); !ok {
		return nil
	}
	out := &requestFolders{}
	for _, f := range objects(obj["library_folders"]) {
		id, ok := downloadWhole(f["id"], 1, downloadBytesCap)
		if !ok {
			continue
		}
		rules, _ := downloadWhole(f["default_pick_rules_id"], 1, downloadBytesCap)
		label, _ := f["label"].(string)
		out.list = append(out.list, requestFolder{id: id, rules: rules, kind: str(f["kind"]), label: label,
			ok: f["health"] == "ok"})
	}
	return out
}

func parseRules(raw any) *requestRules {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	if _, ok := obj["pick_rules"].([]any); !ok {
		return nil
	}
	out := &requestRules{}
	for _, r := range objects(obj["pick_rules"]) {
		id, ok := downloadWhole(r["id"], 1, downloadBytesCap)
		list, isList := r["kinds"].([]any)
		if !ok || !isList {
			continue
		}
		rule := requestRule{id: id, name: str(r["name"]), kinds: []string{}}
		for _, k := range list {
			if s, ok := k.(string); ok {
				rule.kinds = append(rule.kinds, s)
			}
		}
		out.list = append(out.list, rule)
	}
	return out
}

func parseDefaults(raw any) *requestDefaults {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	out := &requestDefaults{folder: map[string]int64{}, rules: map[string]int64{}, keep: map[string]*bool{},
		search: map[string]*bool{}}
	for kind := range requestKinds {
		d, _ := obj[kind].(map[string]any)
		out.folder[kind], _ = downloadWhole(d["library_folder_id"], 1, downloadBytesCap)
		out.rules[kind], _ = downloadWhole(d["pick_rules_id"], 1, downloadBytesCap)
		if b, ok := d["keep_up_to_date"].(bool); ok {
			out.keep[kind] = &b
		}
		if b, ok := d["search_on_add"].(bool); ok {
			out.search[kind] = &b
		}
	}
	return out
}

// safeLabel is request.v2's settled label pattern.
var safeLabel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ()._-]{0,31}\z`)

// choiceLabel is the upstream label if it is safe, else "<fallback> N" (N the 1-based position).
func choiceLabel(label, fallback string, n int) string {
	if safeLabel.MatchString(label) && !text.Private(label) {
		return label
	}
	return fallback + " " + strconv.Itoa(n)
}

// The enum rows of a show add and a show ask (G-08: upstream built-in defaults preselected).
var (
	showAddRows = []RequestRow{
		{ID: "seasons", Choices: []string{"all", "future", "latest", "none"}, Selected: "all"},
		{ID: "new_seasons", Choices: []string{"all", "none"}, Selected: "all"},
		{ID: "order", Choices: []string{"aired", "daily", "absolute"}, Selected: "aired"},
		{ID: "details", Choices: []string{"tmdb", "tvmaze", "tvdb"}, Selected: "tmdb"},
	}
	showAskRow = RequestRow{ID: "ask_scope", Choices: []string{"all", "future"}, Selected: "all"}
)

// RequestPanelPage is the panel of kind:tmdb. It reads the lookup, and the folders, pick rules and
// title defaults only when an add is open to the key. ErrMissing when the lookup has no such
// title; ErrUnavailable when a needed part is missing or unusable; ErrBadType for another kind.
func RequestPanelPage(kind, tmdb string, allowed Allowed, opts OptionIDs, load Loader) (*RequestPanel, []byte, error) {
	p, used, err := requestPanel(kind, tmdb, allowed, opts, load)
	if err != nil {
		return nil, nil, err
	}
	p.GeneratedAt, _ = Envelope(used, false)
	body, err := contract.Encode(p)
	if err != nil {
		return nil, nil, err
	}
	if len(body) > RequestBytes {
		return nil, nil, ErrTooLarge
	}
	return p, body, nil
}

// RequestWrite is what a request write is checked against: the panel as the key sees it now and,
// for an add, the saved keep_up_to_date and search_on_add of the kind (nil when not saved).
type RequestWrite struct {
	Panel        *RequestPanel
	Keep, Search *bool
}

// RequestWriteState builds the current panel of kind:tmdb through load, as RequestPanelPage does.
func RequestWriteState(kind, tmdb string, allowed Allowed, opts OptionIDs, load Loader) (RequestWrite, error) {
	p, used, err := requestPanel(kind, tmdb, allowed, opts, load)
	if err != nil {
		return RequestWrite{}, err
	}
	out := RequestWrite{Panel: p}
	if d, ok := used[defaultsName].Value.(*requestDefaults); ok && p.Mode == "add" {
		out.Keep, out.Search = d.keep[kind], d.search[kind]
	}
	return out, nil
}

// requestPanel is the panel of kind:tmdb (without generated_at) and the parts it used.
func requestPanel(kind, tmdb string, allowed Allowed, opts OptionIDs, load Loader) (*RequestPanel, map[string]Part, error) {
	k, ok := requestKinds[kind]
	if !ok || allowed == nil || opts == nil || load == nil {
		return nil, nil, ErrBadType
	}
	used := map[string]Part{}
	spec := LookupSpec(kind, tmdb)
	got := load([]Spec{spec})
	lp, ok := got[spec.Name]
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
	used[spec.Name] = lp
	p := &RequestPanel{SchemaVersion: 2, ID: kind + ":" + tmdb, Status: "open", Mode: "none", Rows: []RequestRow{}}
	switch {
	case lookup.TitleID > 0:
		p.Status = "in_library"
	case lookup.NeverAdd:
		p.Status = "never_add"
	case lookup.AskMine:
		p.Status = "asked"
	}
	if p.Status == "open" && allowed(k.add) {
		parts := load(requestAddSpecs())
		for _, s := range requestAddSpecs() {
			if _, ok := parts[s.Name]; !ok {
				return nil, nil, ErrUnavailable
			}
			used[s.Name] = parts[s.Name]
		}
		if rows, ok := addRows(kind, parts, opts); ok {
			p.Mode, p.Rows = "add", rows
		}
	}
	if p.Status == "open" && p.Mode == "none" && allowed("request.ask") {
		p.Mode = "ask"
		if kind == "show" {
			p.Rows = []RequestRow{showAskRow}
		}
	}
	return p, used, nil
}

// addRows are the add rows of kind: folder and rules (and the show enum rows). ok is false when
// no folder or no rules of this kind are offered: there is no add panel then.
func addRows(kind string, parts map[string]Part, opts OptionIDs) ([]RequestRow, bool) {
	folders, ok1 := parts[foldersName].Value.(*requestFolders)
	rules, ok2 := parts[rulesName].Value.(*requestRules)
	defaults, ok3 := parts[defaultsName].Value.(*requestDefaults)
	if !ok1 || !ok2 || !ok3 {
		return nil, false
	}
	var fs []requestFolder
	for _, f := range folders.list {
		if f.kind == kind {
			fs = append(fs, f)
		}
	}
	slices.SortStableFunc(fs, func(a, b requestFolder) int { return cmpID(a.id, b.id) })
	fs = fs[:min(len(fs), requestChoiceCap)]
	var rs []requestRule
	for _, r := range rules.list {
		if len(r.kinds) == 0 || slices.Contains(r.kinds, kind) {
			rs = append(rs, r)
		}
	}
	slices.SortStableFunc(rs, func(a, b requestRule) int { return cmpID(a.id, b.id) })
	rs = rs[:min(len(rs), requestChoiceCap)]
	if len(fs) == 0 || len(rs) == 0 {
		return nil, false
	}
	// Folder: the saved default if still offered, else the first healthy, else the first.
	folder := fs[0]
	if i := slices.IndexFunc(fs, func(f requestFolder) bool { return f.id == defaults.folder[kind] }); i >= 0 {
		folder = fs[i]
	} else if i := slices.IndexFunc(fs, func(f requestFolder) bool { return f.ok }); i >= 0 {
		folder = fs[i]
	}
	// Rules: the saved default, else the selected folder's default, else the first offered.
	offered := func(id int64) bool {
		return id > 0 && slices.ContainsFunc(rs, func(r requestRule) bool { return r.id == id })
	}
	rule := rs[0].id
	switch {
	case offered(defaults.rules[kind]):
		rule = defaults.rules[kind]
	case offered(folder.rules):
		rule = folder.rules
	}
	folderRow := RequestRow{ID: "folder"}
	var fc []OptionChoice
	for i, f := range fs {
		h := opts(f.id, kind+"/folder")
		if h == "" {
			continue
		}
		fc = append(fc, OptionChoice{Value: h, Label: choiceLabel(f.label, "Library folder", i+1)})
		if f.id == folder.id {
			folderRow.Selected = h
		}
	}
	rulesRow := RequestRow{ID: "rules"}
	var rc []OptionChoice
	for i, r := range rs {
		h := opts(r.id, kind+"/rules")
		if h == "" {
			continue
		}
		rc = append(rc, OptionChoice{Value: h, Label: choiceLabel(r.name, "Pick rules", i+1)})
		if r.id == rule {
			rulesRow.Selected = h
		}
	}
	if folderRow.Selected == "" || rulesRow.Selected == "" {
		return nil, false
	}
	folderRow.Choices, rulesRow.Choices = fc, rc
	rows := []RequestRow{folderRow, rulesRow}
	if kind == "show" {
		rows = append(rows, showAddRows...)
	}
	return rows, true
}

func cmpID(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
