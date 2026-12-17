package views

import (
	"slices"

	"holyarrs-tv-proxy-go/internal/contract"
)

// DownloadsGroup is one of the web's status tabs: its count is every matching row; its items are
// at most the group's cap, and fewer if the answer had to be trimmed to fit.
type DownloadsGroup struct {
	ID      string         `json:"id"`
	Heading string         `json:"heading"`
	Count   int            `json:"count"`
	Items   []DownloadItem `json:"items"`
}

// DownloadsResponse is downloads.v2. ActiveCount is the web's sidebar badge, over every kind;
// FreeBytes is omitted when no Downloader reports free space or the clients part is missing.
type DownloadsResponse struct {
	SchemaVersion int    `json:"schema_version"`
	GeneratedAt   string `json:"generated_at"`
	Source        string `json:"source"`
	Type          string `json:"type"`
	ActiveCount   int    `json:"active_count"`
	// AttentionCount is set only when writes are on.
	AttentionCount *int             `json:"attention_count,omitempty"`
	FreeBytes      int64            `json:"free_bytes,omitempty"`
	Groups         []DownloadsGroup `json:"groups"`
}

// NoStore is true: a downloads answer says what the household fetches and changes by the second;
// neither the TV's HTTP cache nor the proxy's response handling may keep it (Cache-Control: no-store).
func (*DownloadsResponse) NoStore() bool { return true }

// CORS is true: like the other TV reads, the answer is readable by the TV page, whose Origin is
// "null" (Access-Control-Allow-Origin: null when the host is allowed and the only Origin is null).
func (*DownloadsResponse) CORS() bool { return true }

// downloadGroups are the groups in the order the TV shows them: id, heading, stages and item cap.
var downloadGroups = []struct {
	id, heading string
	stages      []string
	limit       int
}{
	{"downloading", "Downloading now", []string{"downloading", "stalled", "checking", "importing"}, 20},
	{"queued", "Queued", []string{"queued", "paused"}, 20},
	{"attention", "Needs attention", []string{"failed", "decide"}, 20},
	{"finished", "Recently finished", []string{"done", "seeding"}, 10},
}

var downloadKinds = map[string][]string{"all": {"movie", "show"}, "movies": {"movie"}, "shows": {"show"}}

// downloadParts are the parts BuildDownloads reads, each of the type its spec makes; any other
// name, or a value of another type, counts as absent.
func downloadParts(parts map[string]Part) map[string]Part {
	known := map[string]Part{}
	if p, ok := parts[downloadsViewName]; ok {
		if _, ok := p.Value.(*DownloadRows); ok {
			known[downloadsViewName] = p
		}
	}
	if p, ok := parts[downloadsTitlesName]; ok {
		if _, ok := p.Value.(*DownloadPosters); ok {
			known[downloadsTitlesName] = p
		}
	}
	if p, ok := parts[downloadsClientsName]; ok {
		if _, ok := p.Value.(*DownloadFree); ok {
			known[downloadsClientsName] = p
		}
	}
	return known
}

// BuildDownloads is Downloads.build: the answer for one type from the parts a loader gave, with
// its encoding. It is pure; parts carry their own fetched time and stale flag. Without a view it
// is ErrUnavailable; a type other than all, movies or shows is ErrBadType.
func BuildDownloads(kind string, parts map[string]Part) (*DownloadsResponse, []byte, error) {
	return buildDownloads(kind, parts, DownloadsBytes)
}

// BuildDownloadsActs is BuildDownloads with the downloads.v2 write-rollout extensions:
// attention_count and every item's actions, listed from allowed (an upstream-map entry key's
// capability probe answered "allowed"). A nil allowed means writes are off: the answer is exactly
// BuildDownloads'.
func BuildDownloadsActs(kind string, parts map[string]Part, allowed Allowed) (*DownloadsResponse, []byte, error) {
	return buildDownloadsActs(kind, parts, DownloadsBytes, allowed)
}

// buildDownloads is BuildDownloads with the encoded-size limit as an argument.
func buildDownloads(kind string, parts map[string]Part, limit int) (*DownloadsResponse, []byte, error) {
	return buildDownloadsActs(kind, parts, limit, nil)
}

