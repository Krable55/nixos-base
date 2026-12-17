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

func (r *rig) titleSpecs(kind, ident string) []views.Spec {
	r.t.Helper()
	specs, err := views.TitleSpecs(kind, ident, r.cfg.TitleLabel)
	if err != nil {
		r.t.Fatal(err)
	}
	return specs
}

func (r *rig) scriptMovie501() []views.Spec {
	specs := r.titleSpecs("movie", "501")
	r.up.set(specs[0].Path, reply{status: 200, body: fixture(r.t, "title/movie.json", nil)})
	r.up.set(specs[1].Path, reply{status: 200, body: fixture(r.t, "title/extras.json", nil)})
	r.up.set(specs[2].Path, reply{status: 200, body: fixture(r.t, "title/more_from.json", nil)})
	r.up.set(specs[3].Path, reply{status: 200, body: fixture(r.t, "title/reviews.json", nil)})
	return specs
}

func plainMain(kind string, ident int) string {
	return fmt.Sprintf(`{"kind":%q,"tmdb_id":"%d","name":"Plain %d","overview":"o"}`, kind, ident, ident)
}

func TestTitleServesFromTitlePartition(t *testing.T) {
	r := newRig(t)
	specs := r.scriptMovie501()
	a := r.wantStatus("/tv/v2/title/movie:501", 200)
	if v := decodeBody(t, a.Body); v["id"] != "movie:501" {
		t.Fatalf("body %q", a.Body)
	}
	for _, s := range specs {
		if !r.cat.parts[partTitle].cache.Has(s.Name) {
			t.Errorf("title part %q not kept", s.Name)
		}
		if strings.Contains(s.Name, "501") {
			t.Errorf("part name %q names the title", s.Name)
		}
	}
	if r.cat.parts[partHome].cache.Len()+r.cat.parts[partBrowse].cache.Len() != 0 {
		t.Fatal("title parts leaked into other partitions")
	}
}

// A 404 or 400 on the page (a final path) is "no such title": 404, logged as an outage, evicting.
func TestTitleFinalAbsent(t *testing.T) {
	for _, status := range []int{404, 400} {
		r := newRig(t)
		specs := r.scriptMovie501()
		r.wantStatus("/tv/v2/title/movie:501", 200)
		r.clk.Advance(121 * time.Second)
		r.up.set(specs[0].Path, reply{status: status})
		a := r.wantStatus("/tv/v2/title/movie:501", 404)
		if a.Errors[429] != contract.Title[429] {
			t.Fatal("title answer not with the Title table")
		}
		if !r.log.has("WARNING upstream " + specs[0].Name + ": unavailable") {
			t.Fatalf("logs %q", r.log.all())
		}
		if r.cat.parts[partTitle].cache.Has(specs[0].Name) {
			t.Fatal("final Absent kept the older page")
		}
	}
}

// A title the key's owner hid is a 404 and evicts the older page (Python: Missing from the parser).
func TestTitleHidden(t *testing.T) {
	r := newRig(t)
	specs := r.scriptMovie501()
	r.wantStatus("/tv/v2/title/movie:501", 200)
	r.clk.Advance(121 * time.Second)
	r.up.set(specs[0].Path, reply{status: 200, body: fixture(t, "title/movie.json", map[string]any{"hidden": true})})
	r.wantStatus("/tv/v2/title/movie:501", 404)
	if r.cat.parts[partTitle].cache.Has(specs[0].Name) {
		t.Fatal("hidden kept the older page")
	}
	r.up.set(specs[0].Path, reply{status: 500})
	r.wantStatus("/tv/v2/title/movie:501", 503)
}

// A 404 on an optional part is an outage: the answer is partial.
func TestTitleOptionalMissingIsPartial(t *testing.T) {
	r := newRig(t)
	specs := r.scriptMovie501()
	r.up.set(specs[1].Path, reply{status: 404})
	r.wantSource("/tv/v2/title/movie:501", "partial", "")
}

func TestTitleUnavailableAndRefused(t *testing.T) {
	r := newRig(t)
	specs := r.scriptMovie501()
	r.up.set(specs[0].Path, reply{status: 502})
	if a := r.wantStatus("/tv/v2/title/movie:501", 503); a.Errors[503] != contract.Title[503] {
		t.Fatal("table")
	}
	r.up.set(specs[0].Path, reply{status: 429})
	want429(t, r.ask("/tv/v2/title/movie:501"), contract.Title)
	// An optional part refused does not make a 429.
	r.up.set(specs[0].Path, reply{status: 200, body: fixture(t, "title/movie.json", nil)})
	r.up.set(specs[3].Path, reply{status: 429})
	r.wantSource("/tv/v2/title/movie:501", "partial", "")
}

