package views

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
)

// G-05: a Downloads row names its title only by HolyArrs id. Writes on, the proxy reads each shown
// row's title (GET /api/v1/titles/{id}) and sends the row's to, kind:tmdb, so the TV can open the
// title page (go). Only kind and the tmdb id are kept from that read; the HolyArrs id never leaves
// the proxy.

// DownloadTitle is the kept part of a title read: its kind and its tmdb id as canonical decimal
// ("" when it has none usable: a valid read that maps to nothing, cached as such).
type DownloadTitle struct{ Kind, TMDB string }

// DownloadTitles reads the given distinct HolyArrs title ids and returns the ones it could map
// (a title it could not read, or read but not map, may be left out). It owns caching and deadlines.
type DownloadTitles func(ids []int64) map[int64]DownloadTitle

// DownloadTitlePath is the upstream read of HolyArrs title id.
func DownloadTitlePath(id int64) string { return "/api/v1/titles/" + strconv.FormatInt(id, 10) }

// downloadTMDB is a tmdb id's canonical form: 1 to 12 ASCII digits, the first nonzero.
var downloadTMDB = regexp.MustCompile(`^[1-9][0-9]{0,11}\z`)

// ParseDownloadTitle is the title read of positive id: nil (the body's shape is wrong: never
// cached) unless raw is an object whose id is the JSON integer id, whose kind is movie or show and
// whose ids is an object, null or missing (upstream serialises a title's nil id map as null: a
// valid title with no mapping). Then TMDB is ids.tmdb when it is a JSON integer or a string in
// canonical form (downloadTMDB) and trusted, else "". As HolyArrs' Title.TrustedTMDB, a show's
// tmdb equal to its own ids.tvdb or ids.tvmaze is not trusted: it was copied into the wrong field
// and on TMDB names another show.
func ParseDownloadTitle(id int64, raw any) *DownloadTitle {
	obj, ok := raw.(map[string]any)
	if id <= 0 || !ok {
		return nil
	}
	if got, ok := asInt(obj["id"]); !ok || got != id {
		return nil
	}
	kind, _ := obj["kind"].(string)
	if kind != "movie" && kind != "show" {
		return nil
	}
	out := &DownloadTitle{Kind: kind}
	var ids map[string]any
	switch v := obj["ids"].(type) {
	case nil: // null or missing
		return out
	case map[string]any:
		ids = v
	default:
		return nil
	}
	tmdb := downloadIDText(ids["tmdb"])
	if !downloadTMDB.MatchString(tmdb) {
		return out
	}
	if kind == "show" && (tmdb == downloadIDText(ids["tvdb"]) || tmdb == downloadIDText(ids["tvmaze"])) {
		return out
	}
	out.TMDB = tmdb
	return out
}

// downloadIDText is an ids value as text: a string as it is, a JSON integer literal as written,
// anything else "".
func downloadIDText(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case json.Number:
		if _, ok := asInt(v); ok {
			return string(v)
		}
	}
	return ""
}

// shownTitles is one titles call over the distinct positive title ids of the shown rows.
func shownTitles(shown [][]DownloadRow, titles DownloadTitles) map[int64]DownloadTitle {
	var ids []int64
	for _, rows := range shown {
		for _, row := range rows {
			if row.Title > 0 && !slices.Contains(ids, row.Title) {
				ids = append(ids, row.Title)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return titles(ids)
}

// rowTo is row's to: its title's kind:tmdb when the title maps and is of the row's kind, else "".
func rowTo(row DownloadRow, to map[int64]DownloadTitle) string {
	t, ok := to[row.Title]
	if row.Title <= 0 || !ok || t.Kind != row.Item.Kind || t.TMDB == "" {
		return ""
	}
	return t.Kind + ":" + t.TMDB
}

// BuildDownloadsGo is BuildDownloadsActs with G-05's to and go: writes on (allowed not nil) and
// titles given, it calls titles once with the shown rows' distinct title ids. A row whose title is
// left out, is of another kind or has no tmdb id is unchanged. Writes off it is BuildDownloads.
func BuildDownloadsGo(kind string, parts map[string]Part, allowed Allowed, titles DownloadTitles) (*DownloadsResponse, []byte, error) {
	return buildDownloadsGo(kind, parts, DownloadsBytes, allowed, titles)
}
