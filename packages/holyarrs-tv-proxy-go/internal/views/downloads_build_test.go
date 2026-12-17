package views

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

var dlNow = time.Unix(1_796_328_000, 0) // 2026-12-03T20:00:00Z

// dlParts are the three parts of a fixture scenario, fetched now and fresh; a name in drop is left out.
func dlParts(t testing.TB, scenario string, drop ...string) map[string]Part {
	t.Helper()
	ids := NewDownloadIDs([]byte(dlKey))
	specs := append(DownloadsLiveSpecs(ids), DownloadsSlowSpecs()...)
	files := []string{"view_" + scenario + ".json", "titles_" + scenario + ".json", "clients.json"}
	parts := map[string]Part{}
	for i, s := range specs {
		v := s.Parse(dlFixture(t, files[i]))
		if v == nil {
			t.Fatalf("%s unusable", files[i])
		}
		parts[s.Name] = Part{Fetched: dlNow, Value: v}
	}
	for _, name := range drop {
		delete(parts, name)
	}
	return parts
}

func dlTitles(r *DownloadsResponse, group string) []string {
	var out []string
	for _, g := range r.Groups {
		if g.ID == group {
			for _, it := range g.Items {
				out = append(out, it.Title+"|"+it.Covers)
			}
		}
	}
	return out
}

func dlCounts(r *DownloadsResponse) []int {
	var out []int
	for _, g := range r.Groups {
		out = append(out, g.Count)
	}
	return out
}

func TestBuildDownloadsMixed(t *testing.T) {
	r, body, err := BuildDownloads("all", dlParts(t, "mixed"))
	if err != nil {
		t.Fatal(err)
	}
	if r.SchemaVersion != 2 || r.Source != "live" || r.Type != "all" || r.GeneratedAt != "2026-12-03T20:00:00Z" {
		t.Errorf("envelope = %+v", r)
	}
	var heads []string
	for _, g := range r.Groups {
		heads = append(heads, g.ID+":"+g.Heading)
	}
	if !reflect.DeepEqual(heads, []string{"downloading:Downloading now", "queued:Queued", "attention:Needs attention",
		"finished:Recently finished"}) {
		t.Errorf("groups = %v", heads)
	}
	for group, want := range map[string][]string{
		"downloading": {"Blade Runner 2099|S01E04 Mirror Rain", "Blade Runner 2049|",
			"Fate/stay night [Unlimited Blade Works]|S01E01-E12, 12 episodes", "Blade II|"},
		"queued":    {"Blade: Trinity|", "Blade|S01E05 Sacrifice"},
		"attention": {"Sling Blade|", "Dragon Blade|", "The Blade|"},
		"finished":  {"Blade Runner|", "Blade|", "Drunken Blade|"}, // newest finished first
	} {
		if got := dlTitles(r, group); !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %q; want %q", group, got, want)
		}
	}
	if !reflect.DeepEqual(dlCounts(r), []int{4, 2, 3, 3}) || r.ActiveCount != 6 || r.FreeBytes != 29<<40 {
		t.Errorf("counts %v active %d free %d", dlCounts(r), r.ActiveCount, r.FreeBytes)
	}
	first := r.Groups[0].Items[0]
	if first.Poster != "/img/c/s01718020000000000000000000000000.jpg" {
		t.Errorf("poster = %q", first.Poster)
	}
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatal(err)
	}
	keys := []string{}
	for k := range decoded {
		keys = append(keys, k)
	}
	if len(keys) != 7 || decoded["free_bytes"] == nil || decoded["active_count"] == nil {
		t.Errorf("top-level keys = %v", keys)
	}
}

func TestBuildDownloadsTypeNarrowsGroupsNotTheBadge(t *testing.T) {
	movies, _, _ := BuildDownloads("movies", dlParts(t, "mixed"))
	shows, _, _ := BuildDownloads("shows", dlParts(t, "mixed"))
	if movies.Type != "movies" || !reflect.DeepEqual(dlCounts(movies), []int{2, 1, 3, 3}) || movies.ActiveCount != 6 {
		t.Errorf("movies = %v %d", dlCounts(movies), movies.ActiveCount)
	}
	if !reflect.DeepEqual(dlCounts(shows), []int{2, 1, 0, 0}) || shows.ActiveCount != 6 {
		t.Errorf("shows = %v %d", dlCounts(shows), shows.ActiveCount)
	}
	for _, g := range shows.Groups {
		for _, it := range g.Items {
			if it.Kind != "show" {
				t.Errorf("a %s in shows", it.Kind)
			}
		}
	}
	if _, _, err := BuildDownloads("music", dlParts(t, "mixed")); !errors.Is(err, ErrBadType) {
		t.Errorf("music: %v", err)
	}
}

func TestBuildDownloadsScenarios(t *testing.T) {
	for scenario, want := range map[string]struct {
		counts []int
		active int
	}{
		"active": {[]int{3, 0, 0, 0}, 3}, "queued": {[]int{0, 2, 0, 0}, 2}, "completed": {[]int{0, 0, 0, 3}, 0},
		"failed": {[]int{1, 0, 3, 0}, 1}, "empty": {[]int{0, 0, 0, 0}, 0},
	} {
		r, body, err := BuildDownloads("all", dlParts(t, scenario))
		if err != nil || !reflect.DeepEqual(dlCounts(r), want.counts) || r.ActiveCount != want.active || r.Source != "live" {
			t.Errorf("%s: %v %d %v", scenario, dlCounts(r), r.ActiveCount, err)
		}
		if scenario == "empty" && !strings.Contains(string(body), `"items":[]`) {
			t.Errorf("empty groups do not encode items as []: %s", body)
		}
	}
}

