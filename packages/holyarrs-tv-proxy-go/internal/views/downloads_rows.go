package views

import "slices"

// The three parsers of downloads.py (rows, posters, free) and their specs. Each makes the value a
// cache keeps, or nil for an unusable body.

// downloadBytesCap is the largest size, speed or id passed on: exact in a JavaScript number.
const downloadBytesCap = 1 << 53

// downloadETACap is the longest ETA passed on, in seconds.
const downloadETACap = 30 * 24 * 3600

// DownloadItem is one public row. Progress is always sent; ETA is a pointer because 0 is sent.
type DownloadItem struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Title      string `json:"title"`
	Stage      string `json:"stage"`
	Label      string `json:"label"`
	Progress   int    `json:"progress"`
	Year       int    `json:"year,omitempty"`
	Covers     string `json:"covers,omitempty"`
	Version    string `json:"version,omitempty"`
	Note       string `json:"note,omitempty"`
	Size       int64  `json:"size,omitempty"`
	Speed      int64  `json:"speed,omitempty"`
	ETA        *int64 `json:"eta,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"`
	Poster     string `json:"poster,omitempty"`
	// To is the row's title as kind:tmdb (G-05), set only when writes are on and its HolyArrs title
	// maps to one; it precedes actions in the encoding.
	To string `json:"to,omitempty"`
	// Actions is set (to a possibly empty list) only when writes are on.
	Actions *[]string `json:"actions,omitempty"`
}

// DownloadRow is a cached row: its public item, plus what never leaves the proxy: the HolyArrs
// title id its poster is found by (0 for none), whether the web's "Now" badge counts it, and the
// upstream facts the write-rollout actions are listed from (downloads.v2 "Conditions"): can_act,
// client_locked, downloader_gone (each true only for a JSON true) and the distinct positive slot
// ids of the row's episode lines (a movie row carries none in the view).
type DownloadRow struct {
	Item  DownloadItem
	Title int64
	Now   bool

	CanAct, ClientLocked, DownloaderGone bool
	Slots                                []int64
}

// DownloadRows is the parsed view: rows in upstream order, each public id once.
type DownloadRows struct{ Rows []DownloadRow }

// DownloadPosters is the parsed brief Library list: local poster paths by HolyArrs title id.
type DownloadPosters struct{ ByTitle map[int64]string }

// DownloadFree is the smallest positive free space a Downloader reports, 0 if none does.
type DownloadFree struct{ Bytes int64 }

// downloadPhases are the phases a row may have; downloadNowPhases those on the web's "Now" list.
var (
	downloadPhases = map[string]bool{"waiting": true, "downloading": true, "stalled": true, "paused": true,
		"failed": true, "vanished": true, "removed": true, "waiting_to_import": true, "importing": true,
		"needs_a_decision": true, "import_refused": true, "done": true}
	downloadNowPhases = map[string]bool{"waiting": true, "downloading": true, "stalled": true, "paused": true,
		"waiting_to_import": true, "importing": true}
)

// Upstream names and paths of the three parts.
const (
	downloadsViewName    = "downloads view"
	downloadsTitlesName  = "downloads titles"
	downloadsClientsName = "downloads clients"
)

// DownloadsLiveSpecs are the parts read through the live partition: the view.
func DownloadsLiveSpecs(ids DownloadIDs) []Spec {
	return []Spec{{downloadsViewName, "/api/v1/downloads/view?limit=100&outside_limit=1",
		func(raw any) any { return nilless(parseDownloadView(ids, raw)) }}}
}

// DownloadsSlowSpecs are the parts read through the slow partition: posters, then free space.
func DownloadsSlowSpecs() []Spec {
	return []Spec{
		{downloadsTitlesName, "/api/v1/titles?brief=1", func(raw any) any { return nilless(parseDownloadPosters(raw)) }},
		{downloadsClientsName, "/api/v1/downloads/clients", func(raw any) any { return nilless(parseDownloadFree(raw)) }},
	}
}

// parseDownloadView is Downloads.rows: the view's rows, or nil if it has no list of downloads.
func parseDownloadView(ids DownloadIDs, raw any) *DownloadRows {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	if _, ok := obj["downloads"].([]any); !ok {
		return nil
	}
	out, seen := &DownloadRows{Rows: []DownloadRow{}}, map[string]bool{}
	for _, r := range objects(obj["downloads"]) {
		row, ok := downloadRow(ids, r)
		if ok && !seen[row.Item.ID] {
			seen[row.Item.ID] = true
			out.Rows = append(out.Rows, row)
		}
	}
	return out
}

