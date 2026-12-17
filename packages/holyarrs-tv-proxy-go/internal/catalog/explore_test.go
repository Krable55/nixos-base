package catalog

import (
	"context"
	"fmt"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/views"
)

// homeUp scripts a full home of kind from the views fixtures (tail pages all the same page).
func homeUp(t testing.TB, up *fakeUp, kind string) {
	up.set(views.HeadSpec(kind).Path, reply{status: 200, body: fixture(t, "home/head.json", map[string]any{"type": kind})})
	up.set(views.StripSpec(kind).Path, reply{status: 200, body: fixture(t, "home/strip.json", nil)})
	up.set(views.TopSpec(kind).Path, reply{status: 200, body: fixture(t, "home/service-top.json", nil)})
	for n := 0; n < views.TailPages; n++ {
		up.set(views.TailSpec(kind, n).Path, reply{status: 200, body: fixture(t, "home/tail.json", map[string]any{"page": n})})
	}
}

func v1Body(ids ...int) string {
	s := `{"items":[`
	for i, id := range ids {
		if i > 0 {
			s += ","
		}
		s += fmt.Sprintf(`{"tmdb_id":"%d","kind":"movie","name":"Movie %d","overview":"o","backdrop":"/api/v1/artwork/b%d.jpg"}`, id, id, id)
	}
	return s + "]}"
}

const (
	v1Trending = "/api/v1/discover?row=trending"
	v1Popular  = "/api/v1/discover?row=popular"
)

func TestHomeAndPagesUseHomePartition(t *testing.T) {
	r := newRig(t)
	homeUp(t, r.up, "all")
	r.wantSource("/tv/v2/home?type=all", "live", "")
	a := r.wantStatus("/tv/v2/home/rows?type=all&page=1", 200)
	if v := decodeBody(t, a.Body); v["page"] == nil {
		t.Fatalf("page body %q", a.Body)
	}
	home, browse := r.cat.parts[partHome].cache, r.cat.parts[partBrowse].cache
	for _, name := range []string{views.HeadSpec("all").Name, views.StripSpec("all").Name, views.TopSpec("all").Name,
		views.TailSpec("all", 0).Name} {
		if !home.Has(name) {
			t.Errorf("home partition lacks %q", name)
		}
	}
	if browse.Len() != 0 {
		t.Fatalf("browse partition holds %d entries", browse.Len())
	}
	// The second home is served from cache.
	before := r.up.total()
	r.wantStatus("/tv/v2/home?type=all", 200)
	if r.up.total() != before {
		t.Fatal("fresh home called upstream")
	}
}

// A home without its head is a 503.
func TestHomeWithoutHead(t *testing.T) {
	r := newRig(t)
	homeUp(t, r.up, "movies")
	r.up.set(views.HeadSpec("movies").Path, reply{status: 500})
	r.wantStatus("/tv/v2/home?type=movies", 503)
	r.wantStatus("/tv/v2/home/rows?type=movies&page=2", 503)
}

func TestHomeV1Rows(t *testing.T) {
	r := newRig(t)
	r.up.set(v1Trending, reply{status: 200, body: v1Body(1, 2)})
	r.up.set(v1Popular, reply{status: 200, body: v1Body(2, 3)})
	a := r.wantStatus("/tv/v1/home", 200)
	v := decodeBody(t, a.Body)
	if v["schema_version"].(interface{ String() string }).String() != "1" || v["source"] != "live" {
		t.Fatalf("v1 %q", a.Body)
	}
	home := r.cat.parts[partHome].cache
	if !home.Has("trending") || !home.Has("popular") {
		t.Fatal("v1 rows not kept under trending/popular in the home partition")
	}
	// One row down: partial, logged as the row id.
	r.clk.Advance(121 * time.Second)
	r.up.set(v1Popular, reply{status: 404})
	r.clk.Advance(24 * time.Hour)
	a = r.wantStatus("/tv/v1/home", 200)
	if v := decodeBody(t, a.Body); v["source"] != "partial" {
		t.Fatalf("source %v", v["source"])
	}
	if !r.log.has("WARNING upstream popular: unavailable") {
		t.Fatalf("logs %q", r.log.all())
	}
}

