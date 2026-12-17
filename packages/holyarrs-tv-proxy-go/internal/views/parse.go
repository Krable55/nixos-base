package views

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"holyarrs-tv-proxy-go/internal/text"
)

var tmdbID = regexp.MustCompile(`^[1-9][0-9]{0,17}\z`)

// ParseTitle is one public Title from an upstream ItemView, or false. Only named
// fields are copied. The freshness strip depends on the row that sent the item,
// so it is returned in Extra, not in the Title.
func ParseTitle(raw map[string]any) (Entry, bool) {
	kind, _ := raw["kind"].(string)
	number, _ := raw["tmdb_id"].(string)
	name := plain(raw["name"], 200)
	if (kind != "movie" && kind != "show") || name == "" || !tmdbID.MatchString(number) {
		return Entry{}, false
	}
	out := Title{Title: name, Kind: kind, Summary: summary(raw["overview"])}
	if year, ok := asInt(raw["year"]); ok && year >= 1870 && year <= 2100 {
		out.Year = int(year)
	}
	if list, ok := raw["genres"].([]any); ok {
		var genres []string
		for _, g := range list {
			if s := plain(g, 24); s != "" {
				genres = append(genres, s)
			}
		}
		if len(genres) > 3 {
			genres = genres[:3]
		}
		out.Genres = genres
	}
	for _, art := range []struct {
		field, size string
		dst         *string
	}{{"poster", "w342", &out.Poster}, {"backdrop", "w1280", &out.Backdrop}, {"card_art", "w780", &out.CardArt},
		{"card_logo", "w500", &out.CardLogo}} {
		if path := artwork(raw[art.field]); path != "" {
			*art.dst = resize(path, art.size)
		}
	}
	if out.CardArt != "" {
		has := raw["art_has_title"] == true
		out.ArtHasTitle = &has
	}
	out.Mark = mark(raw)
	var extra Extra
	if fresh, ok := raw["fresh"].(map[string]any); ok {
		if kind, words := token(fresh["kind"]), plain(fresh["text"], 24); kind != "" && words != "" {
			extra.Fresh = &Fresh{Kind: kind, Text: words}
		}
	}
	// A hint only: the YouTube key never leaves the proxy.
	if key, ok := raw["trailer_key"].(string); ok && key != "" {
		out.Trailer = true
	}
	return Entry{ID: kind + ":" + number, Title: out, Extra: extra}, true
}

// ParseEntries are the usable titles of an upstream list of ItemViews.
func ParseEntries(v any) []Entry {
	var out []Entry
	for _, raw := range objects(v) {
		if e, ok := ParseTitle(raw); ok {
			out = append(out, e)
		}
	}
	return out
}