// downloadRow is Downloads.row. A phase that is not a string is not a phase: Python raises on one
// (an unhashable value) and fails the whole answer; here the row alone is left out.
func downloadRow(ids DownloadIDs, raw map[string]any) (DownloadRow, bool) {
	if raw["client_item"] == true || raw["outside"] == true {
		return DownloadRow{}, false
	}
	number, ok := downloadWhole(raw["id"], 1, downloadBytesCap)
	kind, _ := raw["kind"].(string)
	phase, _ := raw["phase"].(string)
	if !ok || (kind != "movie" && kind != "show") || !downloadPhases[phase] || phase == "removed" {
		return DownloadRow{}, false
	}
	name := popularPlain(raw["title"], 200)
	if name == "" {
		return DownloadRow{}, false // never fall back to the release name
	}
	handle := ids(number)
	if handle == "" {
		return DownloadRow{}, false // no handle could be issued: never send a row without one
	}
	stage := downloadStage(raw)
	item := DownloadItem{ID: handle, Kind: kind, Title: name, Stage: stage, Label: downloadWord(raw, stage),
		Progress: downloadProgress(raw)}
	if year, ok := downloadWhole(raw["year"], 1870, 2100); ok {
		item.Year = int(year)
	}
	if kind == "show" {
		item.Covers = popularPlain(raw["covers"], 80)
	}
	item.Version = popularPlain(raw["version"], 32)
	item.Note = downloadNote(raw)
	item.Size, _ = downloadWhole(raw["size"], 1, downloadBytesCap)
	if stage == "downloading" {
		item.Speed, _ = downloadWhole(raw["speed"], 1, downloadBytesCap)
		if eta, ok := downloadWhole(raw["eta"], 0, downloadETACap); ok {
			item.ETA = &eta
		}
	}
	if stage == "done" || stage == "seeding" {
		item.FinishedAt = downloadStamp(raw["finished_at"])
		if item.FinishedAt == "" {
			item.FinishedAt = downloadStamp(raw["updated_at"])
		}
	}
	title, _ := downloadWhole(raw["title_id"], 1, downloadBytesCap)
	return DownloadRow{Item: item, Title: title, Now: downloadNowPhases[phase],
		CanAct: raw["can_act"] == true, ClientLocked: raw["client_locked"] == true,
		DownloaderGone: raw["downloader_gone"] == true, Slots: downloadSlots(raw["episodes"])}, true
}

// downloadSlots are the distinct positive slot ids of a row's episode lines, in order.
func downloadSlots(v any) []int64 {
	var out []int64
	for _, line := range objects(v) {
		id, ok := downloadWhole(line["slot_id"], 1, downloadBytesCap)
		if ok && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// parseDownloadPosters is Downloads.posters: the first artwork of each movie or show, by title id
// (a later title with the same id wins), or nil if there is no list of titles.
func parseDownloadPosters(raw any) *DownloadPosters {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	if _, ok := obj["titles"].([]any); !ok {
		return nil
	}
	out := &DownloadPosters{ByTitle: map[int64]string{}}
	for _, title := range objects(obj["titles"]) {
		number, ok := downloadWhole(title["id"], 1, downloadBytesCap)
		art, isList := title["artwork"].([]any)
		if kind := title["kind"]; !ok || (kind != "movie" && kind != "show") || !isList {
			continue
		}
		if len(art) > 0 {
			if poster := artwork(art[0]); poster != "" {
				out.ByTitle[number] = poster
			}
		}
	}
	return out
}

// parseDownloadFree is Downloads.free: the smallest positive free space, 0 if no Downloader reports
// one, or nil if there is no list of Downloaders.
func parseDownloadFree(raw any) *DownloadFree {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	if _, ok := obj["clients"].([]any); !ok {
		return nil
	}
	out := &DownloadFree{}
	for _, client := range objects(obj["clients"]) {
		status, ok := client["status"].(map[string]any)
		if !ok {
			continue
		}
		if size, ok := downloadWhole(status["free_space"], 1, downloadBytesCap); ok && (out.Bytes == 0 || size < out.Bytes) {
			out.Bytes = size
		}
	}
	return out
}
