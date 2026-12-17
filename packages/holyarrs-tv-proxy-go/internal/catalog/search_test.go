package catalog

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/contract"
	"holyarrs-tv-proxy-go/internal/views"
)

func lookupBody(group string, names ...string) string {
	key := map[string]string{"movie": "movies", "show": "shows"}[group]
	s := `{"` + key + `":[`
	for i, n := range names {
		if i > 0 {
			s += ","
		}
		s += fmt.Sprintf(`{"ids":{"tmdb":%d},"name":%q,"overview":"o","year":2001}`, 100+i, n)
	}
	return s + "]}"
}

const peopleBody = `{"people":[{"id":"31","name":"Tom Hanks","department":"Acting","note":"3 titles"}]}`

// searchSpecs is the lookup specs of a search target's type and raw q.
func (r *rig) searchSpecs(kind, raw string) []views.Spec {
	r.t.Helper()
	_, specs, err := views.SearchSpecs(kind, raw, r.cfg.SearchLabel)
	if err != nil {
		r.t.Fatal(err)
	}
	return specs
}

func searchTarget(kind, q string) string { return "/tv/v2/search?type=" + kind + "&q=" + q }

func (r *rig) scriptSearch(kind, q string) {
	for _, s := range r.searchSpecs(kind, q) {
		group := "movie"
		if strings.Contains(s.Path, "/shows/") {
			group = "show"
		}
		r.up.set(s.Path, reply{status: 200, body: lookupBody(group, "Q "+q)})
	}
}

func want429(t *testing.T, a Answer, table contract.Table) {
	t.Helper()
	if a.Status != 429 {
		t.Fatalf("status %d, want 429", a.Status)
	}
	if a.Errors[429] != table[429] {
		t.Fatalf("429 wording %v, want %v", a.Errors[429], table[429])
	}
}

func TestSearchServesAndCaches(t *testing.T) {
	r := newRig(t)
	r.scriptSearch("all", "ab")
	a := r.wantStatus(searchTarget("all", "ab"), 200)
	if v := decodeBody(t, a.Body); v["q"] != "ab" || v["source"] != "live" {
		t.Fatalf("body %q", a.Body)
	}
	for _, s := range r.searchSpecs("all", "ab") {
		if !r.cat.parts[partSearch].cache.Has(s.Name) || strings.Contains(s.Name, "ab") {
			t.Fatalf("part %q not kept in search partition (or names the term)", s.Name)
		}
	}
	before := r.up.total()
	r.clk.Advance(299 * time.Second)
	r.wantStatus(searchTarget("all", "AB"), 200) // case-insensitive label: the same parts
	if r.up.total() != before {
		t.Fatal("fresh search called upstream")
	}
}

func TestSearchBadTermIs400(t *testing.T) {
	r := newRig(t)
	for _, q := range []string{"%FF%FE", "%20a", "%00%01"} {
		a := r.wantStatus(searchTarget("movies", q), 400)
		if a.Errors[400] != contract.Search[400] {
			t.Fatalf("table %v", a.Errors)
		}
	}
	if a := r.wantStatus(searchTarget("people", "%C3%28"), 400); a.Errors[429] != contract.Search[429] {
		t.Fatal("people bad term not with the Search table")
	}
	if r.up.total() != 0 {
		t.Fatal("bad term reached upstream")
	}
}

// C6: bucket 6 at 1.5/s, paid only by a real fetch; a refused part with no copy is a 429.
func TestSearchBucket(t *testing.T) {
	r := newRig(t)
	for i := 0; i < 7; i++ {
		r.scriptSearch("movies", fmt.Sprintf("q%d", i))
	}
	for i := 0; i < 6; i++ {
		r.wantStatus(searchTarget("movies", fmt.Sprintf("q%d", i)), 200)
	}
	r.wantStatus(searchTarget("movies", "q0"), 200) // a cache hit costs nothing
	want429(t, r.ask(searchTarget("movies", "q6")), contract.Search)
	if r.up.total() != 6 {
		t.Fatalf("calls %d: a refused fetch reached upstream", r.up.total())
	}
	r.clk.Advance(666 * time.Millisecond) // 0.999 of a token
	want429(t, r.ask(searchTarget("movies", "q6")), contract.Search)
	r.clk.Advance(time.Millisecond) // 1.0005 tokens since the last take
	r.wantStatus(searchTarget("movies", "q6"), 200)
	for _, l := range r.log.all() {
		if strings.Contains(l, "rate_limited") {
			t.Fatalf("a local refusal was logged: %q", l)
		}
	}
}

// C6: HolyArrs' own 429 counts as a refusal (429, logged); other outages are 503.
func TestSearchUpstream429(t *testing.T) {
	r := newRig(t)
	spec := r.searchSpecs("movies", "ab")[0]
	r.up.set(spec.Path, reply{status: 429})
	want429(t, r.ask(searchTarget("movies", "ab")), contract.Search)
	if !r.log.has("WARNING upstream " + spec.Name + ": rate_limited") {
		t.Fatalf("logs %q", r.log.all())
	}
	r.up.set(spec.Path, reply{status: 503})
	r.wantStatus(searchTarget("movies", "ab"), 503)
	// With a copy, a refusal serves it stale: not a 429.
	r.up.set(spec.Path, reply{status: 200, body: lookupBody("movie", "Ab")})
	r.wantStatus(searchTarget("movies", "ab"), 200)
	r.clk.Advance(301 * time.Second)
	r.up.set(spec.Path, reply{status: 429})
	r.wantSource(searchTarget("movies", "ab"), "stale", "")
}

