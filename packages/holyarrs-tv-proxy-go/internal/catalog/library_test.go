package catalog

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/contract"
	"holyarrs-tv-proxy-go/internal/mediagate"
	"holyarrs-tv-proxy-go/internal/route"
	"holyarrs-tv-proxy-go/internal/upstream"
	"holyarrs-tv-proxy-go/internal/views"
)

// Every value here is made up.
const (
	mediaKey      = "0123456789abcdef0123456789abcdef"
	otherMediaKey = "fedcba9876543210fedcba9876543210"
	userA         = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa1"
	userB         = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb2"
	movieID       = "00112233445566778899aabbccddeeff"

	listTarget = "/tv/v2/library?type=movies"
	itemTarget = "/tv/v2/library/item/" + movieID
)

// fakeMedia is the media server as measured: 2082 movies for a named user, 1773 to a query that names
// none. Every movie's title names the user it was read for.
type fakeMedia struct {
	t  testing.TB
	mu sync.Mutex
	// user is whom /Users names. probe, recent, resume and item, if not 0, are the status of that read.
	user                        string
	probe, recent, resume, item int
	position                    int
	itemType                    string
	hold                        chan struct{} // if set, library reads wait for it
	probes                      int
	reads                       []string
	starts                      chan string
}

func (f *fakeMedia) edit(fn func()) { f.mu.Lock(); defer f.mu.Unlock(); fn() }

// count is how many library reads so far hold part.
func (f *fakeMedia) count(part string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.reads {
		if strings.Contains(r, part) {
			n++
		}
	}
	return n
}

func (f *fakeMedia) movie(user string) string {
	return fmt.Sprintf(`{"Type":%q,"Id":%q,"Name":"Film of %s","UserData":{"PlaybackPositionTicks":%d,"Played":false}}`,
		f.itemType, movieID, user[:1], f.position)
}

func (f *fakeMedia) RoundTrip(req *http.Request) (*http.Response, error) {
	uri, query := req.URL.RequestURI(), req.URL.Query()
	list := func(count int, items string) string {
		return fmt.Sprintf(`{"Items":[%s],"TotalRecordCount":%d,"StartIndex":0}`, items, count)
	}
	f.mu.Lock()
	status, body, hold := 200, "", chan struct{}(nil)
	probe := true
	switch {
	case uri == "/System/Info":
		body = `{}`
	case uri == "/Users/Me":
		status = 400
	case uri == "/Users":
		body = `[{"Id":"` + f.user + `","Policy":{"IsDisabled":false}}]`
	case query.Get("Limit") == "0":
		body = list(2082, "")
	default:
		probe = false
		f.reads = append(f.reads, uri)
		hold = f.hold
		over := f.recent
		switch user := query.Get("UserId"); {
		case req.URL.Path != "/Items":
			over, body = f.item, f.movie(query.Get("userId"))
		case user == "":
			body = list(1773, "")
		case query.Get("Filters") == "IsResumable":
			over, body = f.resume, list(4, f.movie(user))
		default:
			body = list(2082, f.movie(user))
		}
		if over != 0 {
			status = over
		}
	}
	if probe {
		f.probes++
		if f.probe != 0 {
			status = f.probe
		}
	}
	starts := f.starts
	f.mu.Unlock()
	// A round may try any key the file holds; a read for the TV only the one a round checked.
	if a := req.Header.Get("Authorization"); req.Header.Get("X-Api-Key") != "" || !probe && !strings.Contains(a, `Token="`+mediaKey+`"`) {
		f.t.Errorf("media server call without exactly its validated key: %q", uri)
	}
	if !probe && starts != nil {
		starts <- uri
	}
	if hold != nil {
		select {
		case <-hold:
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)), Request: req}, nil
}

