package views

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/text"
)

var (
	dlFuzzID    = regexp.MustCompile(`^dl-[0-9a-f]{16}$`)
	dlFuzzStamp = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$`)
	dlStages    = map[string]bool{"downloading": true, "stalled": true, "checking": true, "importing": true,
		"queued": true, "paused": true, "failed": true, "decide": true, "done": true, "seeding": true}
	dlLabels = map[string]bool{"Checking": true, "Moving": true, "Queued": true, "Paused": true, "Downloading": true,
		"Stalled": true, "Importing": true, "Seeding": true, "Review": true, "Failed": true, "Done": true,
		"Done · seeding": true, "Waiting for next episodes": true}
)

func dlFuzzSeeds(f *testing.F) {
	for _, name := range []string{"view_mixed.json", "view_active.json", "view_failed.json", "view_empty.json"} {
		body, err := os.ReadFile("testdata/downloads/" + name)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(body, byte(0))
	}
	f.Add([]byte(`{"downloads":[{"id":1,"kind":"show","phase":"done","title":"\ud800","pack":{"taken":1,"total":2}}]}`), byte(1))
	f.Add([]byte(`{"downloads":[{"id":9007199254740992,"kind":"movie","phase":"downloading","title":"x","progress":1e400,"eta":0}]}`), byte(2))
	f.Add([]byte(`{"downloads":[{"id":2,"kind":"movie","phase":["x"],"title":"x"}]}`), byte(0))
}

// The view, any bytes: the builder never panics, and every answer keeps the contract.
func FuzzDownloadsView(f *testing.F) {
	dlFuzzSeeds(f)
	ids := NewDownloadIDs([]byte(dlKey))
	posters := parseDownloadPosters(dlFixture(f, "titles_mixed.json"))
	free := parseDownloadFree(dlFixture(f, "clients.json"))
	f.Fuzz(func(t *testing.T, body []byte, pick byte) {
		raw, err := Decode(body)
		if err != nil {
			return
		}
		view := parseDownloadView(ids, raw)
		kind := []string{"all", "movies", "shows"}[int(pick)%3]
		parts := map[string]Part{downloadsTitlesName: {Fetched: dlNow, Value: posters}}
		if pick&4 == 0 {
			parts[downloadsClientsName] = Part{Fetched: dlNow, Value: free}
		}
		if view != nil {
			parts[downloadsViewName] = Part{Fetched: dlNow.Add(-time.Second), Value: view, Stale: pick&8 != 0}
		}
		limit := DownloadsBytes
		if pick&16 != 0 {
			limit = 600 + int(pick)*7 // small limits make the fit loop work hard
		}
		r, out, err := buildDownloads(kind, parts, limit)
		if view == nil {
			if err != ErrUnavailable {
				t.Fatalf("no view: %v", err)
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		dlCheckAnswer(t, r, out, limit, kind)
	})
}

func dlCheckAnswer(t *testing.T, r *DownloadsResponse, out []byte, limit int, kind string) {
	t.Helper()
	allItems := 0
	for _, g := range r.Groups {
		allItems += len(g.Items)
	}
	if len(out) > limit+3 && allItems > 0 {
		t.Fatalf("%d bytes over limit %d with %d items left", len(out), limit, allItems)
	}
	var decoded map[string]any
	if err := json.Unmarshal(out, &decoded); err != nil {
		t.Fatalf("body does not decode: %v", err)
	}
	for _, private := range dlPrivateKeys {
		if strings.Contains(string(out), `"`+private+`":`) {
			t.Fatalf("private key %q in %s", private, out)
		}
	}
	if r.Type != kind || len(r.Groups) != 4 || r.ActiveCount < 0 || r.FreeBytes < 0 || r.FreeBytes > 1<<53 {
		t.Fatalf("envelope %+v", r)
	}
	if r.Source != "live" && r.Source != "partial" && r.Source != "stale" {
		t.Fatalf("source %q", r.Source)
	}
	for i, g := range r.Groups {
		if len(g.Items) > downloadGroups[i].limit || len(g.Items) > g.Count || g.ID != downloadGroups[i].id {
			t.Fatalf("group %+v", g)
		}
		for _, it := range g.Items {
			if !dlFuzzID.MatchString(it.ID) || !dlStages[it.Stage] || !dlLabels[it.Label] || it.Title == "" ||
				text.Units(it.Title) > 200 || text.Units(it.Covers) > 80 || text.Units(it.Version) > 32 ||
				it.Progress < 0 || it.Progress > 100 || it.Size < 0 || it.Size > 1<<53 || it.Speed < 0 ||
				(it.Kind != "movie" && it.Kind != "show") || (kind != "all" && it.Kind+"s" != kind) {
				t.Fatalf("item %+v", it)
			}
			if it.ETA != nil && (*it.ETA < 0 || *it.ETA > downloadETACap || it.Stage != "downloading") {
				t.Fatalf("eta %+v", it)
			}
			if it.FinishedAt != "" && (!dlFuzzStamp.MatchString(it.FinishedAt) || (it.Stage != "done" && it.Stage != "seeding")) {
				t.Fatalf("finished_at %+v", it)
			}
			if it.Note != "" && downloadNote(map[string]any{"text": it.Note}) != it.Note && it.Note != downloadStalledHint &&
				it.Note != downloadHints["moving"] && it.Note != downloadHints["idle_seed"] {
				t.Fatalf("note %q", it.Note)
			}
			if it.Year != 0 && (it.Year < 1870 || it.Year > 2100) {
				t.Fatalf("year %d", it.Year)
			}
			if it.Poster != "" && !strings.HasPrefix(it.Poster, "/img/") {
				t.Fatalf("poster %q", it.Poster)
			}
		}
	}
}

// Any string as a time: either "" or a valid UTC second within the parse window.
func FuzzDownloadStamp(f *testing.F) {
	for _, s := range []string{"2026-12-03T21:30:00+01:30", "٢٠٢٦-١٢-٠٣T٢٠:٠٠:٠٠Z", "2100-12-31T23:00:00-99:99", "x"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got := downloadStamp(s)
		if got == "" {
			return
		}
		at, err := time.Parse(time.RFC3339, got)
		if err != nil || !dlFuzzStamp.MatchString(got) || at.Year() < 1969 || at.Year() > 2101 {
			t.Fatalf("stamp(%q) = %q", s, got)
		}
	})
}

// Any target: only the three exact paths are downloads targets.
func FuzzDownloadsTarget(f *testing.F) {
	for _, s := range []string{"/tv/v2/downloads?type=all", "/tv/v2/downloads?type=shows\n", "/tv/v2/downloads?type=%61ll"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, path string) {
		kind, ok := DownloadsTarget(path)
		if ok != (path == "/tv/v2/downloads?type="+kind && downloadKinds[kind] != nil) {
			t.Fatalf("DownloadsTarget(%q) = %q, %v", path, kind, ok)
		}
		if !ok && kind != "" {
			t.Fatalf("refused target with kind %q", kind)
		}
	})
}