func TestBuildDownloadsPartsDecideSourceAndStamp(t *testing.T) {
	ids := NewDownloadIDs([]byte(dlKey))
	if _, _, err := BuildDownloads("all", dlParts(t, "mixed", downloadsViewName)); !errors.Is(err, ErrUnavailable) {
		t.Errorf("no view: %v", err)
	}
	r, _, _ := BuildDownloads("all", dlParts(t, "mixed", downloadsTitlesName, downloadsClientsName))
	if r.Source != "partial" || r.FreeBytes != 0 {
		t.Errorf("without slow parts: %s free %d", r.Source, r.FreeBytes)
	}
	for _, g := range r.Groups {
		for _, it := range g.Items {
			if it.Poster != "" {
				t.Errorf("a poster without the titles part: %+v", it)
			}
		}
	}
	if r, _, _ := BuildDownloads("all", dlParts(t, "mixed", downloadsClientsName)); r.Source != "partial" {
		t.Errorf("without clients: %s", r.Source)
	}
	parts := dlParts(t, "queued")
	parts[downloadsClientsName] = Part{Fetched: dlNow, Value: parseDownloadFree(dlFixture(t, "clients_zero.json"))}
	if r, body, _ := BuildDownloads("all", parts); r.Source != "live" || strings.Contains(string(body), "free_bytes") {
		t.Errorf("no reported free space: %s %s", r.Source, body)
	}
	parts = dlParts(t, "mixed")
	view := parts[downloadsViewName]
	view.Stale, view.Fetched = true, dlNow.Add(-90*time.Second)
	parts[downloadsViewName] = view
	slow := parts[downloadsTitlesName]
	slow.Fetched = dlNow.Add(-200 * time.Second)
	parts[downloadsTitlesName] = slow
	r, _, _ = BuildDownloads("all", parts)
	if r.Source != "stale" || r.GeneratedAt != "2026-12-03T19:56:40Z" || r.Groups[0].Count != 4 {
		t.Errorf("stale: %s %s", r.Source, r.GeneratedAt)
	}
	parts = dlParts(t, "mixed", downloadsClientsName)
	parts[downloadsViewName] = Part{Fetched: dlNow, Value: parseDownloadView(ids, dlFixture(t, "view_mixed.json")), Stale: true}
	if r, _, _ := BuildDownloads("all", parts); r.Source != "stale" {
		t.Errorf("stale beats partial: %s", r.Source)
	}
	// A part of the wrong type, or a name nobody asked for, counts as absent.
	parts = dlParts(t, "mixed")
	parts[downloadsTitlesName] = Part{Fetched: dlNow, Value: &DownloadFree{Bytes: 1}}
	parts["other"] = Part{Fetched: dlNow.Add(-time.Hour), Stale: true}
	if r, _, _ := BuildDownloads("all", parts); r.Source != "partial" || r.GeneratedAt != "2026-12-03T20:00:00Z" {
		t.Errorf("wrong-type part: %s %s", r.Source, r.GeneratedAt)
	}
	parts[downloadsViewName] = Part{Fetched: dlNow, Value: &DownloadFree{}}
	if _, _, err := BuildDownloads("all", parts); !errors.Is(err, ErrUnavailable) {
		t.Errorf("wrong-type view: %v", err)
	}
}

func TestBuildDownloadsCapsAndOrder(t *testing.T) {
	ids := NewDownloadIDs([]byte(dlKey))
	var rows []string
	for n := 1; n < 40; n++ {
		rows = append(rows, fmt.Sprintf(`{"id":%d,"kind":"movie","phase":"downloading","title":"Title %d","title_id":%d}`, n, n, 5000+n))
	}
	for n := 40; n < 52; n++ {
		stamp := ""
		if n%3 != 0 {
			stamp = fmt.Sprintf(`,"finished_at":"2026-12-%02dT10:00:00Z"`, n-39)
		}
		rows = append(rows, fmt.Sprintf(`{"id":%d,"kind":"movie","phase":"done","title":"Done %d"%s}`, n, n, stamp))
	}
	view := parseDownloadView(ids, dlRaw(t, `{"downloads":[`+strings.Join(rows, ",")+`]}`))
	r, _, err := BuildDownloads("all", map[string]Part{downloadsViewName: {Fetched: dlNow, Value: view}})
	if err != nil {
		t.Fatal(err)
	}
	if r.Groups[0].Count != 39 || len(r.Groups[0].Items) != 20 || r.Groups[0].Items[19].Title != "Title 20" {
		t.Errorf("downloading: %d items of %d", len(r.Groups[0].Items), r.Groups[0].Count)
	}
	var finished []string
	for _, it := range r.Groups[3].Items {
		finished = append(finished, it.Title)
	}
	// Newest first; rows with no time last, in their upstream order (a stable sort).
	want := []string{"Done 50", "Done 49", "Done 47", "Done 46", "Done 44", "Done 43", "Done 41", "Done 40", "Done 42", "Done 45"}
	if r.Groups[3].Count != 12 || !reflect.DeepEqual(finished, want) {
		t.Errorf("finished = %v (count %d)", finished, r.Groups[3].Count)
	}
	if r.Source != "partial" || r.ActiveCount != 39 {
		t.Errorf("source %s active %d", r.Source, r.ActiveCount)
	}
}