// mediaRig is a rig with a media server behind a real gate, whose rounds run only when asked for.
type mediaRig struct {
	*rig
	media *fakeMedia
	gate  *mediagate.Gate
	key   atomic.Value // the key file
	tick  chan time.Time
	idle  chan struct{} // a round has ended and Run waits
	// changed, if set, gets each new reading the gate stores, in the goroutine that stores it and under
	// the gate's lock: a refusal's reading in the very goroutine that was refused.
	changed atomic.Pointer[func(mediagate.Reading)]
}

// newMediaRig starts with no round made: the gate is Down.
func newMediaRig(t testing.TB) *mediaRig {
	t.Helper()
	m := &mediaRig{rig: &rig{t: t, clk: newClock(), up: newUp(t), log: &logs{}},
		media: &fakeMedia{t: t, user: userA, position: 5000, itemType: "Movie"},
		tick:  make(chan time.Time), idle: make(chan struct{}, 64)}
	m.key.Store(mediaKey)
	m.cfg = testConfig(t, m.clk, m.up, m.log)
	// The client's own key function returns a well-shaped key no round checked. It must never be sent.
	client, err := upstream.New(upstream.Config{BaseURL: "http://media.test", Credential: upstream.MediaServer,
		Key: func() string { return otherMediaKey }, ShareImages: m.cfg.Upstream, Transport: m.media})
	if err != nil {
		t.Fatal(err)
	}
	m.gate = mediagate.New(client, func() string { return m.key.Load().(string) }, func(r mediagate.Reading) {
		if f := m.changed.Load(); f != nil {
			(*f)(r)
		}
	})
	m.cfg.Media = &MediaServer{Client: client, Gate: m.gate}
	if m.cat, err = New(m.cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.cat.Close)
	return m
}

// run starts the gate's rounds and waits for the first.
func (m *mediaRig) run() *mediaRig {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.gate.Run(ctx, func(time.Duration) <-chan time.Time { m.idle <- struct{}{}; return m.tick })
	}()
	m.t.Cleanup(func() { cancel(); <-done })
	m.round()
	return m
}

// round waits for a round to end.
func (m *mediaRig) round() {
	m.t.Helper()
	select {
	case <-m.idle:
	case <-time.After(5 * time.Second):
		m.t.Fatal("no round ended")
	}
}

// reprobe makes one more round.
func (m *mediaRig) reprobe() { m.t.Helper(); m.tick <- time.Time{}; m.round() }

func openRig(t testing.TB) *mediaRig { t.Helper(); return newMediaRig(t).run() }

// want asks target and checks the status and, for a refusal, that it is worded by library.v2's table.
func (m *mediaRig) want(target string, status int) Answer {
	m.t.Helper()
	a := m.ask(target)
	m.check(a, status)
	return a
}

func (m *mediaRig) check(a Answer, status int) {
	m.t.Helper()
	if a.Status != status {
		m.t.Fatalf("status %d, want %d; logs %q", a.Status, status, m.log.all())
	}
	if status != 200 {
		got, _ := a.Errors.Body(status)
		if want, ok := contract.Library.Body(status); !ok || string(got) != string(want) {
			m.t.Fatalf("%d is worded %q, want %q", status, got, want)
		}
	}
}

// row reports whether the answer has the row id.
func row(t testing.TB, a Answer, id string) bool {
	t.Helper()
	for _, r := range decodeBody(t, a.Body)["rows"].([]any) {
		if r.(map[string]any)["id"] == id {
			return true
		}
	}
	return false
}

func TestLibraryAsksTheGateFirst(t *testing.T) {
	for _, target := range []string{listTarget, itemTarget} {
		plain := newRig(t) // no media server
		if a := plain.ask(target); a.Status != 404 || plain.up.total() != 0 || len(plain.log.all()) != 0 {
			t.Errorf("not configured: %d, %d calls, logs %q", a.Status, plain.up.total(), plain.log.all())
		}

		m := newMediaRig(t)
		m.want(target, 503) // no round yet
		m.run()
		m.want(target, 200)
		before := m.media.count("")

		m.media.edit(func() { m.media.probe = 500 })
		m.reprobe()
		m.want(target, 503)
		m.media.edit(func() { m.media.probe = 401 })
		m.reprobe()
		m.want(target, 404)
		if n := m.media.count(""); n != before {
			t.Errorf("%s: %d media calls while the gate was closed", target, n-before)
		}
		if n := m.up.total(); n != 0 {
			t.Errorf("%s: %d HolyArrs calls", target, n)
		}
	}
}