// firstCopies keeps the first copy of each title id, at most limit.
func firstCopies(entries []Entry, limit int) []Entry {
	seen := map[string]bool{}
	var out []Entry
	for _, e := range entries {
		if !seen[e.ID] {
			seen[e.ID] = true
			out = append(out, e)
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// ParsedRow is an upstream row: its id as sent, its public fields and its titles.
// A Marker row (top_services) has no titles: it is filled from the service's top list.
type ParsedRow struct {
	Upstream string
	Meta     RowMeta
	Entries  []Entry
	Marker   bool
}

// ParseRows are the usable rows of an upstream list, in order.
func ParseRows(v any) []ParsedRow {
	var out []ParsedRow
	for _, raw := range objects(v) {
		if row, ok := parseRow(raw); ok {
			out = append(out, row)
		}
	}
	return out
}

func parseRow(raw map[string]any) (ParsedRow, bool) {
	kind, heading := token(raw["type"]), plain(raw["title"], 60)
	upstream, isString := raw["id"].(string)
	if kind == "" || kind == "hidden" || heading == "" || !isString {
		return ParsedRow{}, false
	}
	meta := RowMeta{Type: kind, Layout: "wide", Heading: heading, Subtitle: plain(raw["subtitle"], 80)}
	if kind == "top_services" {
		return ParsedRow{Upstream: upstream, Meta: meta, Marker: true}, true
	}
	entries := firstCopies(ParseEntries(raw["items"]), ItemCap)
	if len(entries) == 0 {
		return ParsedRow{}, false
	}
	return ParsedRow{Upstream: upstream, Meta: meta, Entries: entries}, true
}

// Unique are the rows whose upstream id is not in seen, which gains them. Markers
// are never listed.
func Unique(rows []ParsedRow, seen map[string]bool) []ParsedRow {
	var out []ParsedRow
	for _, row := range rows {
		if !row.Marker && !seen[row.Upstream] {
			seen[row.Upstream] = true
			out = append(out, row)
		}
	}
	return out
}

// Head is the parsed explore head: its own rows, how many tail rows follow, whether
// HolyArrs is still building and the hero titles.
type Head struct {
	Rows     []ParsedRow
	TailRows int64
	Building bool
	Hero     []Entry
}

// ParseHead is nil if raw is not a usable head.
func ParseHead(raw any) *Head {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	if _, ok := obj["head"].([]any); !ok {
		return nil
	}
	head := &Head{Rows: ParseRows(obj["head"]), Building: obj["building"] == true, Hero: parseHero(obj["hero"], obj["taste"])}
	if count, ok := asInt(obj["tail_rows"]); ok && count >= 0 {
		head.TailRows = count
	}
	return head
}

// parseHero is at most HeroCap distinct titles, each with the web's reason under it.
func parseHero(v, taste any) []Entry {
	var wanted []string
	if list, ok := taste.([]any); ok {
		for _, g := range list {
			if s, ok := g.(string); ok {
				wanted = append(wanted, s)
			}
		}
	}
	var picked []Entry
	for _, raw := range objects(v) {
		entry, ok := ParseTitle(raw)
		if !ok || len(picked) >= HeroCap || slices.ContainsFunc(picked, func(p Entry) bool { return p.ID == entry.ID }) {
			continue
		}
		entry.Extra.Badge = reason(raw, entry, wanted)
		picked = append(picked, entry)
	}
	return picked
}

// reason is a new season, else two shared taste genres (one of a short taste).
func reason(raw map[string]any, e Entry, taste []string) string {
	if e.Title.Kind == "show" && e.Extra.Fresh != nil && e.Extra.Fresh.Kind == "new_season" {
		return "New season"
	}
	genres, ok := raw["genres"].([]any)
	if !ok || len(taste) == 0 {
		return ""
	}
	shared := 0
	for _, want := range taste {
		if slices.Contains(genres, any(want)) {
			shared++
		}
	}
	if shared >= min(2, len(taste)) {
		return "Picked for you"
	}
	return ""
}

// Tail is one parsed explore tail page.
type Tail struct {
	Rows []ParsedRow
	More bool
}

// ParseTail is nil if raw is not a usable tail page.
func ParseTail(raw any) *Tail {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	if _, ok := obj["rows"].([]any); !ok {
		return nil
	}
	return &Tail{Rows: ParseRows(obj["rows"]), More: obj["more"] == true}
}

// Kicker is the id prefix and label of a Browse section's tiles.
type Kicker struct{ Prefix, Label string }

// Kickers are the Browse sections, by upstream id.
var Kickers = map[string]Kicker{"genres": {"genre", "Genre"}, "moods": {"mood", "Mood"}, "stories": {"story", "Story"},
	"worlds": {"world", "World"}, "eras": {"era", "Era"}, "world": {"around", "Around the world"},
	"collections": {"collection", "Collection"}}

// Strip is the parsed home strip: at most StripCap tiles.
type Strip struct {
	Tiles   []StripTile
	Partial bool
}

// ParseStrip is nil if raw is not a usable strip. home is all, movies or shows.
func ParseStrip(home string, raw any) *Strip {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	if _, ok := obj["tiles"].([]any); !ok {
		return nil
	}
	tiles, taken := []StripTile{}, map[string]bool{}
	for _, tile := range objects(obj["tiles"]) {
		label := plain(tile["name"], 32)
		if label == "" || len(tiles) == StripCap {
			continue
		}
		kicker, ok := Kickers[str(tile["section"])]
		if !ok {
			kicker = Kicker{"browse", "Browse"}
		}
		key := plain(tile["category"], 64)
		if key == "" {
			key = label
		}
		key = tileKey(key)
		wanted := kicker.Prefix
		if key != "" {
			wanted += ":" + key
		}
		id := text.TileID(wanted, kicker.Prefix, taken)
		taken[id] = true
		out := StripTile{ID: id, Kicker: kicker.Label, Label: label, Art: picture(tile), To: tileTarget(home, tile)}
		tiles = append(tiles, out)
	}
	return &Strip{Tiles: tiles, Partial: obj["partial"] == true}
}

// RankedRow is the default service's top list, to fill a top_services marker.
type RankedRow struct {
	Meta    RowMeta
	Entries []Entry
}

// Top is the parsed service-top answer. Row is nil if no service has a usable list.
type Top struct{ Row *RankedRow }

// ParseTop is nil if raw is not a usable service-top answer.
func ParseTop(raw any) *Top {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	if _, ok := obj["services"].([]any); !ok {
		return nil
	}
	for _, service := range objects(obj["services"]) {
		id, positive := serviceID(service["service"])
		name := public(service["name"], 32)
		if !positive || name == "" {
			continue
		}
		numbered := service["ranked"] == true
		var entries []Entry
		have := map[string]bool{}
		for _, item := range objects(service["items"]) {
			entry, ok := ParseTitle(item)
			if !ok || have[entry.ID] || len(entries) == RankedCap {
				continue
			}
			have[entry.ID] = true
			if numbered {
				rank, ok := asInt(item["rank"])
				if !ok || rank < 1 || rank > RankedCap {
					rank = int64(len(entries) + 1)
				}
				entry.Extra.Rank = int(rank)
			}
			entries = append(entries, entry)
		}
		if len(entries) == 0 {
			continue
		}
		age, isAge := asInt(service["age_seconds"])
		now := service["source"] == "streaming-availability" && isAge && age >= 0 && age < 86400
		words, layout := "Popular on ", "poster"
		if numbered {
			words, layout = "Trending on ", "ranked"
			if now {
				words = "Trending now on "
			}
		}
		meta := RowMeta{Layout: layout, Subtitle: plain(words+name, 80), Service: &Service{ID: id, Name: name}}
		// The list provider asks to be named under its lists.
		meta.Attribution = public(obj["attribution"], CreditCap)
		return &Top{Row: &RankedRow{Meta: meta, Entries: entries}}
	}
	return &Top{}
}

// serviceID is v as written if it is a positive JSON integer (any size).
func serviceID(v any) (json.Number, bool) {
	if _, ok := asInt(v); !ok {
		return "", false
	}
	n := v.(json.Number)
	if n == "0" || n == "-0" || strings.HasPrefix(string(n), "-") {
		return "", false
	}
	return n, true
}
