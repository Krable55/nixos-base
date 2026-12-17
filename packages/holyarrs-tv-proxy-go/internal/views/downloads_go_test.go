package views

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
)

// G-05: a shown row whose HolyArrs title maps to kind:tmdb carries `to` and lists `go`.

func decodeRaw(t *testing.T, s string) any {
	t.Helper()
	raw, err := Decode([]byte(s))
	if err != nil {
		t.Fatalf("decode %s: %v", s, err)
	}
	return raw
}

// The exact parser: nil (a body-shape failure, never cached) unless the object's id is the asked
// id, its kind is movie or show and ids is an object, null or missing; then TMDB is the canonical decimal of a JSON
// integer or digit string of 1 to 12 digits with a nonzero first digit, else "" (no mapping).
func TestParseDownloadTitle(t *testing.T) {
	const id = 2897
	cases := []struct {
		name string
		body string
		want *DownloadTitle
	}{
		{"live 2897", `{"id":2897,"kind":"movie","ids":{"tmdb":52015},"name":"x"}`, &DownloadTitle{"movie", "52015"}},
		{"show string", `{"id":2897,"kind":"show","ids":{"tmdb":"1399"}}`, &DownloadTitle{"show", "1399"}},
		{"12 digits", `{"id":2897,"kind":"movie","ids":{"tmdb":999999999999}}`, &DownloadTitle{"movie", "999999999999"}},
		{"12 digit string", `{"id":2897,"kind":"movie","ids":{"tmdb":"100000000000"}}`, &DownloadTitle{"movie", "100000000000"}},

		{"not object", `[1]`, nil},
		{"null", `null`, nil},
		{"id other", `{"id":2898,"kind":"movie","ids":{"tmdb":1}}`, nil},
		{"id string", `{"id":"2897","kind":"movie","ids":{"tmdb":1}}`, nil},
		{"id float", `{"id":2897.0,"kind":"movie","ids":{"tmdb":1}}`, nil},
		{"id missing", `{"kind":"movie","ids":{"tmdb":1}}`, nil},
		{"kind other", `{"id":2897,"kind":"artist","ids":{"tmdb":1}}`, nil},
		{"kind missing", `{"id":2897,"ids":{"tmdb":1}}`, nil},
		{"ids list", `{"id":2897,"kind":"movie","ids":[1]}`, nil},

		// A valid title with no ids (upstream nil SourceIDs serialises as "ids":null) is no mapping.
		{"ids missing", `{"id":2897,"kind":"movie"}`, &DownloadTitle{"movie", ""}},
		{"ids null", `{"id":2897,"kind":"movie","ids":null}`, &DownloadTitle{"movie", ""}},
		{"show ids null", `{"id":2897,"kind":"show","ids":null}`, &DownloadTitle{"show", ""}},

		// HolyArrs TrustedTMDB: a show's tmdb equal to its own tvdb or tvmaze id names another
		// show on TMDB, so it is unusable (no mapping). Movies and distinct ids are kept.
		{"show tmdb is tvdb", `{"id":2897,"kind":"show","ids":{"tmdb":"81189","tvdb":"81189"}}`, &DownloadTitle{"show", ""}},
		{"show tmdb is tvmaze", `{"id":2897,"kind":"show","ids":{"tmdb":"169","tvmaze":"169","tvdb":"81189"}}`, &DownloadTitle{"show", ""}},
		{"show tmdb int is tvdb", `{"id":2897,"kind":"show","ids":{"tmdb":81189,"tvdb":"81189"}}`, &DownloadTitle{"show", ""}},
		{"show tmdb is tvdb int", `{"id":2897,"kind":"show","ids":{"tmdb":"81189","tvdb":81189}}`, &DownloadTitle{"show", ""}},
		{"show tmdb distinct", `{"id":2897,"kind":"show","ids":{"tmdb":"1396","tvdb":"81189","tvmaze":"169"}}`, &DownloadTitle{"show", "1396"}},
		{"show tvdb empty", `{"id":2897,"kind":"show","ids":{"tmdb":"1396","tvdb":"","tvmaze":""}}`, &DownloadTitle{"show", "1396"}},
		{"show tvdb padded", `{"id":2897,"kind":"show","ids":{"tmdb":"1396","tvdb":"01396"}}`, &DownloadTitle{"show", "1396"}},
		{"movie tmdb is tvdb", `{"id":2897,"kind":"movie","ids":{"tmdb":"603","tvdb":"603"}}`, &DownloadTitle{"movie", "603"}},

		{"tmdb missing", `{"id":2897,"kind":"movie","ids":{}}`, &DownloadTitle{"movie", ""}},
		{"tmdb null", `{"id":2897,"kind":"movie","ids":{"tmdb":null}}`, &DownloadTitle{"movie", ""}},
		{"tmdb zero", `{"id":2897,"kind":"movie","ids":{"tmdb":0}}`, &DownloadTitle{"movie", ""}},
		{"tmdb negative", `{"id":2897,"kind":"movie","ids":{"tmdb":-5}}`, &DownloadTitle{"movie", ""}},
		{"tmdb float", `{"id":2897,"kind":"movie","ids":{"tmdb":5.0}}`, &DownloadTitle{"movie", ""}},
		{"tmdb exponent", `{"id":2897,"kind":"movie","ids":{"tmdb":5e3}}`, &DownloadTitle{"movie", ""}},
		{"tmdb 13 digits", `{"id":2897,"kind":"movie","ids":{"tmdb":1000000000000}}`, &DownloadTitle{"movie", ""}},
		{"tmdb leading zero", `{"id":2897,"kind":"movie","ids":{"tmdb":"052015"}}`, &DownloadTitle{"movie", ""}},
		{"tmdb zero string", `{"id":2897,"kind":"movie","ids":{"tmdb":"0"}}`, &DownloadTitle{"movie", ""}},
		{"tmdb empty", `{"id":2897,"kind":"movie","ids":{"tmdb":""}}`, &DownloadTitle{"movie", ""}},
		{"tmdb space", `{"id":2897,"kind":"movie","ids":{"tmdb":" 52015"}}`, &DownloadTitle{"movie", ""}},
		{"tmdb plus", `{"id":2897,"kind":"movie","ids":{"tmdb":"+52015"}}`, &DownloadTitle{"movie", ""}},
		{"tmdb newline", `{"id":2897,"kind":"movie","ids":{"tmdb":"52015\n"}}`, &DownloadTitle{"movie", ""}},
		{"tmdb unicode digit", `{"id":2897,"kind":"movie","ids":{"tmdb":"٥٢"}}`, &DownloadTitle{"movie", ""}},
		{"tmdb bool", `{"id":2897,"kind":"movie","ids":{"tmdb":true}}`, &DownloadTitle{"movie", ""}},
		{"tmdb object", `{"id":2897,"kind":"movie","ids":{"tmdb":{"id":1}}}`, &DownloadTitle{"movie", ""}},
		{"tmdb prefixed", `{"id":2897,"kind":"movie","ids":{"tmdb":"tmdb:52015"}}`, &DownloadTitle{"movie", ""}},
	}
	for _, c := range cases {
		got := ParseDownloadTitle(id, decodeRaw(t, c.body))
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
	if got := ParseDownloadTitle(0, decodeRaw(t, `{"id":0,"kind":"movie","ids":{"tmdb":1}}`)); got != nil {
		t.Errorf("id 0 parsed: %+v", got)
	}
	if got := ParseDownloadTitle(-1, decodeRaw(t, `{"id":-1,"kind":"movie","ids":{"tmdb":1}}`)); got != nil {
		t.Errorf("negative id parsed: %+v", got)
	}
	if p := DownloadTitlePath(2897); p != "/api/v1/titles/2897" {
		t.Errorf("path %q", p)
	}
}

// titlesFake answers DownloadTitles from a map and records every call's ids.
type titlesFake struct {
	mu    sync.Mutex
	by    map[int64]DownloadTitle
	calls [][]int64
}

func (f *titlesFake) titles(ids []int64) map[int64]DownloadTitle {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, append([]int64(nil), ids...))
	out := map[int64]DownloadTitle{}
	for _, id := range ids {
		if v, ok := f.by[id]; ok {
			out[id] = v
		}
	}
	return out
}