func TestLibraryServesTheScopedCount(t *testing.T) {
	m := openRig(t)
	a := m.want(listTarget, 200)
	v := decodeBody(t, a.Body)
	if fmt.Sprint(v["total"]) != "2082" || v["source"] != "live" || !row(t, a, "continue") || !row(t, a, "recent") || !a.NoStore {
		t.Fatalf("no-store %v, body %s", a.NoStore, a.Body)
	}
	for _, private := range []string{userA, mediaKey, "media.test"} {
		if strings.Contains(string(a.Body), private) {
			t.Errorf("the answer holds %q", private)
		}
	}
}

func TestLibraryListFreshness(t *testing.T) {
	m := openRig(t)
	calls := func(recent, resume int) {
		t.Helper()
		if r, c := m.media.count("DateCreated"), m.media.count("IsResumable"); r != recent || c != resume {
			t.Fatalf("recent %d and continue %d calls, want %d and %d", r, c, recent, resume)
		}
	}
	m.want(listTarget, 200)
	calls(1, 1)
	m.clk.Advance(5*time.Second - 1)
	m.want(listTarget, 200)
	calls(1, 1)
	m.clk.Advance(1) // 5 s: continue is due, recent is not
	m.want(listTarget, 200)
	calls(1, 2)
	m.clk.Advance(115*time.Second - 1)
	m.want(listTarget, 200)
	calls(1, 3)
	m.clk.Advance(1) // 120 s: recent is due
	m.want(listTarget, 200)
	calls(2, 3)

	// An outage 5 s on: continue is left out, never shown stale.
	m.media.edit(func() { m.media.recent, m.media.resume = 500, 500 })
	m.clk.Advance(5 * time.Second)
	a := m.want(listTarget, 200)
	if v := decodeBody(t, a.Body); v["source"] != "partial" || row(t, a, "continue") || !row(t, a, "recent") {
		t.Fatalf("continue outage: %s", a.Body)
	}
	// Recent is served stale, for a day.
	m.clk.Advance(120 * time.Second)
	a = m.want(listTarget, 200)
	if v := decodeBody(t, a.Body); v["source"] != "stale" || row(t, a, "continue") || fmt.Sprint(v["total"]) != "2082" {
		t.Fatalf("recent outage: %s", a.Body)
	}
	m.clk.Advance(24 * time.Hour)
	m.want(listTarget, 503)
}

func TestLibraryDetailIsNeverCached(t *testing.T) {
	m := openRig(t)
	for i, position := range []int{5000, 9000} {
		m.media.edit(func() { m.media.position = position })
		a := m.want(itemTarget, 200)
		item := decodeBody(t, a.Body)["item"].(map[string]any)
		if fmt.Sprint(item["resume_ticks"]) != fmt.Sprint(position) || m.media.count(movieID) != i+1 {
			t.Fatalf("read %d: %s after %d calls", i, a.Body, m.media.count(movieID))
		}
	}
	if n := m.cat.parts[partLibraryItem].cache.Len(); n != 0 {
		t.Fatalf("%d details kept", n)
	}

	// Two at once are two calls: neither gets a position read before it asked.
	hold := make(chan struct{})
	m.media.edit(func() { m.media.hold, m.media.starts = hold, make(chan string, 2) })
	one, two := m.askAsync(context.Background(), itemTarget), m.askAsync(context.Background(), itemTarget)
	for range 2 {
		select {
		case <-m.media.starts:
		case <-time.After(5 * time.Second):
			t.Fatal("two details at once shared a call")
		}
	}
	close(hold)
	m.check(<-one, 200)
	m.check(<-two, 200)

	m.media.edit(func() { m.media.hold, m.media.starts, m.media.item = nil, nil, 500 })
	m.want(itemTarget, 503)
}

