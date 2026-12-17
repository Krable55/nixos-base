package catalog

import (
	"context"
	"strings"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/route"
	"holyarrs-tv-proxy-go/internal/views"
)

// checkDeadline: with every upstream call hanging, the answer comes exactly at start+d of the
// injected Mono (a waiter timer is registered for that reading, and nothing is answered 1 ns
// before it), with status.
func checkDeadline(t *testing.T, target string, d time.Duration, status int) {
	t.Helper()
	r := newRig(t)
	release := r.up.holdAll()
	defer release()
	start := r.clk.Mono()
	ch := r.askAsync(context.Background(), target)
	waitFor(t, "waiter timer at start+"+d.String(), func() bool { return r.clk.timersAt(start+d) > 0 })
	r.clk.Advance(d - time.Nanosecond)
	select {
	case a := <-ch:
		t.Fatalf("%s: answered %d before its deadline", target, a.Status)
	case <-time.After(30 * time.Millisecond):
	}
	r.clk.Advance(time.Nanosecond)
	select {
	case a := <-ch:
		if a.Status != status {
			t.Fatalf("%s: status %d, want %d", target, a.Status, status)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: no answer at its deadline", target)
	}
	release()
}

// C8 (browse family): 5 s from request start.
func TestDeadlinesBrowseFamily(t *testing.T) {
	checkDeadline(t, catTarget, 5*time.Second, 503)
	checkDeadline(t, "/tv/v2/browse?type=shows&genre=18", 5*time.Second, 503)
	checkDeadline(t, "/tv/v2/browse/section?type=all&section=moods", 5*time.Second, 503)
	checkDeadline(t, "/tv/v2/new?type=movies", 5*time.Second, 503)
}

// C9: the request context is detached: a cancelled TV still fetches, publishes and gets an answer.
func TestDetachedContextStillPublishes(t *testing.T) {
	r := newRig(t)
	r.up.set(catPath, reply{status: 200, body: catBody("Action")})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a := r.cat.Answer(ctx, route.Classify(catTarget))
	if a.Status != 200 {
		t.Fatalf("status %d", a.Status)
	}
	if !r.cat.parts[partBrowse].cache.Has(catLabel) || r.up.count(catPath) != 1 {
		t.Fatal("cancelled request did not publish")
	}
}

// A TV that leaves mid-flight does not cancel the flight: it completes and publishes.
func TestDetachedContextMidFlight(t *testing.T) {
	r := newRig(t)
	hold := make(chan struct{})
	r.up.set(catPath, reply{status: 200, body: catBody("Action"), hold: hold})
	ctx, cancel := context.WithCancel(context.Background())
	r.up.starts = make(chan string, 4)
	ch := r.askAsync(ctx, catTarget)
	r.up.started(t)
	cancel()
	time.Sleep(10 * time.Millisecond)
	close(hold)
	if a := <-ch; a.Status != 200 {
		t.Fatalf("status %d", a.Status)
	}
	if !r.cat.parts[partBrowse].cache.Has(catLabel) {
		t.Fatal("flight did not publish")
	}
}

// C10: a parser panic is a 500, not a 503, and nothing crosses the package line.
func TestParserPanicIs500(t *testing.T) {
	r := newRig(t)
	r.up.set("/boom", reply{status: 200, body: `{}`})
	q := r.cat.newRequest(context.Background(), route.KindBrowse)
	got := q.loader(partBrowse, plain)([]views.Spec{{Name: "boom", Path: "/boom",
		Parse: func(any) any { panic("parser bug SECRET") }}})
	if len(got) != 0 {
		t.Fatalf("parts %v", got)
	}
	a := r.cat.finish(q, nil, nil, views.ErrUnavailable)
	if a.Status != 500 {
		t.Fatalf("status %d, want 500", a.Status)
	}
	if !r.log.has("ERROR internal error: panic") {
		t.Fatalf("logs %q", r.log.all())
	}
	for _, l := range r.log.all() {
		if strings.Contains(l, "SECRET") {
			t.Fatalf("log leaks the panic value: %q", l)
		}
	}
}

// After Close every view answers 500 (ErrClosed), logged as a fixed word.
func TestClosedIs500(t *testing.T) {
	r := newRig(t)
	r.cat.Close()
	if a := r.ask(catTarget); a.Status != 500 {
		t.Fatalf("status %d", a.Status)
	}
	if !r.log.has("ERROR internal error: closed") {
		t.Fatalf("logs %q", r.log.all())
	}
	if r.up.total() != 0 {
		t.Fatal("closed catalog called upstream")
	}
}

// Kinds that are not JSON views, and arguments the route grammar never gives, are 500s.
func TestInvariantViolationsAre500(t *testing.T) {
	r := newRig(t)
	for _, res := range []route.Result{{Kind: route.KindHealth, Status: 200}, {Kind: route.KindMedia, Status: 200},
		{Kind: route.KindRefused, Status: 404}, {Kind: route.Kind(999), Status: 200}} {
		if a := r.cat.Answer(context.Background(), res); a.Status != 500 || a.Errors == nil {
			t.Fatalf("%v: %+v", res.Kind, a)
		}
	}
	if !r.log.has("ERROR internal error: kind") {
		t.Fatalf("logs %q", r.log.all())
	}
	a := r.cat.Answer(context.Background(), route.Result{Kind: route.KindBrowse, Args: []string{"bogus", "x", ""}, Status: 200})
	if a.Status != 500 || !r.log.has("ERROR internal error: view") {
		t.Fatalf("bad grammar: %+v %q", a, r.log.all())
	}
	if r.up.total() != 0 {
		t.Fatal("invariant violation reached upstream")
	}
}