func goRow(id int64, kind, phase string, title int64, extra map[string]any) map[string]any {
	r := actsRow(id, kind, phase, extra)
	r["title_id"] = title
	return r
}

func itemsByID(r *DownloadsResponse) map[string]DownloadItem {
	out := map[string]DownloadItem{}
	for _, g := range r.Groups {
		for _, it := range g.Items {
			out[it.ID] = it
		}
	}
	return out
}

func denyAll(string) bool { return false }

// goParts is actsParts with a distinct handle for every row id (actsParts' handles repeat mod 10).
func goParts(t *testing.T, rows ...map[string]any) map[string]Part {
	t.Helper()
	parts := actsParts(t)
	b, err := json.Marshal(map[string]any{"downloads": rows})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	ids := func(n int64) string { return fmt.Sprintf("dl-%016x", n) }
	p := parts[downloadsViewName]
	p.Value = DownloadsLiveSpecs(ids)[0].Parse(raw)
	parts[downloadsViewName] = p
	return parts
}

// R1: every write probe denied, a mapped row still carries `to` and lists `go` (navigation needs no
// probe); with every probe allowed `go` sits in the contract's stage order.
func TestDownloadsGoListedInStageOrder(t *testing.T) {
	slot := map[string]any{"can_act": true, "episodes": []any{map[string]any{"slot_id": 41}}}
	act := map[string]any{"can_act": true}
	parts := actsParts(t,
		goRow(1, "movie", "downloading", 101, act),
		goRow(2, "show", "stalled", 102, act),
		goRow(3, "movie", "waiting", 103, act),
		goRow(4, "movie", "paused", 104, act),
		goRow(5, "movie", "importing", 105, act),
		goRow(6, "movie", "failed", 106, act),
		goRow(7, "show", "needs_a_decision", 107, slot),
		goRow(8, "movie", "done", 108, act),
	)
	f := &titlesFake{by: map[int64]DownloadTitle{
		101: {"movie", "11"}, 102: {"show", "12"}, 103: {"movie", "13"}, 104: {"movie", "14"},
		105: {"movie", "15"}, 106: {"movie", "16"}, 107: {"show", "17"}, 108: {"movie", "18"},
	}}
	wantTo := map[string]string{
		"dl-0000000000000001": "movie:11", "dl-0000000000000002": "show:12", "dl-0000000000000003": "movie:13",
		"dl-0000000000000004": "movie:14", "dl-0000000000000005": "movie:15", "dl-0000000000000006": "movie:16",
		"dl-0000000000000007": "show:17", "dl-0000000000000008": "movie:18",
	}
	r, body, err := BuildDownloadsGo("all", parts, allowAll, f.titles)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"dl-0000000000000001": {"pause", "search", "go", "cancel"},
		"dl-0000000000000002": {"pause", "search", "go", "cancel"},
		"dl-0000000000000003": {"pause", "go", "cancel"},
		"dl-0000000000000004": {"resume", "go", "cancel"},
		"dl-0000000000000005": {"go"},
		"dl-0000000000000006": {"search", "go", "remove"},
		"dl-0000000000000007": {"choose", "go", "remove"},
		"dl-0000000000000008": {"go", "remove"},
	}
	if got := itemActions(t, r); !reflect.DeepEqual(got, want) {
		t.Fatalf("all allowed actions\n got %v\nwant %v", got, want)
	}
	for id, it := range itemsByID(r) {
		if it.To != wantTo[id] {
			t.Errorf("%s: to %q, want %q", id, it.To, wantTo[id])
		}
	}
	if !strings.Contains(string(body), `"to":"movie:11"`) {
		t.Fatalf("body lacks to: %s", body)
	}

	r, _, err = BuildDownloadsGo("all", parts, denyAll, f.titles)
	if err != nil {
		t.Fatal(err)
	}
	for id, acts := range itemActions(t, r) {
		if !reflect.DeepEqual(acts, []string{"go"}) {
			t.Errorf("all denied: %s actions %v, want [go]", id, acts)
		}
	}
}