func TestLibraryDetailGone(t *testing.T) {
	m := openRig(t)
	m.media.edit(func() { m.media.item = 404 })
	m.want(itemTarget, 410)
	m.media.edit(func() { m.media.item, m.media.itemType = 0, "Series" })
	m.want(itemTarget, 410)
	m.want(listTarget, 503) // a list of anything but movies is unusable, not empty
}

func TestLibraryUsersNeverShareAnEntry(t *testing.T) {
	m := openRig(t)
	film := func(user string) {
		t.Helper()
		body := string(m.want(listTarget, 200).Body)
		if !strings.Contains(body, "Film of "+user[:1]) || strings.Count(body, "Film of") != 2 {
			t.Fatalf("not %s's list: %s", user[:1], body)
		}
	}
	film(userA)
	m.media.edit(func() { m.media.user = userB })
	m.reprobe()
	film(userB)
	// Back within every tier: the change dropped A's parts, so they are read again.
	m.media.edit(func() { m.media.user = userA })
	m.reprobe()
	film(userA)
	if r, c := m.media.count("DateCreated"), m.media.count("IsResumable"); r != 3 || c != 3 {
		t.Fatalf("%d recent and %d continue calls, want 3 and 3", r, c)
	}

	// The same when nothing of B's was kept to push A's out.
	m.media.edit(func() { m.media.user, m.media.recent, m.media.resume = userB, 500, 500 })
	m.reprobe()
	m.want(listTarget, 503)
	m.media.edit(func() { m.media.user, m.media.recent, m.media.resume = userA, 0, 0 })
	m.reprobe()
	film(userA)
	if r, c := m.media.count("DateCreated"), m.media.count("IsResumable"); r != 5 || c != 5 {
		t.Fatalf("%d recent and %d continue calls, want 5 and 5", r, c)
	}

	// The key itself holds the user, whatever the part is called, and a log never shows it.
	for _, p := range []part{partLibraryRecent, partLibraryContinue, partLibraryItem} {
		a, b := (&request{c: m.cat, user: userA}).cacheKey(p, "same"), (&request{c: m.cat, user: userB}).cacheKey(p, "same")
		if !strings.Contains(a, userA) || !strings.Contains(b, userB) || logName(a) != "same" {
			t.Errorf("%s: keys %q and %q, logged as %q", partitions[p].name, a, b, logName(a))
		}
	}
}

// What was read for a user who is no longer the one is not answered, nor is anything once the gate
// has closed, though it was open when the request began.
func TestLibraryGateChangesMidRequest(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*fakeMedia)
		status int
	}{
		"another user": {func(f *fakeMedia) { f.user = userB }, 503},
		"down":         {func(f *fakeMedia) { f.probe = 500 }, 503},
		"off":          {func(f *fakeMedia) { f.probe = 401 }, 404},
	} {
		for _, target := range []string{listTarget, itemTarget} {
			t.Run(name+" "+target, func(t *testing.T) {
				m := openRig(t)
				hold := make(chan struct{})
				m.media.edit(func() { m.media.hold, m.media.starts = hold, make(chan string, 2) })
				got := m.askAsync(context.Background(), target)
				<-m.media.starts
				m.media.edit(func() { c.change(m.media) })
				m.reprobe()
				close(hold)
				m.check(<-got, c.status)
			})
		}
	}
}

