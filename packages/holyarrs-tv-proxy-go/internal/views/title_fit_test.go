package views

import (
	"strconv"
	"strings"
	"testing"

	"holyarrs-tv-proxy-go/internal/contract"
)

// ttlBigRoutes is movie:501 with 18 similar titles, 25 more from the director and 25 known for the lead,
// each with a long summary: three rows that a small limit has to trim.
func ttlBigRoutes(t testing.TB) map[string]any {
	t.Helper()
	routes := ttlRoutes(t)
	long := strings.Repeat("A long summary of this title. ", 11)
	items := func(first, n int) []any {
		var out []any
		for i := 0; i < n; i++ {
			out = append(out, map[string]any{"tmdb_id": strconv.Itoa(first + i), "kind": "movie", "name": "Title " + strconv.Itoa(first+i),
				"overview": long, "year": ttlNum("2020"), "genres": []any{"Drama", "Crime", "Comedy"},
				"poster": ttlTMDB + "w342/p" + strconv.Itoa(first+i) + ".jpg"})
		}
		return out
	}
	routes[ttlMoviePath] = ttlObject(t, "movie", func(m map[string]any) { m["similar"] = items(1000, 25) })
	routes["/api/v1/metadata/movie/501/more-from"] = ttlObject(t, "more_from", func(m map[string]any) { m["items"] = items(2000, 25) })
	routes["/api/v1/people/1?role=actor&sort=popular&page_size=24&page=1"] = ttlObject(t, "people", func(m map[string]any) {
		var known []any
		for _, it := range items(3000, 25) {
			it := it.(map[string]any)
			known = append(known, map[string]any{"name": it["name"], "overview": it["overview"], "ids": map[string]any{"tmdb": ttlNum(it["tmdb_id"].(string))}})
		}
		m["known_for"] = known
	})
	return routes
}

func ttlSize(t testing.TB, v any) int {
	t.Helper()
	n, err := contract.Size(v)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTitleBytesIsBelowTheContractsHardLimit(t *testing.T) {
	if TitleBytes != 120*1024 {
		t.Errorf("TitleBytes = %d, want 120 KiB", TitleBytes)
	}
	f := ttlNewFake(ttlBigRoutes(t))
	resp, body, err := TitlePage("movie", "501", ttlLabel(), f.load)
	if err != nil {
		t.Fatal(err)
	}
	again, same, err := titleWithin("movie", "501", ttlLabel(), ttlNewFake(ttlBigRoutes(t)).load, TitleBytes)
	if err != nil || string(same) != string(body) || again.Source != resp.Source {
		t.Errorf("TitlePage is titleWithin at TitleBytes")
	}
}

func TestTitleFitKeepsTheMostItemsPerRowThatFit(t *testing.T) {
	full, fullBody, err := titleWithin("movie", "501", ttlLabel(), ttlNewFake(ttlBigRoutes(t)).load, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	if full.Source != "live" || len(full.Rows) != 3 || len(full.Rows[0].Items) != 18 || len(full.Rows[1].Items) != 18 || len(full.Rows[2].Items) != 18 {
		t.Fatalf("the corpus is not big enough: %d rows, source %s", len(full.Rows), full.Source)
	}
	whole := len(fullBody)
	// A limit at the size keeps everything; one byte less trims.
	same, body, err := titleWithin("movie", "501", ttlLabel(), ttlNewFake(ttlBigRoutes(t)).load, whole)
	if err != nil || string(body) != string(fullBody) || same.Source != "live" {
		t.Errorf("limit == size must not trim (%v, source %s)", err, same.Source)
	}
	for _, limit := range []int{whole - 1, whole - 700, whole * 3 / 4, whole / 2, whole / 4, whole / 8, 4000, 1} {
		resp, body, err := titleWithin("movie", "501", ttlLabel(), ttlNewFake(ttlBigRoutes(t)).load, limit)
		if err != nil {
			t.Fatal(err)
		}
		count := len(resp.Rows[0].Items)
		want := 1
		for c := 19; c > 1; c-- {
			if ttlSize(t, titleTrim(full, c)) <= limit {
				want = c
				break
			}
		}
		if count != want {
			t.Errorf("limit %d: %d items per row, want %d", limit, count, want)
		}
		if len(body) > limit && count != 1 {
			t.Errorf("limit %d: body is %d bytes", limit, len(body))
		}
		if len(resp.Rows) != 3 {
			t.Errorf("limit %d: a row was dropped", limit)
		}
		for i, row := range resp.Rows {
			if len(row.Items) != min(count, 18) {
				t.Errorf("limit %d: row %d keeps %d items, want %d", limit, i, len(row.Items), min(count, 18))
			}
		}
		if count < 18 && resp.Source != "partial" {
			t.Errorf("limit %d: a trimmed live answer is partial, not %s", limit, resp.Source)
		}
		used := map[string]bool{}
		for _, row := range resp.Rows {
			for _, it := range row.Items {
				used[it.ID] = true
			}
		}
		if len(resp.Titles) != len(used) {
			t.Errorf("limit %d: %d titles for %d listed ids", limit, len(resp.Titles), len(used))
		}
		for id := range used {
			if _, ok := resp.Titles[id]; !ok {
				t.Errorf("limit %d: %s is listed without its title", limit, id)
			}
		}
		if resp.Scores == nil || resp.Library == nil || resp.Reviews == nil || resp.Members == nil || len(resp.Cast) == 0 {
			t.Errorf("limit %d: trimming took more than row items: %+v", limit, resp.TitleDetails.Title)
		}
	}
	// Each trim is no larger than the one above it, or the binary search would not hold.
	// (A trimmed live answer says partial, which is three bytes longer than live: compare trims only.)
	prev := ttlSize(t, titleTrim(full, 18))
	for c := 17; c >= 1; c-- {
		n := ttlSize(t, titleTrim(full, c))
		if n > prev {
			t.Errorf("trim to %d is larger than trim to %d", c, c+1)
		}
		prev = n
	}
	if got := titleTrim(full, 7); len(got.Rows[0].Items) != 7 || len(full.Rows[0].Items) != 18 {
		t.Errorf("trimming changed the full answer: %d, %d", len(got.Rows[0].Items), len(full.Rows[0].Items))
	}
}

func TestTitleFitKeepsStaleAndPartialSourcesAsTheyAre(t *testing.T) {
	for _, c := range []struct {
		name          string
		change        func(*ttlFake)
		want, trimmed string
	}{
		{"live", func(*ttlFake) {}, "live", "partial"},
		{"partial", func(f *ttlFake) { delete(f.raws, "/api/v1/extras/movie/501") }, "partial", "partial"},
		{"stale", func(f *ttlFake) { f.stale[ttlMoviePath] = true }, "stale", "stale"},
	} {
		f := ttlNewFake(ttlBigRoutes(t))
		c.change(f)
		resp, body, err := titleWithin("movie", "501", ttlLabel(), f.load, 1<<30)
		if err != nil || resp.Source != c.want {
			t.Fatalf("%s: %v %s", c.name, err, resp.Source)
		}
		g := ttlNewFake(ttlBigRoutes(t))
		c.change(g)
		small, _, err := titleWithin("movie", "501", ttlLabel(), g.load, len(body)-1)
		if err != nil || small.Source != c.trimmed {
			t.Errorf("%s trimmed: %v %s, want %s", c.name, err, small.Source, c.trimmed)
		}
	}
}