func TestHomeV1Unusable(t *testing.T) {
	for name, body := range map[string]string{"no items": `{"rows":[]}`, "none usable": `{"items":[{"kind":"clip"}]}`,
		"not json": `nope`} {
		r := newRig(t)
		r.up.set(v1Trending, reply{status: 200, body: body})
		r.up.set(v1Popular, reply{status: 503})
		r.wantStatus("/tv/v1/home", 503)
		if !r.log.has("WARNING upstream trending: unavailable") || !r.log.has("WARNING upstream popular: unavailable") {
			t.Fatalf("%s: logs %q", name, r.log.all())
		}
	}
	// An empty items list is a usable, empty row.
	r := newRig(t)
	r.up.set(v1Trending, reply{status: 200, body: `{"items":[]}`})
	r.up.set(v1Popular, reply{status: 200, body: v1Body(4)})
	a := r.wantStatus("/tv/v1/home", 200)
	if v := decodeBody(t, a.Body); v["source"] != "partial" {
		t.Fatalf("source %v", v["source"])
	}
}

// The v1 rows are served stale and evicted on auth, as every part.
func TestHomeV1StaleAndAuth(t *testing.T) {
	r := newRig(t)
	r.up.set(v1Trending, reply{status: 200, body: v1Body(1)})
	r.up.set(v1Popular, reply{status: 200, body: v1Body(2)})
	r.wantStatus("/tv/v1/home", 200)
	r.clk.Advance(121 * time.Second)
	r.up.set(v1Trending, reply{status: 500})
	r.up.set(v1Popular, reply{status: 401})
	a := r.wantStatus("/tv/v1/home", 200)
	if v := decodeBody(t, a.Body); v["source"] != "stale" {
		t.Fatalf("source %v", v["source"])
	}
	if r.cat.parts[partHome].cache.Has("popular") {
		t.Fatal("auth kept popular")
	}
}

// C1: 65 distinct browse categories leave every home key in place.
func TestPartitionIsolation(t *testing.T) {
	r := newRig(t)
	homeUp(t, r.up, "all")
	r.up.set(v1Trending, reply{status: 200, body: v1Body(1)})
	r.up.set(v1Popular, reply{status: 200, body: v1Body(2)})
	r.wantStatus("/tv/v2/home?type=all", 200)
	r.wantStatus("/tv/v1/home", 200)
	for i := 0; i < 65; i++ {
		cat := fmt.Sprintf("c%d", i)
		r.up.set("/api/v1/explore/browse/category?type=movies&id="+cat, reply{status: 200, body: catBody("C")})
		r.wantStatus("/tv/v2/browse?type=movies&cat="+cat, 200)
	}
	home := r.cat.parts[partHome].cache
	for _, name := range []string{views.HeadSpec("all").Name, views.TailSpec("all", 0).Name, views.StripSpec("all").Name,
		views.TopSpec("all").Name, "trending", "popular"} {
		if !home.Has(name) {
			t.Errorf("home key %q evicted by browse", name)
		}
	}
	if n := r.cat.parts[partBrowse].cache.Len(); n != 64 {
		t.Fatalf("browse partition holds %d, want its bound 64", n)
	}
	if r.cat.parts[partBrowse].cache.Has("browse cat movies c0") {
		t.Fatal("least recently used browse entry kept")
	}
}