func TestLibraryRefusal(t *testing.T) {
	for _, status := range []int{401, 403} {
		for name, c := range map[string]struct {
			target string
			set    func(*fakeMedia, int)
		}{
			"recent":   {listTarget, func(f *fakeMedia, s int) { f.recent = s }},
			"continue": {listTarget, func(f *fakeMedia, s int) { f.resume = s }},
			"item":     {itemTarget, func(f *fakeMedia, s int) { f.item = s }},
		} {
			t.Run(fmt.Sprint(name, status), func(t *testing.T) {
				m := openRig(t)
				m.want(listTarget, 200)
				m.clk.Advance(120 * time.Second) // both parts due; recent could still be served stale
				m.media.edit(func() { c.set(m.media, status); m.media.probe = 401 })
				m.want(c.target, 403)
				m.want(c.target, 404)
				m.round() // the one the refusal queued
				m.want(listTarget, 404)
				m.want(itemTarget, 404)

				// Open again with the server failing: nothing of the old list is left to serve stale.
				m.media.edit(func() { c.set(m.media, 0); m.media.probe, m.media.recent = 0, 500 })
				m.reprobe()
				m.want(listTarget, 503)
				m.media.edit(func() { m.media.recent = 0 })
				m.want(listTarget, 200)
			})
		}
	}
}

// A list still fresh is dropped too when the detail is refused.
func TestLibraryRefusalDropsAFreshList(t *testing.T) {
	m := openRig(t)
	m.want(listTarget, 200)
	m.media.edit(func() { m.media.item, m.media.probe = 403, 401 })
	m.want(itemTarget, 403)
	m.round()
	m.media.edit(func() { m.media.probe = 0 })
	m.reprobe()
	m.want(listTarget, 200)
	if r, c := m.media.count("DateCreated"), m.media.count("IsResumable"); r != 2 || c != 2 {
		t.Fatalf("%d recent and %d continue calls, want 2 and 2", r, c)
	}
}

// A list in flight when a refusal drops every Library part is not answered from what it read before
// the drop, even if the gate is open again for the same user by the time it is done.
func TestLibraryRefusalMidRequestDropsWhatItRead(t *testing.T) {
	m := openRig(t)
	m.want(listTarget, 200)
	m.clk.Advance(5 * time.Second) // continue is due, recent is still fresh: read from the cache
	hold := make(chan struct{})
	m.media.edit(func() { m.media.hold, m.media.starts = hold, make(chan string, 4) })
	got := m.askAsync(context.Background(), listTarget)
	if uri := <-m.media.starts; !strings.Contains(uri, "IsResumable") {
		t.Fatalf("first read %q, want continue", uri)
	}
	m.media.edit(func() { m.media.hold, m.media.starts, m.media.item, m.media.probe = nil, nil, 403, 401 })
	m.want(itemTarget, 403) // drops every Library part, the cached recent included
	m.round()
	m.media.edit(func() { m.media.item, m.media.probe = 0, 0 })
	m.reprobe() // open again, for the same user
	close(hold)
	m.check(<-got, 503)
	m.want(listTarget, 200)
	if n := m.media.count("DateCreated"); n != 2 {
		t.Fatalf("%d recent calls, want 2: the dropped list is read again", n)
	}
}

// The Library is dropped before the gate is closed for a refusal, not after: once the gate is closed a
// round may open it again for the same user, and a request asked then, while the refused goroutine had
// yet to drop anything, would find the epoch it read under unchanged and answer what was read before
// the refusal. The gate tells of the refusal in the refused goroutine itself, so this is the moment.
func TestLibraryRefusalDropsBeforeTheGateCloses(t *testing.T) {
	m := openRig(t)
	m.want(listTarget, 200)
	before := m.cat.libraryEpoch()
	seen := make(chan uint64, 1)
	f := func(r mediagate.Reading) {
		if r.Reason == mediagate.ReasonRefused {
			seen <- m.cat.libraryEpoch()
		}
	}
	m.changed.Store(&f)
	m.media.edit(func() { m.media.item, m.media.probe = 403, 401 })
	m.want(itemTarget, 403)
	m.round()
	select {
	case at := <-seen:
		if at == before {
			t.Fatalf("the gate closed for the refusal with the Library still at epoch %d: not yet dropped", at)
		}
	default:
		t.Fatal("the gate never told of the refusal")
	}
}