// R2: absent, kind-mismatched or tmdb-less mappings, and rows without a title id, give no `to`
// and no `go`; the row and the source are unchanged.
func TestDownloadsGoNoMapping(t *testing.T) {
	act := map[string]any{"can_act": true}
	parts := actsParts(t,
		goRow(1, "movie", "downloading", 101, act), // absent
		goRow(2, "movie", "downloading", 102, act), // kind mismatch
		goRow(3, "show", "downloading", 103, act),  // tmdb missing (cached as no mapping)
		goRow(4, "movie", "downloading", 0, act),   // no title id
		goRow(5, "movie", "downloading", 105, act), // mapped
	)
	f := &titlesFake{by: map[int64]DownloadTitle{102: {"show", "22"}, 103: {"show", ""}, 105: {"movie", "55"}}}
	r, _, err := BuildDownloadsGo("all", parts, denyAll, f.titles)
	if err != nil {
		t.Fatal(err)
	}
	base, _, err := BuildDownloadsActs("all", parts, denyAll)
	if err != nil {
		t.Fatal(err)
	}
	if r.Source != base.Source || r.Source != "live" {
		t.Fatalf("source %q, base %q", r.Source, base.Source)
	}
	items, baseItems := itemsByID(r), itemsByID(base)
	if len(items) != 5 {
		t.Fatalf("rows dropped: %d", len(items))
	}
	for id, it := range items {
		want := baseItems[id]
		if id == "dl-0000000000000005" {
			want.To = "movie:55"
			want.Actions = &[]string{"go"}
		}
		if !reflect.DeepEqual(it, want) {
			t.Errorf("%s: %+v (actions %v), want %+v (actions %v)", id, it, *it.Actions, want, *want.Actions)
		}
	}
	for _, call := range f.calls {
		if slices.Contains(call, 0) {
			t.Fatalf("title id 0 asked for: %v", call)
		}
	}
}