func TestNewPagesUsePlainLoad(t *testing.T) {
	r := newRig(t)
	p0, p1 := views.PopularSpec("all", 0), views.PopularSpec("all", 1)
	r.up.set(p0.Path, reply{status: 404})
	r.wantStatus("/tv/v2/new?type=all", 503) // a 404 is an outage here, not "no such page"
	if !r.log.has("WARNING upstream " + p0.Name + ": unavailable") {
		t.Fatalf("logs %q", r.log.all())
	}
	r.up.set(p0.Path, reply{status: 200, body: fixture(t, "new/page0.json", nil)})
	r.up.set(p1.Path, reply{status: 400})
	r.wantStatus("/tv/v2/new/rows?type=all&page=1", 503)
	r.up.set(p1.Path, reply{status: 200, body: fixture(t, "new/page1.json", nil)})
	a := r.wantStatus("/tv/v2/new/rows?type=all&page=1", 200)
	if a.NoStore {
		t.Fatal("kept page 1 marked no-store")
	}
	if !r.cat.parts[partBrowse].cache.Has(p0.Name) || !r.cat.parts[partBrowse].cache.Has(p1.Name) {
		t.Fatal("new pages not in the browse partition")
	}
	// A pending later page is answered, never kept and marked no-store.
	r.clk.Advance(121 * time.Second)
	r.up.set(p1.Path, reply{status: 200, body: fixture(t, "new/page1.json", map[string]any{"building": true})})
	if a := r.wantStatus("/tv/v2/new/rows?type=all&page=1", 200); !a.NoStore {
		t.Fatal("pending page 1 not no-store")
	}
	// Page 0 still building: an empty building page, page 1 never asked.
	r.clk.Advance(121 * time.Second)
	r.up.set(p0.Path, reply{status: 200, body: fixture(t, "new/page0.json", map[string]any{"building": true})})
	before := r.up.count(p1.Path)
	a = r.wantStatus("/tv/v2/new/rows?type=all&page=1", 200)
	if v := decodeBody(t, a.Body); v["building"] != true || !a.NoStore || r.up.count(p1.Path) != before {
		t.Fatalf("building page 0: %q nostore=%v", a.Body, a.NoStore)
	}
}

func TestDeadlinesHomeFamily(t *testing.T) {
	checkDeadline(t, "/tv/v2/home?type=all", 5*time.Second, 503)
	checkDeadline(t, "/tv/v2/home/rows?type=shows&page=3", 5*time.Second, 503)
	checkDeadline(t, "/tv/v2/new/rows?type=movies&page=2", 5*time.Second, 503)
	checkDeadline(t, "/tv/v1/home", 5*time.Second, 503) // no request deadline: each flight's own 5 s
}

// The home deadline is absolute: tail pages asked later in the window wait only until start+5 s.
func TestHomeWindowDeadlineIsAbsolute(t *testing.T) {
	r := newRig(t)
	homeUp(t, r.up, "all")
	hold0 := make(chan struct{})
	r.up.set(views.TailSpec("all", 0).Path, reply{status: 200, hold: hold0,
		body: fixture(t, "home/tail.json", map[string]any{"page": 0, "rows": []any{}, "more": true})})
	release := r.up.holdAll() // tail pages 1.. hang
	defer release()
	for n := 1; n < views.TailPages; n++ {
		r.up.mu.Lock()
		delete(r.up.routes, views.TailSpec("all", n).Path)
		r.up.mu.Unlock()
	}
	start := r.clk.Mono()
	r.up.starts = make(chan string, 64)
	ch := r.askAsync(context.Background(), "/tv/v2/home?type=all")
	waitFor(t, "first waiter", func() bool { return r.clk.timersAt(start+5*time.Second) > 0 })
	r.clk.Advance(3 * time.Second)
	close(hold0)
	tail1 := views.TailSpec("all", 1).Path
	waitFor(t, "tail page 1 asked", func() bool { return r.up.count(tail1) > 0 })
	// The tail-1 flight's own deadline is start+8 s; the request waits only to start+5 s.
	waitFor(t, "second waiter at start+5s", func() bool { return r.clk.timersAt(start+5*time.Second) > 0 })
	r.clk.Advance(2*time.Second - time.Nanosecond)
	select {
	case a := <-ch:
		t.Fatalf("answered %d early", a.Status)
	case <-time.After(30 * time.Millisecond):
	}
	r.clk.Advance(time.Nanosecond)
	select {
	case a := <-ch:
		if a.Status != 200 && a.Status != 503 {
			t.Fatalf("status %d", a.Status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no answer at start+5s")
	}
}