// LibraryRefused, for a refusal the catalog did not see (library artwork), keeps the same order: the
// Library is dropped before the gate closes.
func TestLibraryRefusedFromOutsideDropsBeforeTheGateCloses(t *testing.T) {
	m := openRig(t)
	m.want(listTarget, 200)
	before := m.cat.libraryEpoch()
	seen := make(chan mediagate.Reading, 1)
	f := func(r mediagate.Reading) {
		if r.Reason == mediagate.ReasonRefused {
			if m.cat.libraryEpoch() == before {
				t.Errorf("the gate closed with the Library still at epoch %d: not yet dropped", before)
			}
			seen <- r
		}
	}
	m.changed.Store(&f)
	m.cat.LibraryRefused()
	select {
	case <-seen:
	default:
		t.Fatal("LibraryRefused did not close the gate")
	}
}

// Everyone waiting for a refused call learns of it, not only the request that made it.
func TestLibraryRefusalReachesEveryWaiter(t *testing.T) {
	m := openRig(t)
	hold := make(chan struct{})
	m.media.edit(func() { m.media.hold, m.media.recent, m.media.probe = hold, 403, 401 })
	one, two := m.askAsync(context.Background(), listTarget), m.askAsync(context.Background(), listTarget)
	user, _ := views.ParseLibraryUser(userA)
	key := func() string {
		return (&request{c: m.cat, user: userA}).cacheKey(partLibraryRecent, user.RecentSpec().Name)
	}
	waitFor(t, "both to wait", func() bool { n, _ := m.cat.parts[partLibraryRecent].cache.Inflight(key()); return n == 2 })
	close(hold)
	m.check(<-one, 403)
	m.check(<-two, 403)
	if n := m.media.count("DateCreated"); n != 1 {
		t.Fatalf("%d calls", n)
	}
}

// A key put in the file after the round is never sent: the gate closes first.
func TestLibraryNeverSendsAnUncheckedKey(t *testing.T) {
	for _, target := range []string{listTarget, itemTarget} {
		m := openRig(t)
		m.key.Store(otherMediaKey) // fakeMedia fails the test if a read carries this one
		m.want(target, 503)
		if n := m.media.count(""); n != 0 {
			t.Errorf("%s: %d calls", target, n)
		}
	}
}

func TestLibraryDetailLimit(t *testing.T) {
	m := openRig(t)
	for range 24 {
		m.want(itemTarget, 200)
	}
	m.want(itemTarget, 429)
	if n := m.media.count(movieID); n != 24 {
		t.Fatalf("%d calls", n)
	}
	m.want(listTarget, 200) // the list does not draw on it
	if !m.cat.titleLim.bucket.Take() || !m.cat.searchLim.bucket.Take() {
		t.Fatal("the detail drew on another bucket")
	}
	m.clk.Advance(time.Second)
	for range 6 {
		m.want(itemTarget, 200)
	}
	m.want(itemTarget, 429)

	m.clk.Advance(10 * time.Second)
	hold := make(chan struct{})
	m.media.edit(func() { m.media.hold, m.media.starts = hold, make(chan string, 12) })
	var held []<-chan Answer
	for range 12 {
		held = append(held, m.askAsync(context.Background(), itemTarget))
		<-m.media.starts
	}
	m.want(itemTarget, 429) // a thirteenth in flight
	close(hold)
	for _, a := range held {
		m.check(<-a, 200)
	}
}

