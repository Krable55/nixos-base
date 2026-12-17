package views

import (
	"encoding/json"
	"strings"
	"testing"

	"holyarrs-tv-proxy-go/internal/contract"
)

// bnewFullGenre is the browse.v2 answer for a genre of six rows of twenty titles whose summaries
// are k characters, before any trimming.
func bnewFullGenre(t *testing.T, k int) *BrowseResponse {
	t.Helper()
	var rows []any
	for r := 0; r < 6; r++ {
		var items []any
		for i := 0; i < 20; i++ {
			items = append(items, map[string]any{"tmdb_id": bnewItoa(1000*r + i + 1), "kind": "movie", "name": strings.Repeat("世", 100) + bnewItoa(r*20+i),
				"overview": strings.Repeat("界", k), "genres": []any{strings.Repeat("世", 24), "Drama"}, "card_art": "https://image.tmdb.org/t/p/w780/" + strings.Repeat("c", 70) + ".jpg"})
		}
		rows = append(rows, map[string]any{"id": "r" + bnewItoa(r), "type": "row", "title": "Row", "items": items})
	}
	value, ok := GenreSpec("movies", "28").Parse(bnewJSON(t, map[string]any{"genre": map[string]any{"name": "Big"}, "rows": rows})).(*BrowseValue)
	if !ok {
		t.Fatal("genre did not parse")
	}
	titles := Titles{}
	listed := Assemble(value.Rows, titles)
	return &BrowseResponse{SchemaVersion: 2, GeneratedAt: "2026-01-15T12:00:00Z", Source: "live", Type: "movies", Name: value.Name, Titles: titles, Rows: listed}
}

func TestBrowseFitIsExactAndMaximal(t *testing.T) {
	full := bnewFullGenre(t, 300)
	size, err := contract.Size(full)
	if err != nil || size < 100_000 {
		t.Fatalf("test needs a large answer, got %d bytes (%v)", size, err)
	}
	for _, limit := range []int{size + 1000, size} {
		got, body, err := fitBrowse(full, limit)
		if err != nil || len(body) != size || got.Source != "live" || len(got.Rows[0].Items) != ItemCap {
			t.Errorf("limit %d: %d bytes, source %q, %d items (%v): an answer that fits is not touched", limit, len(body), got.Source, len(got.Rows[0].Items), err)
		}
	}
	for _, limit := range []int{size - 1, size - 5000, size / 2, size / 4, 20_000} {
		got, body, err := fitBrowse(full, limit)
		if err != nil {
			t.Fatal(err)
		}
		count := len(got.Rows[0].Items)
		if len(body) > limit || got.Source != "partial" || len(got.Rows) != 6 || count >= ItemCap {
			t.Errorf("limit %d: %d bytes, source %q, %d rows of %d items", limit, len(body), got.Source, len(got.Rows), count)
		}
		if more, _ := contract.Size(trimBrowse(full, count+1)); more <= limit {
			t.Errorf("limit %d: %d items fit but %d were kept", limit, count+1, count)
		}
		for _, r := range got.Rows {
			if len(r.Items) != count {
				t.Errorf("limit %d: rows are trimmed alike, got %d and %d", limit, len(r.Items), count)
			}
		}
		referenced := map[string]bool{}
		for _, r := range got.Rows {
			for _, it := range r.Items {
				referenced[it.ID] = true
			}
		}
		if len(got.Titles) != len(referenced) {
			t.Errorf("limit %d: %d titles kept for %d referenced", limit, len(got.Titles), len(referenced))
		}
	}
	// So small that nothing fits: a row always keeps one title, and no row is dropped.
	got, body, err := fitBrowse(full, 10)
	if err != nil || len(got.Rows) != 6 || len(got.Rows[5].Items) != 1 || len(got.Titles) != 6 || got.Source != "partial" || len(body) == 0 {
		t.Errorf("tiny limit: %v rows=%d titles=%d %v", err, len(got.Rows), len(got.Titles), got.Source)
	}
	// A stale answer stays stale when trimmed, and one already partial stays partial.
	for _, source := range []string{"stale", "partial"} {
		s := *full
		s.Source = source
		if got, _, _ := fitBrowse(&s, size/2); got.Source != source {
			t.Errorf("source %q became %q", source, got.Source)
		}
	}
}

func TestBrowseFitThroughTheBuilderStaysWithinTheCap(t *testing.T) {
	for _, k := range []int{100, 250, 300, 320} {
		full := bnewFullGenre(t, k)
		var rows []any
		for _, r := range full.Rows {
			var items []any
			for _, it := range r.Items {
				title := full.Titles[it.ID]
				items = append(items, map[string]any{"tmdb_id": strings.TrimPrefix(it.ID, "movie:"), "kind": "movie", "name": title.Title, "overview": title.Summary,
					"genres": title.Genres, "card_art": "https://image.tmdb.org/t/p/w780/" + strings.Repeat("c", 70) + ".jpg"})
			}
			rows = append(rows, map[string]any{"id": r.ID, "type": "row", "title": r.Heading, "items": items})
		}
		body, _ := json.Marshal(map[string]any{"genre": map[string]any{"name": "Big"}, "rows": rows})
		f := bnewOnly(t, bnewGenrePath, string(body))
		resp, out, err := Browse("movies", "", "28", f.load)
		if err != nil || len(out) > BrowseBytes || len(resp.Rows) != 6 {
			t.Errorf("k=%d: %v %d bytes %d rows", k, err, len(out), len(resp.Rows))
		}
		bnewCheck(t, "browse", out, BrowseBytes, false)
	}
}
