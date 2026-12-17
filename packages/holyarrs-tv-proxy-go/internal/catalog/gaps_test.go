package catalog

import (
	"context"
	"fmt"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/contract"
	"holyarrs-tv-proxy-go/internal/route"
)

// Close does not return while a loader is still running, even one that ignores cancellation.
func TestCloseWaitsForLoaders(t *testing.T) {
	r := newRig(t)
	hold := make(chan struct{})
	r.up.set(catPath, reply{status: 200, body: catBody("A"), hold: hold, deaf: true})
	r.up.starts = make(chan string, 4)
	ch := r.askAsync(context.Background(), catTarget)
	r.up.started(t)
	done := make(chan struct{})
	go func() { r.cat.Close(); close(done) }()
	select {
	case <-done:
		t.Fatal("Close returned while a loader was running")
	case <-time.After(50 * time.Millisecond):
	}
	close(hold)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return")
	}
	<-ch
}

// A Result with fewer Args than its kind's groups reads the missing ones as empty, never panics.
func TestShortArgs(t *testing.T) {
	r := newRig(t)
	r.up.set(catPath, reply{status: 200, body: catBody("Action")})
	a := r.cat.Answer(context.Background(), route.Result{Kind: route.KindBrowse, Args: []string{"movies", "action"}, Status: 200})
	if a.Status != 200 {
		t.Fatalf("status %d", a.Status)
	}
	if a := r.cat.Answer(nil, route.Result{Kind: route.KindBrowse, Args: []string{"movies", "action"}, Status: 200}); a.Status != 200 { //nolint:staticcheck // a nil context is served
		t.Fatalf("nil ctx: status %d", a.Status)
	}
}

// The v1 home after Close is a 500 (a cache fault), not a 503.
func TestHomeV1ClosedIs500(t *testing.T) {
	r := newRig(t)
	r.cat.Close()
	if a := r.ask("/tv/v1/home"); a.Status != 500 || !r.log.has("ERROR internal error: closed") {
		t.Fatalf("status %d logs %q", a.Status, r.log.all())
	}
}

// C6, exact: with the show's page cached and no Library title, each season costs one token: 24
// tokens, then refusal; 1/6 s later exactly one more.
func TestTitleBucketExact(t *testing.T) {
	r := newRig(t)
	r.up.set(r.titleSpecs("show", "601")[0].Path, reply{status: 200, body: fixture(t, "title/show.json", map[string]any{"title_id": nil})})
	for n := 0; n <= 30; n++ {
		r.up.set(fmt.Sprintf("/api/v1/metadata/show/601/seasons/%d", n),
			reply{status: 200, body: fixture(t, "title/season.json", map[string]any{"season": n})})
	}
	r.wantStatus("/tv/v2/title/show:601/season/0", 200) // page + season 0: 2 tokens
	for n := 1; n <= 22; n++ {
		r.wantStatus(fmt.Sprintf("/tv/v2/title/show:601/season/%d", n), 200)
	}
	want429(t, r.ask("/tv/v2/title/show:601/season/23"), contract.Title)
	r.clk.Advance(166 * time.Millisecond) // 0.996 of a token
	want429(t, r.ask("/tv/v2/title/show:601/season/23"), contract.Title)
	r.clk.Advance(time.Millisecond)
	r.wantStatus("/tv/v2/title/show:601/season/23", 200)
	want429(t, r.ask("/tv/v2/title/show:601/season/24"), contract.Title)
}