// Each partition reads with the one client the table names. Both fakes fail the test on the other's
// key; this also counts where each call went.
func TestEachPartitionUsesItsOneClient(t *testing.T) {
	library := map[part]bool{partLibraryRecent: true, partLibraryContinue: true, partLibraryItem: true}
	for p := part(0); p < partCount; p++ {
		m := openRig(t)
		path := "/Items?UserId=" + userA + "&p=1"
		m.up.json(path, map[string]any{})
		q := m.cat.newRequest(context.Background(), route.KindLibrary)
		q.user = userA
		got := q.loader(p, plain)([]views.Spec{{Name: "x", Path: path, Parse: func(any) any { return "ok" }}})
		wantMedia, wantHoly := 0, 1
		if library[p] {
			wantMedia, wantHoly = 1, 0
		}
		if media, holy := m.media.count(""), m.up.total(); media != wantMedia || holy != wantHoly || got["x"].Value != "ok" {
			t.Errorf("%s: %d media and %d HolyArrs calls, value %v", partitions[p].name, media, holy, got["x"].Value)
		}
		if (partitions[p].origin == mediaServer) != library[p] {
			t.Errorf("%s: origin %d", partitions[p].name, partitions[p].origin)
		}
		if up := m.cat.parts[p].up; (up == m.cfg.Upstream) == library[p] || up == m.cfg.Media.Client {
			t.Errorf("%s: wrong client", partitions[p].name)
		}
	}
	if m := openRig(t); m.cat.cfg.Media != nil {
		t.Error("the Catalog keeps the media client as it was given, outside the table")
	}
}

// The whole catalog, every view that loads parts by a route of its own included.
func TestOnlyTheLibraryReadsTheMediaServer(t *testing.T) {
	m := openRig(t)
	for _, target := range []string{"/tv/v1/home", "/tv/v2/home?type=all", "/tv/v2/home/rows?type=all&page=1",
		"/tv/v2/browse?type=movies&cat=x", "/tv/v2/browse/section?type=movies&section=genres", "/tv/v2/new?type=all",
		"/tv/v2/new/rows?type=all&page=1", "/tv/v2/downloads?type=all", "/tv/v2/search?type=all&q=abc",
		"/tv/v2/search?type=people", "/tv/v2/title/movie:1", "/tv/v2/title/show:1/season/1"} {
		before := m.up.total()
		m.ask(target)
		if m.up.total() == before {
			t.Errorf("%s made no HolyArrs call: it shows nothing here", target)
		}
	}
	m.cat.newRequest(context.Background(), route.KindDownloads).downloadTitles([]int64{1})
	for p := part(0); p < partCount; p++ {
		m.cat.parts[p].cache.Wait()
	}
	if n := m.media.count(""); n != 0 {
		t.Fatalf("%d media calls", n)
	}
	before := m.up.total()
	m.want(listTarget, 200)
	m.want(itemTarget, 200)
	if n := m.up.total() - before; n != 0 {
		t.Fatalf("the Library made %d HolyArrs calls", n)
	}
}