// C6: the title bucket is 24 at 6/s and is not the search bucket.
func TestTitleBucket(t *testing.T) {
	r := newRig(t)
	for id := 1; id <= 7; id++ {
		r.up.set(r.titleSpecs("movie", fmt.Sprint(id))[0].Path, reply{status: 200, body: plainMain("movie", id)})
	}
	for id := 1; id <= 6; id++ { // four fetches each: 24 tokens
		r.wantStatus(fmt.Sprintf("/tv/v2/title/movie:%d", id), 200)
	}
	calls := r.up.total()
	want429(t, r.ask("/tv/v2/title/movie:7"), contract.Title)
	if r.up.total() != calls {
		t.Fatal("refused title fetches reached upstream")
	}
	r.scriptSearch("movies", "ab")
	r.wantStatus(searchTarget("movies", "ab"), 200) // the search bucket is its own
	r.clk.Advance(667 * time.Millisecond)           // 4.002 tokens
	r.wantStatus("/tv/v2/title/movie:7", 200)
}

// The search bucket being empty does not refuse titles.
func TestTitleBucketIndependentOfSearch(t *testing.T) {
	r := newRig(t)
	for i := 0; i < 7; i++ {
		r.scriptSearch("movies", fmt.Sprintf("q%d", i))
		r.ask(searchTarget("movies", fmt.Sprintf("q%d", i)))
	}
	want429(t, r.ask(searchTarget("movies", "q6")), contract.Search)
	r.scriptMovie501()
	r.wantStatus("/tv/v2/title/movie:501", 200)
}

// C7: twelve title fetches at once; more are refused at once.
func TestTitleSlots(t *testing.T) {
	r := newRig(t)
	release := r.up.holdAll()
	defer release()
	r.up.starts = make(chan string, 64)
	var waits []<-chan Answer
	for id := 1; id <= 3; id++ {
		waits = append(waits, r.askAsync(context.Background(), fmt.Sprintf("/tv/v2/title/movie:%d", id)))
	}
	for i := 0; i < 12; i++ {
		r.up.started(t)
	}
	want429(t, r.ask("/tv/v2/title/movie:4"), contract.Title)
	if r.up.total() != 12 {
		t.Fatalf("calls %d", r.up.total())
	}
	// Search slots are their own.
	r.scriptSearch("movies", "ab")
	r.wantStatus(searchTarget("movies", "ab"), 200)
	release()
	for _, w := range waits {
		if a := <-w; a.Status != 503 {
			t.Fatalf("held title answered %d", a.Status)
		}
	}
}

func (r *rig) scriptSeason(ident string, n int) (main, season, files string) {
	main = r.titleSpecs("show", ident)[0].Path
	season = fmt.Sprintf("/api/v1/metadata/show/%s/seasons/%d", ident, n)
	files = fmt.Sprintf("/api/v1/titles/72/episodes?season=%d&files=1", n)
	r.up.set(main, reply{status: 200, body: fixture(r.t, "title/show.json", nil)})
	r.up.set(season, reply{status: 200, body: fixture(r.t, "title/season.json", nil)})
	r.up.set(files, reply{status: 200, body: fixture(r.t, "title/episodes.json", nil)})
	return
}

func TestSeason(t *testing.T) {
	r := newRig(t)
	_, season, files := r.scriptSeason("601", 1)
	a := r.wantStatus("/tv/v2/title/show:601/season/1", 200)
	if v := decodeBody(t, a.Body); v["source"] != "live" || v["available"] == nil {
		t.Fatalf("body %q", a.Body)
	}
	if !r.cat.parts[partTitle].cache.Has(r.cfg.TitleLabel("season 1", "show", "601")) {
		t.Fatal("season part not kept")
	}
	// Library episodes missing: partial.
	r.clk.Advance(121 * time.Second)
	r.up.set(files, reply{status: 500})
	r.clk.Advance(24 * time.Hour)
	r.wantSource("/tv/v2/title/show:601/season/1", "partial", "")
	// The season itself missing (final path): 404.
	r.clk.Advance(121 * time.Second)
	r.up.set(season, reply{status: 404})
	r.wantStatus("/tv/v2/title/show:601/season/1", 404)
}

// The 429 of a season is decided on the part that is missing: the page, else the season.
func TestSeasonRefusals(t *testing.T) {
	r := newRig(t)
	main, season, _ := r.scriptSeason("601", 2)
	r.up.set(season, reply{status: 429})
	want429(t, r.ask("/tv/v2/title/show:601/season/2"), contract.Title)
	r.up.set(season, reply{status: 503})
	r.wantStatus("/tv/v2/title/show:601/season/2", 503)
	r.clk.Advance(121 * time.Second)
	r.up.set(main, reply{status: 429})
	r.clk.Advance(24 * time.Hour)
	want429(t, r.ask("/tv/v2/title/show:601/season/2"), contract.Title)
}

func TestDeadlinesTitle(t *testing.T) {
	checkDeadline(t, "/tv/v2/title/movie:501", 5*time.Second, 503)
	checkDeadline(t, "/tv/v2/title/show:601/season/0", 5*time.Second, 503)
}