// Only shown rows' titles are asked for, each once, in one call: not rows past a group's cap, not
// rows of another type.
func TestDownloadsGoAsksShownTitlesOnly(t *testing.T) {
	act := map[string]any{"can_act": true}
	var rows []map[string]any
	for i := int64(1); i <= 22; i++ { // Downloading now shows 20
		rows = append(rows, goRow(i, "movie", "downloading", 100+i, act))
	}
	rows = append(rows, goRow(30, "movie", "failed", 101, act)) // same title as row 1
	rows = append(rows, goRow(31, "show", "failed", 131, act))  // filtered out by type=movies
	parts := goParts(t, rows...)
	f := &titlesFake{by: map[int64]DownloadTitle{}}
	if _, _, err := BuildDownloadsGo("movies", parts, denyAll, f.titles); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 {
		t.Fatalf("calls %v, want one", f.calls)
	}
	got := slices.Clone(f.calls[0])
	slices.Sort(got)
	var want []int64
	for i := int64(1); i <= 20; i++ {
		want = append(want, 100+i)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("asked %v\nwant %v", got, want)
	}
}

// R3: writes off, the title reader is never called and the bytes are the read page's.
func TestDownloadsGoWritesOffUnchanged(t *testing.T) {
	parts := actsParts(t, goRow(1, "movie", "failed", 101, map[string]any{"can_act": true}))
	f := &titlesFake{by: map[int64]DownloadTitle{101: {"movie", "11"}}}
	_, off, err := BuildDownloadsGo("all", parts, nil, f.titles)
	if err != nil {
		t.Fatal(err)
	}
	_, plain, _ := BuildDownloads("all", parts)
	if string(off) != string(plain) || len(f.calls) != 0 {
		t.Fatalf("writes off changed: calls %v\n%s\n%s", f.calls, off, plain)
	}
	ids := NewDownloadIDs([]byte(dlKey))
	live, slow := dlLoaders(t, "mixed")
	_, page, err := DownloadsPageGo("all", ids, live.load, slow.load, f.titles, nil)
	if err != nil {
		t.Fatal(err)
	}
	live2, slow2 := dlLoaders(t, "mixed")
	_, read, _ := DownloadsPage("all", ids, live2.load, slow2.load)
	if string(page) != string(read) || len(f.calls) != 0 {
		t.Fatalf("writes-off page differs or asked titles: %v", f.calls)
	}
}

// DownloadsPageGo with writes on asks the reader after the view is read.
func TestDownloadsPageGoWritesOn(t *testing.T) {
	ids := NewDownloadIDs([]byte(dlKey))
	live, slow := dlLoaders(t, "mixed")
	f := &titlesFake{by: map[int64]DownloadTitle{4030: {"movie", "603"}}}
	r, _, err := DownloadsPageGo("all", ids, live.load, slow.load, f.titles, denyAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 || !slices.Contains(f.calls[0], 4030) {
		t.Fatalf("calls %v", f.calls)
	}
	found := false
	for _, it := range itemsByID(r) {
		if it.To == "movie:603" {
			found = true
			if !reflect.DeepEqual(*it.Actions, []string{"go"}) {
				t.Fatalf("actions %v", *it.Actions)
			}
		}
	}
	if !found {
		t.Fatal("no row carries movie:603")
	}
}

// R4: nothing of the title read leaks: not the HolyArrs title id, not its other fields.
func TestDownloadsGoPrivacy(t *testing.T) {
	parts := actsParts(t, goRow(1, "movie", "downloading", 987654, map[string]any{"can_act": true}))
	f := &titlesFake{by: map[int64]DownloadTitle{987654: {"movie", "52015"}}}
	_, body, err := BuildDownloadsGo("all", parts, allowAll, f.titles)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "987654") {
		t.Fatalf("HolyArrs title id leaked: %s", body)
	}
	// The cached value holds only kind and tmdb: a parsed view never carries other fields.
	v := ParseDownloadTitle(2897, decodeRaw(t,
		`{"id":2897,"kind":"movie","ids":{"tmdb":52015,"imdb":"tt1"},"name":"Secret","path":"/media/x","quality":"q"}`))
	if !reflect.DeepEqual(v, &DownloadTitle{"movie", "52015"}) {
		t.Fatalf("parsed %+v", v)
	}
	if n := reflect.TypeOf(DownloadTitle{}).NumField(); n != 2 {
		t.Fatalf("DownloadTitle has %d fields, want 2", n)
	}
}
