package views

import (
	"os"
	"reflect"
	"testing"
)

const dlKey = "0123456789abcdef0123456789abcdef"

// dlFixture decodes a file of testdata/downloads.
func dlFixture(t testing.TB, name string) any {
	t.Helper()
	body, err := os.ReadFile("testdata/downloads/" + name)
	if err != nil {
		t.Fatal(err)
	}
	v, err := Decode(body)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func dlI64(n int64) *int64 { return &n }

func TestDownloadsSpecsAreTheThreeUpstreamCalls(t *testing.T) {
	ids := NewDownloadIDs([]byte("k"))
	live, slow := DownloadsLiveSpecs(ids), DownloadsSlowSpecs()
	got := [][2]string{}
	for _, s := range append(live, slow...) {
		if s.Parse == nil {
			t.Fatalf("%s has no parser", s.Name)
		}
		got = append(got, [2]string{s.Name, s.Path})
	}
	want := [][2]string{
		{"downloads view", "/api/v1/downloads/view?limit=100&outside_limit=1"},
		{"downloads titles", "/api/v1/titles?brief=1"},
		{"downloads clients", "/api/v1/downloads/clients"},
	}
	if len(live) != 1 || len(slow) != 2 || len(got) != 3 {
		t.Fatalf("specs = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("spec %d = %v; want %v", i, got[i], want[i])
		}
	}
}

func TestDownloadViewRowsKeepOnlyPublicFields(t *testing.T) {
	ids := NewDownloadIDs([]byte(dlKey))
	got := parseDownloadView(ids, dlFixture(t, "view_mixed.json"))
	if got == nil {
		t.Fatal("the mixed view is unusable")
	}
	// Music, a client's own row and a row whose title is a private address are left out.
	if len(got.Rows) != 12 {
		t.Fatalf("rows = %d; want 12", len(got.Rows))
	}
	first := got.Rows[0]
	want := DownloadRow{Item: DownloadItem{ID: ids(31), Kind: "show", Title: "Blade Runner 2099", Stage: "downloading",
		Label: "Downloading", Progress: 62, Year: 2026, Covers: "S01E04 Mirror Rain", Version: "1080p",
		Note: "62% done.", Size: 2_300_000_000, Speed: 2_400_000, ETA: dlI64(720)}, Title: 4031, Now: true,
		CanAct: true, Slots: []int64{900}}
	if !reflect.DeepEqual(first, want) {
		t.Errorf("first row =\n%+v\nwant\n%+v", first, want)
	}
	byID := map[string]DownloadRow{}
	for _, r := range got.Rows {
		byID[r.Item.Title+"/"+r.Item.Kind] = r
	}
	stalled := byID["Fate/stay night [Unlimited Blade Works]/show"]
	if stalled.Item.Stage != "stalled" || stalled.Item.Note != "No data coming in; still trying" ||
		stalled.Item.Speed != 0 || stalled.Item.ETA != nil || !stalled.Now {
		t.Errorf("stalled = %+v", stalled)
	}
	failed := byID["Sling Blade/movie"]
	if failed.Item.Note != "" || failed.Item.Label != "Failed" || failed.Now {
		t.Errorf("failed = %+v", failed)
	}
	done := byID["Blade Runner/movie"]
	if done.Item.FinishedAt != "2026-12-03T17:00:00Z" || done.Item.Note != "In the library." {
		t.Errorf("done = %+v", done)
	}
	replaced := byID["Drunken Blade/movie"]
	if replaced.Item.Stage != "done" || replaced.Item.FinishedAt != "2026-12-02T14:00:00Z" {
		t.Errorf("replaced = %+v (a done row with no finished_at takes updated_at)", replaced)
	}
	decide := byID["Dragon Blade/movie"]
	if decide.Item.FinishedAt != "" || decide.Item.Covers != "" {
		t.Errorf("decide = %+v (only done and seeding rows carry finished_at)", decide)
	}
	queued := byID["Blade: Trinity/movie"]
	if !queued.Now || queued.Item.Progress != 0 {
		t.Errorf("queued = %+v", queued)
	}
}

func TestDownloadRowFieldRules(t *testing.T) {
	ids := NewDownloadIDs([]byte(dlKey))
	one := func(body string) *DownloadRow {
		t.Helper()
		got := parseDownloadView(ids, dlRaw(t, `{"downloads":[`+body+`]}`))
		if got == nil {
			t.Fatalf("view %s unusable", body)
		}
		if len(got.Rows) == 0 {
			return nil
		}
		return &got.Rows[0]
	}
	base := `"id":7,"kind":"movie","phase":"downloading","title":"Heat"`
	for _, body := range []string{
		`{` + base + `,"client_item":true}`, `{` + base + `,"outside":true}`,
		`{"id":0,"kind":"movie","phase":"downloading","title":"Heat"}`,
		`{"id":9007199254740993,"kind":"movie","phase":"downloading","title":"Heat"}`,
		`{"id":7.0,"kind":"movie","phase":"downloading","title":"Heat"}`,
		`{"id":7,"kind":"artist","phase":"downloading","title":"Heat"}`,
		`{"id":7,"kind":"movie","phase":"removed","title":"Heat"}`,
		`{"id":7,"kind":"movie","phase":"nonsense","title":"Heat"}`,
		`{"id":7,"kind":"movie","phase":["downloading"],"title":"Heat"}`,
		`{"id":7,"kind":"movie","phase":"downloading","title":""}`,
		`{"id":7,"kind":"movie","phase":"downloading","title":"<b></b>"}`,
		`{"id":7,"kind":"movie","phase":"downloading","title":"see 192.168.1.5"}`,
		`{"id":7,"kind":"movie","phase":"downloading","name":"Heat.1995.1080p"}`,
	} {
		if r := one(body); r != nil {
			t.Errorf("%s kept: %+v", body, r)
		}
	}
	r := one(`{` + base + `,"version":"2160p","client_item":1,"outside":"true"}`)
	if r == nil || r.Item.Version != "2160p" {
		t.Error("only a true client_item or outside drops a row")
	}
	r = one(`{` + base + `,"title":"  <i>Heat</i>  &amp; more ","year":1869,"covers":"x","version":"` +
		"0123456789012345678901234567890123456789" + `","size":0,"speed":0,"eta":0,"title_id":0}`)
	want := DownloadItem{ID: ids(7), Kind: "movie", Title: "Heat & more", Stage: "downloading", Label: "Downloading",
		ETA: dlI64(0)} // a 40-digit version reads as a credential and is dropped whole
	if r == nil || !reflect.DeepEqual(r.Item, want) || r.Title != 0 {
		t.Errorf("row = %+v; want %+v", r, want)
	}
	r = one(`{` + base + `,"year":2100,"size":9007199254740992,"speed":9007199254740993,"eta":2592001}`)
	if r.Item.Year != 2100 || r.Item.Size != 1<<53 || r.Item.Speed != 0 || r.Item.ETA != nil {
		t.Errorf("bounds: %+v", r.Item)
	}
	r = one(`{"id":7,"kind":"show","phase":"done","state":"seeding","title":"Heat","covers":"S01","eta":5,"speed":5,` +
		`"finished_at":"bad","updated_at":"2026-12-03T20:00:00+01:00","title_id":12}`)
	if r.Item.Stage != "seeding" || r.Item.Covers != "S01" || r.Item.ETA != nil || r.Item.Speed != 0 ||
		r.Item.FinishedAt != "2026-12-03T19:00:00Z" || r.Title != 12 || r.Now {
		t.Errorf("seeding show: %+v", r)
	}
	r = one(`{"id":7,"kind":"show","phase":"waiting","title":"Heat","covers":"` +
		`Episode one is long enough to pass eighty characters of covers text for this show row here"}`)
	if r.Item.Covers != "Episode one is long enough to pass eighty characters of covers text for this sho" {
		t.Errorf("covers not cut: %q", r.Item.Covers)
	}
}

func TestDownloadViewDedupesAndRefusesBadShapes(t *testing.T) {
	ids := NewDownloadIDs([]byte(dlKey))
	got := parseDownloadView(ids, dlRaw(t, `{"downloads":[{"id":7,"kind":"movie","phase":"waiting","title":"A"},`+
		`5,"x",null,[],{"id":7,"kind":"show","phase":"done","title":"B"},{"id":8,"kind":"show","phase":"done","title":"C"}]}`))
	if got == nil || len(got.Rows) != 2 || got.Rows[0].Item.Title != "A" || got.Rows[1].Item.Title != "C" {
		t.Errorf("rows = %+v", got)
	}
	if got := parseDownloadView(ids, dlRaw(t, `{"downloads":[]}`)); got == nil || len(got.Rows) != 0 {
		t.Errorf("an empty view = %+v; want usable and empty", got)
	}
	for _, body := range []string{`{"downloads":{"id":1}}`, `{}`, `[]`, `{"downloads":null}`, `"x"`} {
		v, _ := Decode([]byte(body))
		if got := parseDownloadView(ids, v); got != nil {
			t.Errorf("%s = %+v; want unusable", body, got)
		}
	}
}

func TestDownloadPostersAndFreeSpace(t *testing.T) {
	posters := parseDownloadPosters(dlFixture(t, "titles_mixed.json"))
	if posters == nil || posters.ByTitle[4031] != "/img/c/s01718020000000000000000000000000.jpg" ||
		posters.ByTitle[1] != "/img/c/unrelated.jpg" || len(posters.ByTitle) != 14 {
		t.Errorf("posters = %+v", posters)
	}
	odd := parseDownloadPosters(dlRaw(t, `{"titles":[{"id":2,"kind":"movie","artwork":[]},`+
		`{"id":3,"kind":"artist","artwork":["/api/v1/artwork/a.jpg"]},{"id":4,"kind":"show","artwork":"/api/v1/artwork/a.jpg"},`+
		`{"id":5,"kind":"show","artwork":["http://evil/a.jpg","/api/v1/artwork/b.jpg"]},`+
		`{"id":6,"kind":"show","artwork":["/api/v1/artwork/tmdb/w500/x.jpg"]},`+
		`{"id":6,"kind":"movie","artwork":["/api/v1/artwork/y.png"]},{"id":"7","kind":"movie","artwork":["/api/v1/artwork/z.png"]}]}`))
	if odd == nil || !reflect.DeepEqual(odd.ByTitle, map[int64]string{6: "/img/c/y.png"}) {
		t.Errorf("posters = %+v", odd)
	}
	for _, body := range []string{`{"titles":{}}`, `{}`, `[]`} {
		v, _ := Decode([]byte(body))
		if got := parseDownloadPosters(v); got != nil {
			t.Errorf("posters %s = %+v; want unusable", body, got)
		}
	}
	if free := parseDownloadFree(dlFixture(t, "clients.json")); free == nil || free.Bytes != 29*1024*1024*1024*1024 {
		t.Errorf("free = %+v", free)
	}
	if free := parseDownloadFree(dlFixture(t, "clients_zero.json")); free == nil || free.Bytes != 0 {
		t.Errorf("free with no positive size = %+v", free)
	}
	free := parseDownloadFree(dlRaw(t, `{"clients":[{"status":{"free_space":9}},{"status":{"free_space":3.0}},`+
		`{"status":{"free_space":-1}},{"status":"x"},5,{"status":{"free_space":9007199254740993}},{"status":{"free_space":4}}]}`))
	if free == nil || free.Bytes != 4 {
		t.Errorf("free = %+v", free)
	}
	for _, body := range []string{`{"clients":{}}`, `{}`, `[]`} {
		v, _ := Decode([]byte(body))
		if got := parseDownloadFree(v); got != nil {
			t.Errorf("free %s = %+v; want unusable", body, got)
		}
	}
}

func TestDownloadsSpecsParse(t *testing.T) {
	ids := NewDownloadIDs([]byte(dlKey))
	live, slow := DownloadsLiveSpecs(ids), DownloadsSlowSpecs()
	if _, ok := live[0].Parse(dlFixture(t, "view_mixed.json")).(*DownloadRows); !ok {
		t.Error("view spec does not make *DownloadRows")
	}
	if _, ok := slow[0].Parse(dlFixture(t, "titles_mixed.json")).(*DownloadPosters); !ok {
		t.Error("titles spec does not make *DownloadPosters")
	}
	if _, ok := slow[1].Parse(dlFixture(t, "clients.json")).(*DownloadFree); !ok {
		t.Error("clients spec does not make *DownloadFree")
	}
	for _, s := range append(live, slow...) {
		if v := s.Parse(map[string]any{}); v != nil {
			t.Errorf("%s of {} = %#v; want an untyped nil", s.Name, v)
		}
	}
}