func TestNewRefusesAnUnclearClient(t *testing.T) {
	m := newMediaRig(t)
	for name, media := range map[string]*MediaServer{"no client": {Gate: m.gate}, "no gate": {Client: m.cfg.Media.Client}} {
		cfg := m.cfg
		cfg.Media = media
		if _, err := New(cfg); !errors.Is(err, ErrConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A partition added without saying which client is its own.
	was := partitions[partHome]
	defer func() { partitions[partHome] = was }()
	partitions[partHome].origin = noOrigin
	if _, err := New(m.cfg); !errors.Is(err, ErrConfig) {
		t.Errorf("no origin: %v", err)
	}
}

func TestNamesUser(t *testing.T) {
	user, err := views.ParseLibraryUser(userA)
	if err != nil {
		t.Fatal(err)
	}
	item, err := user.ItemSpec(movieID)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{user.RecentSpec().Path, user.ContinueSpec().Path, item.Path} {
		if !namesUser(path, userA) {
			t.Errorf("refused the view's own %q", path)
		}
		if namesUser(path, userB) || namesUser(path, "") {
			t.Errorf("%q passed for another user", path)
		}
	}
	for _, path := range []string{
		"", "/Items", "/Items?", "/Items?Recursive=true", "/Items?UserId=", "/Items?UserId=" + userB,
		"/Items?userId=" + userA, "/Items/" + movieID + "?UserId=" + userA, // the other route's spelling
		"/Items?UserId=" + userA + "&UserId=" + userB, "/Items?UserId=" + userA + "&userid=" + userB,
		"/Items?UserId=" + userA + "&UserId=" + userA,
		"/Items?Filters=UserId=" + userA, "/Items?X=%26UserId=" + userA, "/Items?UserId=" + userA + ";x",
		"/Items/?UserId=" + userA, "/Items/" + movieID + "/x?userId=" + userA, "/Items/" + userA,
		"/Users/" + userA + "/Items", "/Users?UserId=" + userA,
	} {
		if namesUser(path, userA) {
			t.Errorf("%q passed", path)
		}
	}
}

// The check just before sending asks the gate again: the path must name the user it is open for now.
func TestMaySendAsksTheGateAgain(t *testing.T) {
	m := openRig(t)
	path := "/Items?UserId=" + userA
	if err := m.cat.library.maySend(path, userA); err != nil {
		t.Fatal(err)
	}
	if err := m.cat.library.maySend(path, userB); !errors.Is(err, errUnscoped) {
		t.Errorf("another user's path: %v", err)
	}
	for name, change := range map[string]func(){
		"another user": func() { m.media.user = userB },
		"closed":       func() { m.media.probe = 401 },
	} {
		m.media.edit(change)
		m.reprobe()
		var ue *upstream.Error
		if err := m.cat.library.maySend(path, userA); !errors.As(err, &ue) || ue.Kind != upstream.KindUnavailable {
			t.Errorf("%s: %v", name, err)
		}
		m.media.edit(func() { m.media.user, m.media.probe = userA, 0 })
	}
}

// unscopedUser is what the U3 review built: it satisfies views.LibraryUser from another package and
// makes an unscoped path.
type unscopedUser struct{ views.LibraryUser }

func (u unscopedUser) RecentSpec() views.Spec {
	s := u.LibraryUser.RecentSpec()
	s.Path = strings.Replace(s.Path, "UserId="+userA+"&", "", 1)
	return s
}

func TestAnUnscopedPathIsNeverSent(t *testing.T) {
	m := openRig(t)
	user, _ := views.ParseLibraryUser(userA)
	q := m.cat.newRequest(context.Background(), route.KindLibrary)
	q.user = userA
	_, body, err := views.Library(unscopedUser{user}, q.libraryLoader(user.ContinueSpec().Name))
	if a := m.cat.finish(q, contract.Library, body, err); a.Status != 500 || !m.log.has("ERROR internal error: unscoped") {
		t.Fatalf("status %d, logs %q", a.Status, m.log.all())
	}
	if n := m.media.count("DateCreated"); n != 0 {
		t.Fatalf("%d unscoped calls", n)
	}
}

func TestLibraryLogsNothingPrivate(t *testing.T) {
	m := openRig(t)
	m.want(listTarget, 200)
	m.media.edit(func() { m.media.recent, m.media.resume, m.media.item = 500, 500, 500 })
	m.clk.Advance(2 * time.Minute)
	m.want(listTarget, 200)
	m.want(itemTarget, 503)
	m.media.edit(func() { m.media.item, m.media.probe = 401, 401 })
	m.want(itemTarget, 403)
	lines := strings.Join(m.log.all(), "\n") + fmt.Sprintf("%v %+v %#v", *m.cfg.Media, *m.cfg.Media, *m.cfg.Media)
	if !strings.Contains(lines, "upstream library item ") {
		t.Fatalf("logs %q", lines)
	}
	for _, private := range []string{userA, movieID, mediaKey, "media.test", "Film"} {
		if strings.Contains(lines, private) {
			t.Errorf("logs hold %q: %s", private, lines)
		}
	}
}
