package views

import (
	"regexp"
	"strings"

	"holyarrs-tv-proxy-go/internal/text"
)

const (
	libraryTicksCap    = 1_000_000_000_000 // play.v2 ticks
	libraryTotalCap    = 1_000_000
	libraryOverviewCap = 1000
)

var libraryTMDB = regexp.MustCompile(`^[1-9][0-9]{0,11}\z`)

// libraryRecent and libraryContinue are the parsed list parts. Their lists hold each id once, at most
// LibraryRowCap, and may be empty.
type libraryRecent struct {
	total int64
	list  []LibraryMovie
}

type libraryContinue struct{ list []LibraryMovie }

// parseLibraryRecent is nil unless the answer is the user's movies with their count. It refuses what
// would make the count wrong or an empty library out of a fault: no count, a count below what is
// listed, a count with nothing listed, or anything that is not a movie (the type filter the count
// depends on was not applied).
func parseLibraryRecent(raw any) *libraryRecent {
	items, total, ok := libraryItems(raw)
	if !ok || total < int64(len(items)) || total > 0 && len(items) == 0 {
		return nil
	}
	for _, item := range items {
		if item["Type"] != "Movie" {
			return nil
		}
	}
	list, ok := libraryList(items, func(LibraryMovie) bool { return true })
	if !ok {
		return nil
	}
	return &libraryRecent{total: total, list: list}
}

// parseLibraryContinue keeps the movies with a position. The media server's resumable set also holds
// episodes, and seasons and series at position 0.
func parseLibraryContinue(raw any) *libraryContinue {
	items, _, ok := libraryItems(raw)
	if !ok {
		return nil
	}
	list, ok := libraryList(items, func(m LibraryMovie) bool { return m.ResumeTicks > 0 })
	if !ok {
		return nil
	}
	return &libraryContinue{list: list}
}

// libraryItems are the objects and the count of a list answer.
func libraryItems(raw any) ([]map[string]any, int64, bool) {
	obj, _ := raw.(map[string]any)
	if _, ok := obj["Items"].([]any); !ok {
		return nil, 0, false
	}
	total, ok := downloadWhole(obj["TotalRecordCount"], 0, libraryTotalCap)
	return objects(obj["Items"]), total, ok
}

// libraryList are the usable movies of items that keep accepts. ok is false if a movie has no
// UserData: the answer was not read for a user.
func libraryList(items []map[string]any, keep func(LibraryMovie) bool) ([]LibraryMovie, bool) {
	list, seen := []LibraryMovie{}, map[string]bool{}
	for _, item := range items {
		if item["Type"] != "Movie" {
			continue
		}
		if _, ok := item["UserData"].(map[string]any); !ok {
			return nil, false
		}
		m, ok := libraryMovie(item)
		if !ok || !keep(m) || seen[m.ID] || len(list) == LibraryRowCap {
			continue
		}
		seen[m.ID] = true
		list = append(list, m)
	}
	return list, true
}

// libraryMovie is one movie from its upstream item, or false without an id or a title. An invalid
// optional field is left out alone.
func libraryMovie(item map[string]any) (LibraryMovie, bool) {
	m := LibraryMovie{ID: str(item["Id"]), Kind: "movie", Title: plain(item["Name"], 200)}
	if !libraryID.MatchString(m.ID) || m.Title == "" {
		return LibraryMovie{}, false
	}
	if year, ok := downloadWhole(item["ProductionYear"], 1870, 2100); ok {
		m.Year = int(year)
	}
	m.RuntimeTicks, _ = downloadWhole(item["RunTimeTicks"], 1, libraryTicksCap)
	user, _ := item["UserData"].(map[string]any)
	m.Played = user["Played"] == true
	m.ResumeTicks = libraryResume(user["PlaybackPositionTicks"], m.RuntimeTicks)
	ids, _ := item["ProviderIds"].(map[string]any)
	if tmdb := str(ids["Tmdb"]); libraryTMDB.MatchString(tmdb) {
		m.To = "movie:" + tmdb
	}
	return m, true
}

// libraryResume is the stored position, or 0 (from the start) if it is negative, not an integer, over
// the ticks cap, or at or past a known runtime.
func libraryResume(v any, runtime int64) int64 {
	ticks, ok := downloadWhole(v, 0, libraryTicksCap)
	if !ok || runtime > 0 && ticks >= runtime {
		return 0
	}
	return ticks
}

// parseLibraryItem is the *LibraryDetail of the movie id, Absent if id names something that is not a
// movie the list could show, or nil for an unusable answer: another item's, or one without UserData,
// whose position would be a guess.
func parseLibraryItem(raw any, id string) any {
	item, _ := raw.(map[string]any)
	kind := str(item["Type"])
	if str(item["Id"]) != id || kind == "" {
		return nil
	}
	if kind != "Movie" {
		return Absent{}
	}
	if _, ok := item["UserData"].(map[string]any); !ok {
		return nil
	}
	m, ok := libraryMovie(item)
	if !ok {
		return Absent{}
	}
	out := &LibraryDetail{LibraryMovie: m, Overview: libraryOverview(item["Overview"])}
	genres, _ := item["Genres"].([]any)
	for _, g := range genres {
		if s := plain(g, 24); s != "" && len(out.Genres) < 3 {
			out.Genres = append(out.Genres, s)
		}
	}
	return out
}

// libraryOverview is summary with library.v2's longer cap.
func libraryOverview(v any) string {
	full := plain(v, text.JSONUnits)
	if text.PlainText(full, libraryOverviewCap) == full {
		return full
	}
	cut := text.PlainText(full, libraryOverviewCap-1)
	if next := []rune(full[len(cut):]); len(next) > 0 && !pySpace(next[0]) {
		if i := strings.LastIndexFunc(cut, pySpace); i >= 0 {
			cut = cut[:i]
		}
	}
	return strings.TrimRightFunc(cut, pySpace) + "…"
}