// An "all" search with one group refused and the other answered is a partial 200.
func TestSearchPartialRefusal(t *testing.T) {
	r := newRig(t)
	specs := r.searchSpecs("all", "ab")
	r.up.set(specs[0].Path, reply{status: 200, body: lookupBody("movie", "Ab")})
	r.up.set(specs[1].Path, reply{status: 429})
	r.wantSource(searchTarget("all", "ab"), "partial", "")
}

// C7: four fetches at once; a fifth is refused at once (429); the shelf takes no slot.
func TestSearchSlots(t *testing.T) {
	r := newRig(t)
	release := r.up.holdAll()
	defer release()
	r.up.starts = make(chan string, 16)
	var waits []<-chan Answer
	for i := 0; i < 4; i++ {
		waits = append(waits, r.askAsync(context.Background(), searchTarget("movies", fmt.Sprintf("s%d", i))))
		r.up.started(t)
	}
	want429(t, r.ask(searchTarget("movies", "s4")), contract.Search)
	if r.up.total() != 4 {
		t.Fatalf("calls %d", r.up.total())
	}
	// People search shares the slots.
	want429(t, r.ask(searchTarget("people", "tom")), contract.Search)
	// The shelf does not take a slot.
	r.up.set("/api/v1/people/shelves/library", reply{status: 200, body: peopleBody})
	r.wantStatus("/tv/v2/search?type=people", 200)
	release()
	for _, w := range waits {
		if a := <-w; a.Status != 503 {
			t.Fatalf("held search answered %d", a.Status)
		}
	}
	r.scriptSearch("movies", "s5")
	r.wantStatus(searchTarget("movies", "s5"), 200) // slots came back
}

// The shelf pays the search bucket.
func TestShelfPaysBucket(t *testing.T) {
	r := newRig(t)
	for i := 0; i < 6; i++ {
		r.scriptSearch("movies", fmt.Sprintf("q%d", i))
		r.wantStatus(searchTarget("movies", fmt.Sprintf("q%d", i)), 200)
	}
	r.up.set("/api/v1/people/shelves/library", reply{status: 200, body: peopleBody})
	want429(t, r.ask("/tv/v2/search?type=people"), contract.Search)
	if !r.cat.parts[partShelf].cache.Has("search people library") && r.up.count("/api/v1/people/shelves/library") != 0 {
		t.Fatal("refused shelf reached upstream")
	}
}

func TestPeopleSearch(t *testing.T) {
	r := newRig(t)
	_, spec, err := views.PeopleSearchSpec("tom", r.cfg.SearchLabel)
	if err != nil {
		t.Fatal(err)
	}
	r.up.set(spec.Path, reply{status: 200, body: peopleBody})
	a := r.wantStatus(searchTarget("people", "tom"), 200)
	if v := decodeBody(t, a.Body); v["q"] != "tom" {
		t.Fatalf("body %q", a.Body)
	}
	if !r.cat.parts[partSearch].cache.Has(spec.Name) {
		t.Fatal("people part not in the search partition")
	}
}

// The shelf flight outlives the 4 s request (its own 60 s timeout) and publishes.
func TestShelfOutlivesRequest(t *testing.T) {
	r := newRig(t)
	hold := make(chan struct{})
	r.up.set("/api/v1/people/shelves/library", reply{status: 200, body: peopleBody, hold: hold})
	start := r.clk.Mono()
	ch := r.askAsync(context.Background(), "/tv/v2/search?type=people")
	waitFor(t, "shelf waiter", func() bool { return r.clk.timersAt(start+4*time.Second) > 0 })
	if r.clk.timersAt(start+60*time.Second) == 0 {
		t.Fatal("shelf flight has no 60 s timeout")
	}
	r.clk.Advance(4 * time.Second)
	if a := <-ch; a.Status != 503 {
		t.Fatalf("status %d, want 503", a.Status)
	}
	r.clk.Advance(6 * time.Second)
	close(hold)
	waitFor(t, "shelf published", func() bool { return r.cat.parts[partShelf].cache.Has("search people library") })
	r.wantStatus("/tv/v2/search?type=people", 200)
	if n := r.up.count("/api/v1/people/shelves/library"); n != 1 {
		t.Fatalf("calls %d", n)
	}
}

func TestDeadlinesSearch(t *testing.T) {
	checkDeadline(t, searchTarget("movies", "ab"), 4*time.Second, 503)
	checkDeadline(t, searchTarget("all", "ab"), 4*time.Second, 503)
	checkDeadline(t, searchTarget("people", "ab"), 4*time.Second, 503)
	checkDeadline(t, "/tv/v2/search?type=people", 4*time.Second, 503)
}
