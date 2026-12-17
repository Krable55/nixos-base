package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/route"
)

// A wait that runs out of time is logged as Python Catalog.cached does: "upstream <name>: timeout".
// Search waits 4 s, before its flight's own 5 s limit, so the wait (not the flight) ends first.
func TestTimeoutLogged(t *testing.T) {
	r := newRig(t)
	release := r.up.holdAll()
	defer release()
	name := r.searchSpecs("movies", "ab")[0].Name
	start := r.clk.Mono()
	ch := r.askAsync(context.Background(), searchTarget("movies", "ab"))
	waitFor(t, "waiter", func() bool { return r.clk.timersAt(start+4*time.Second) > 0 })
	r.clk.Advance(4 * time.Second)
	<-ch
	if !r.log.has("WARNING upstream " + name + ": timeout") {
		t.Fatalf("logs %q", r.log.all())
	}
}

// Concurrent identical requests share one flight.
func TestFlightShared(t *testing.T) {
	r := newRig(t)
	hold := make(chan struct{})
	r.up.set(catPath, reply{status: 200, body: catBody("Action"), hold: hold})
	r.up.starts = make(chan string, 16)
	var chans []<-chan Answer
	for i := 0; i < 8; i++ {
		chans = append(chans, r.askAsync(context.Background(), catTarget))
	}
	r.up.started(t)
	waitFor(t, "8 waiters", func() bool { n, _ := r.cat.parts[partBrowse].cache.Inflight(catLabel); return n == 8 })
	close(hold)
	for _, ch := range chans {
		if a := <-ch; a.Status != 200 {
			t.Fatalf("status %d", a.Status)
		}
	}
	if n := r.up.count(catPath); n != 1 {
		t.Fatalf("calls %d", n)
	}
}

// Close cancels every flight, waits for the loaders, closes every body and leaks no goroutine.
func TestCloseCancelsAndWaits(t *testing.T) {
	check := goroutineBaseline(t)
	clk, up, l := newClock(), newUp(t), &logs{}
	cat, err := New(testConfig(t, clk, up, l))
	if err != nil {
		t.Fatal(err)
	}
	release := up.holdAll()
	defer release()
	up.starts = make(chan string, 64)
	targets := []string{catTarget, "/tv/v2/home?type=all", "/tv/v1/home", searchTarget("all", "ab"),
		"/tv/v2/search?type=people", "/tv/v2/title/movie:5", dlTarget, "/tv/v2/new?type=shows"}
	var chans []chan Answer
	for _, target := range targets {
		ch := make(chan Answer, 1)
		res := route.Classify(target)
		go func() { ch <- cat.Answer(context.Background(), res) }()
		chans = append(chans, ch)
	}
	for i := 0; i < len(targets); i++ {
		up.started(t)
	}
	done := make(chan struct{})
	go func() { cat.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return")
	}
	for i, ch := range chans {
		select {
		case a := <-ch:
			if a.Status == 200 {
				t.Fatalf("%s answered 200 after Close", targets[i])
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: no answer after Close", targets[i])
		}
	}
	cat.Close()
	if n := up.open.Load(); n != 0 {
		t.Fatalf("%d bodies left open", n)
	}
	cat.cfg.Upstream.Close()
	check()
}

// Race churn: random targets, replies and clock moves from many goroutines; then Close with no leak.
func TestChurn(t *testing.T) {
	check := goroutineBaseline(t)
	clk, up, l := newClock(), newUp(t), &logs{}
	cfg := testConfig(t, clk, up, l)
	cat, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, clk: clk, up: up, log: l, cat: cat, cfg: cfg}
	homeUp(t, up, "all")
	r.scriptMovie501()
	r.scriptDownloads()
	r.scriptSeason("601", 1)
	targets := []string{catTarget, "/tv/v2/home?type=all", "/tv/v2/home/rows?type=all&page=2", "/tv/v1/home",
		searchTarget("all", "ab"), searchTarget("people", "tom"), "/tv/v2/search?type=people",
		"/tv/v2/title/movie:501", "/tv/v2/title/show:601/season/1", dlTarget, "/tv/v2/new?type=all",
		"/tv/v2/new/rows?type=all&page=1", "/tv/v2/browse/section?type=movies&section=genres"}
	replies := []reply{{status: 200, body: catBody("A")}, {status: 404}, {status: 401}, {status: 429}, {status: 500},
		{status: 200, body: "junk"}}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(seed int64) {
			defer wg.Done()
			rnd := rand.New(rand.NewSource(seed))
			for i := 0; i < 150; i++ {
				switch rnd.Intn(10) {
				case 0:
					clk.Advance(time.Duration(rnd.Intn(200)) * time.Second)
				case 1:
					up.set(catPath, replies[rnd.Intn(len(replies))])
				default:
					a := cat.Answer(context.Background(), route.Classify(targets[rnd.Intn(len(targets))]))
					if a.Status != 200 && a.Status != 404 && a.Status != 429 && a.Status != 503 {
						t.Errorf("status %d", a.Status)
					}
					if a.Status != 200 && a.Errors == nil {
						t.Errorf("error answer without a table")
					}
				}
			}
		}(int64(g))
	}
	wg.Wait()
	cat.Close()
	if n := up.open.Load(); n != 0 {
		t.Fatalf("%d bodies left open", n)
	}
	cfg.Upstream.Close()
	check()
}

// Catalog and Config format, print and encode as fixed markers: nothing of the client, the labeler
// keys or the clock leaks through fmt or encoding/json.
func TestFormattingIsFixed(t *testing.T) {
	r := newRig(t)
	for _, v := range []any{r.cat, r.cfg, &r.cfg} {
		for _, f := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x"} {
			got := fmt.Sprintf(f, v)
			if strings.Contains(got, "holyarrs.test") || strings.Contains(got, "0x") || strings.Contains(got, "upstream") ||
				!strings.Contains(got, "catalog") {
				t.Fatalf("%s of %T = %q", f, v, got)
			}
		}
		b, err := json.Marshal(v)
		if err != nil || !strings.Contains(string(b), "catalog") || strings.Contains(string(b), "holyarrs") {
			t.Fatalf("json %T = %s %v", v, b, err)
		}
	}
}

// No log line carries a search term or a title id, whatever fails.
func TestLogsNeverCarryTermsOrIds(t *testing.T) {
	r := newRig(t)
	r.up.def = &reply{status: 500}
	r.ask(searchTarget("all", "zebracorn"))
	r.ask(searchTarget("people", "zebracorn"))
	r.ask("/tv/v2/title/movie:987654")
	r.ask("/tv/v2/title/show:987654/season/3")
	r.up.def = &reply{status: 200, body: "junk"}
	r.clk.Advance(400 * time.Second)
	r.ask(searchTarget("all", "zebracorn"))
	r.ask("/tv/v2/title/movie:987654")
	if len(r.log.all()) == 0 {
		t.Fatal("nothing logged")
	}
	for _, line := range r.log.all() {
		if strings.Contains(line, "zebracorn") || strings.Contains(line, "987654") || strings.Contains(line, "hak_") {
			t.Fatalf("log leaks: %q", line)
		}
	}
}