// buildDownloadsActs is BuildDownloadsActs with the encoded-size limit as an argument.
func buildDownloadsActs(kind string, parts map[string]Part, limit int, allowed Allowed) (*DownloadsResponse, []byte, error) {
	return buildDownloadsGo(kind, parts, limit, allowed, nil)
}

// buildDownloadsGo is buildDownloadsActs that, writes on and titles given, also sets each shown
// row's to (and so lists go) from one titles call over the distinct title ids of the shown rows.
func buildDownloadsGo(kind string, parts map[string]Part, limit int, allowed Allowed, titles DownloadTitles) (*DownloadsResponse, []byte, error) {
	wanted, ok := downloadKinds[kind]
	if !ok {
		return nil, nil, ErrBadType
	}
	parts = downloadParts(parts)
	view, ok := parts[downloadsViewName]
	if !ok {
		return nil, nil, ErrUnavailable
	}
	rows := view.Value.(*DownloadRows).Rows
	posters := map[int64]string{}
	if p, ok := parts[downloadsTitlesName]; ok {
		posters = p.Value.(*DownloadPosters).ByTitle
	}
	_, hasTitles := parts[downloadsTitlesName]
	free, hasFree := parts[downloadsClientsName]
	stamp, source := Envelope(parts, !hasTitles || !hasFree)
	r := &DownloadsResponse{SchemaVersion: 2, GeneratedAt: stamp, Source: source, Type: kind, Groups: []DownloadsGroup{}}
	attention := 0
	for _, row := range rows {
		if row.Now {
			r.ActiveCount++
		}
		if row.Item.Stage == "failed" || row.Item.Stage == "decide" {
			attention++
		}
	}
	if allowed != nil {
		r.AttentionCount = &attention
	}
	if hasFree {
		r.FreeBytes = free.Value.(*DownloadFree).Bytes
	}
	shown := make([][]DownloadRow, len(downloadGroups))
	counts := make([]int, len(downloadGroups))
	for i, g := range downloadGroups {
		var found []DownloadRow
		for _, row := range rows {
			if slices.Contains(g.stages, row.Item.Stage) && slices.Contains(wanted, row.Item.Kind) {
				found = append(found, row)
			}
		}
		if g.id == "finished" { // newest first; a row with no time goes last
			slices.SortStableFunc(found, func(a, b DownloadRow) int {
				switch {
				case a.Item.FinishedAt > b.Item.FinishedAt:
					return -1
				case a.Item.FinishedAt < b.Item.FinishedAt:
					return 1
				}
				return 0
			})
		}
		shown[i], counts[i] = found[:min(len(found), g.limit)], len(found)
	}
	var to map[int64]DownloadTitle
	if allowed != nil && titles != nil {
		to = shownTitles(shown, titles)
	}
	for i, g := range downloadGroups {
		items := []DownloadItem{}
		for _, row := range shown[i] {
			item := row.Item
			if poster := posters[row.Title]; poster != "" {
				item.Poster = poster
			}
			if allowed != nil {
				item.To = rowTo(row, to)
				acts := downloadActions(row, allowed, item.To != "")
				item.Actions = &acts
			}
			items = append(items, item)
		}
		r.Groups = append(r.Groups, DownloadsGroup{ID: g.id, Heading: g.heading, Count: counts[i], Items: items})
	}
	body, err := downloadsFit(r, limit)
	return r, body, err
}

// downloadsFit is Downloads.fit: items are dropped one at a time from the end, finished first,
// until the answer encodes within limit or no group has an item left. Counts stay. A live answer
// that lost an item is partial. It returns the final encoding.
func downloadsFit(r *DownloadsResponse, limit int) ([]byte, error) {
	trimmed := false
	for {
		body, err := contract.Encode(r)
		if err != nil || len(body) <= limit {
			if trimmed && r.Source == "live" {
				r.Source = "partial"
				body, err = contract.Encode(r)
			}
			return body, err
		}
		last := -1
		for i := len(r.Groups) - 1; i >= 0; i-- {
			if len(r.Groups[i].Items) > 0 {
				last = i
				break
			}
		}
		if last < 0 {
			if trimmed && r.Source == "live" {
				r.Source = "partial"
				body, err = contract.Encode(r)
			}
			return body, err
		}
		g := &r.Groups[last]
		g.Items = g.Items[:len(g.Items)-1]
		trimmed = true
	}
}
