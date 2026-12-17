package views

import (
	"time"

	"holyarrs-tv-proxy-go/internal/contract"
)

// V1Row is a legacy home.v1 row: its id, heading and upstream path.
type V1Row struct{ ID, Heading, Path string }

// V1Rows are the rows of home.v1, in order. /api/v1/home is not read: its cards have no
// TMDB id, so Recently added could not keep the contract's stable ids.
var V1Rows = []V1Row{
	{"trending", "Trending", "/api/v1/discover?row=trending"},
	{"popular", "Popular", "/api/v1/discover?row=popular"},
}

// V1Title is a legacy home.v1 title: the id is a field here, the summary holds up to 1000
// units and only the poster and backdrop are art.
type V1Title struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Summary  string `json:"summary"`
	Kind     string `json:"kind"`
	Year     int    `json:"year,omitempty"`
	Poster   string `json:"poster,omitempty"`
	Backdrop string `json:"backdrop,omitempty"`
}

func parseV1Title(v any) (V1Title, bool) {
	raw, ok := v.(map[string]any)
	if !ok {
		return V1Title{}, false
	}
	kind, _ := raw["kind"].(string)
	number, _ := raw["tmdb_id"].(string)
	name := plain(raw["name"], 200)
	if (kind != "movie" && kind != "show") || !tmdbID.MatchString(number) || name == "" {
		return V1Title{}, false
	}
	out := V1Title{ID: kind + ":" + number, Title: name, Summary: plain(raw["overview"], 1000), Kind: kind,
		Poster: artwork(raw["poster"]), Backdrop: artwork(raw["backdrop"])}
	if year, ok := asInt(raw["year"]); ok && year >= 1870 && year <= 2100 {
		out.Year = int(year)
	}
	return out, true
}

// ParseV1Items are the first twenty distinct usable titles of a decoded /discover body.
// ErrUnavailable if it has no items list, or has items but none usable.
func ParseV1Items(raw any) ([]V1Title, error) {
	obj, _ := raw.(map[string]any)
	list, ok := obj["items"].([]any)
	if !ok {
		return nil, ErrUnavailable
	}
	found, seen := []V1Title{}, map[string]bool{}
	for _, v := range list {
		if t, ok := parseV1Title(v); ok && len(found) < 20 && !seen[t.ID] {
			seen[t.ID] = true
			found = append(found, t)
		}
	}
	if len(list) > 0 && len(found) == 0 {
		return nil, ErrUnavailable
	}
	return found, nil
}

// V1Result is one row's last good answer: when it was fetched, whether it is stale and its titles.
type V1Result struct {
	Fetched time.Time
	Stale   bool
	Items   []V1Title
}

// V1ShownRow is a row of the answer.
type V1ShownRow struct {
	ID      string    `json:"id"`
	Heading string    `json:"heading"`
	Items   []V1Title `json:"items"`
}

// HomeV1Response is home.v1.
type HomeV1Response struct {
	SchemaVersion int          `json:"schema_version"`
	GeneratedAt   string       `json:"generated_at"`
	Source        string       `json:"source"`
	Featured      V1Title      `json:"featured"`
	Rows          []V1ShownRow `json:"rows"`
}

// HomeV1 is the legacy answer from the results by row id (a missing row is a hole), and its
// encoding. A title seen in two rows is the first copy in both. ErrUnavailable if no row has titles.
func HomeV1(results map[string]V1Result) (*HomeV1Response, []byte, error) {
	var rows []V1ShownRow
	var times []time.Time
	seen := map[string]V1Title{}
	stale, partial := false, false
	for _, def := range V1Rows {
		res, ok := results[def.ID]
		if !ok || len(res.Items) == 0 {
			partial = true
			continue
		}
		stale = stale || res.Stale
		times = append(times, res.Fetched)
		items := make([]V1Title, 0, len(res.Items))
		for _, t := range res.Items {
			first, ok := seen[t.ID]
			if !ok {
				seen[t.ID], first = t, t
			}
			items = append(items, first)
		}
		rows = append(rows, V1ShownRow{ID: def.ID, Heading: def.Heading, Items: items})
	}
	if len(rows) == 0 {
		return nil, nil, ErrUnavailable
	}
	featured := rows[0].Items[0]
	found := false
	for _, row := range rows {
		for _, t := range row.Items {
			if !found && t.Backdrop != "" {
				featured, found = t, true
			}
		}
	}
	oldest := times[0]
	for _, at := range times {
		if at.Before(oldest) {
			oldest = at
		}
	}
	source := "live"
	if stale {
		source = "stale"
	} else if partial {
		source = "partial"
	}
	home := &HomeV1Response{SchemaVersion: 1, GeneratedAt: oldest.UTC().Format("2006-01-02T15:04:05Z"), Source: source,
		Featured: featured, Rows: rows}
	body, err := contract.Encode(home)
	return home, body, err
}
