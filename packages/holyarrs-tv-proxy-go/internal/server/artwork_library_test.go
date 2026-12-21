package server

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/mediagate"
	"holyarrs-tv-proxy-go/internal/upstream"
)

// artMedia is libraryMedia that also serves images: every /Items/{id}/Images/ call answers status
// (200 if 0) with body as image/jpeg. If stall is set, a 200's body sends nothing until it is closed.
type artMedia struct {
	*libraryMedia
	status atomic.Int64
	body   []byte
	stall  chan struct{}
	reads  atomic.Int64 // image bodies whose reading has begun

	mu   sync.Mutex
	seen []string // request URIs of the image calls
}

func (a *artMedia) RoundTrip(req *http.Request) (*http.Response, error) {
	if !strings.Contains(req.URL.Path, "/Images/") {
		return a.libraryMedia.RoundTrip(req)
	}
	a.calls.Add(1)
	if !strings.Contains(req.Header.Get("Authorization"), testMediaKey) || req.Header.Get("X-Api-Key") != "" {
		a.t.Errorf("image call without exactly the media key: %q", req.URL.RequestURI())
	}
	a.mu.Lock()
	a.seen = append(a.seen, req.URL.RequestURI())
	a.mu.Unlock()
	status := 200
	if s := a.status.Load(); s != 0 {
		status = int(s)
	}
	var body io.Reader = bytes.NewReader(a.body)
	if status == 200 && a.stall != nil {
		body = &stalled{a: a, r: body}
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"image/jpeg"}},
		Body: io.NopCloser(body), ContentLength: int64(len(a.body)), Request: req}, nil
}

// stalled counts its first read, then waits for its stall to close.
type stalled struct {
	a     *artMedia
	r     io.Reader
	begun bool
}

func (s *stalled) Read(p []byte) (int, error) {
	if !s.begun {
		s.begun = true
		s.a.reads.Add(1)
		<-s.a.stall
	}
	return s.r.Read(p)
}

func (a *artMedia) images() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.seen...)
}

// newArtRig is newLibraryRig with an image-serving media server, on l if it is not nil.
func newArtRig(t testing.TB, l net.Listener, body []byte, edit ...func(*Config)) (*rig, *artMedia) {
	t.Helper()
	a := &artMedia{libraryMedia: &libraryMedia{t: t, reading: make(chan mediagate.State, 16)}, body: body}
	cfgs := append([]func(*Config){func(c *Config) {
		key := func() string { return testMediaKey }
		client, err := upstream.New(upstream.Config{BaseURL: "http://media.test", Credential: upstream.MediaServer,
			Key: key, ShareImages: c.Upstream, Transport: a})
		if err != nil {
			t.Fatal(err)
		}
		a.gate = mediagate.New(client, key, func(r mediagate.Reading) { a.reading <- r.State })
		c.MediaServer = &MediaServer{Client: client, Gate: a.gate}
	}}, edit...)
	if l != nil {
		return newRigOn(t, l, cfgs...), a
	}
	return newRig(t, cfgs...), a
}

const artTag = "a1B2_c-3"

// No call before the gate opens; then each size is its own image of the item, by the tag; a refusal
// closes the gate, and a closed gate answers without a call.
func TestLibraryArtworkAsksTheGateFirst(t *testing.T) {
	r, media := newArtRig(t, nil, []byte("JPEGDATA"))
	poster, backdrop := "/img/l/w342/"+libraryID+"/"+artTag, "/img/l/w1280/"+libraryID+"/"+artTag
	for _, target := range []string{poster, backdrop} {
		wantError(t, r.get(target), 503, libraryErr)
	}
	if n := media.calls.Load(); n != 0 {
		t.Fatalf("%d calls before the first round", n)
	}
	media.open(t)
	for _, target := range []string{poster, backdrop} {
		got := r.get(target, "Origin: null")
		if got.status != 200 || string(got.body) != "JPEGDATA" || got.header.Get("Content-Type") != "image/jpeg" {
			t.Fatalf("%s: %d %v %q", target, got.status, got.header, got.body)
		}
		artNoLeak(t, target, got)
	}
	want := []string{
		"/Items/" + libraryID + "/Images/Primary?tag=" + artTag + "&maxWidth=342",
		"/Items/" + libraryID + "/Images/Backdrop/0?tag=" + artTag + "&maxWidth=1280",
	}
	if got := media.images(); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("image calls %q, want %q", got, want)
	}

	media.status.Store(403)
	media.refuse.Store(true) // the round the refusal queues finds the key refused too
	got := r.get(poster)
	wantError(t, got, 403, libraryErr)
	artNoLeak(t, "403", got)
	if s := media.gate.Current().State; s == mediagate.Open {
		t.Fatal("a refused image left the gate open")
	}
	before := media.calls.Load()
	wantError(t, r.get(backdrop), 404, libraryErr)
	if n := media.calls.Load() - before; n != 0 {
		t.Errorf("%d calls through a closed gate", n)
	}
	if n := r.up.total(); n != 0 {
		t.Errorf("%d HolyArrs calls", n)
	}
	checkLogs(t, r.log.all(), testMediaKey, libraryUserID, libraryID, artTag, "media.test")
}

// Only the two contracted sizes, and only an id and tag of their shape, reach the media server.
func TestLibraryArtworkShapes(t *testing.T) {
	r, media := newArtRig(t, nil, []byte("JPEGDATA"))
	media.open(t)
	before := media.calls.Load()
	for _, target := range []string{
		"/img/l/w500/" + libraryID + "/" + artTag,
		"/img/l/original/" + libraryID + "/" + artTag,
		"/img/l/w342/" + strings.ToUpper(libraryID) + "/" + artTag,
		"/img/l/w342/" + libraryID + "/" + strings.Repeat("a", 65),
		"/img/l/w342/" + libraryID + "/a.b",
		"/img/l/w342/" + libraryID + "/" + artTag + "/",
	} {
		wantError(t, r.get(target), 404, general)
	}
	// A query is a bad request, as on every artwork path.
	wantError(t, r.get("/img/l/w342/"+libraryID+"/"+artTag+"?maxWidth=9999"), 400, general)
	if n := media.calls.Load() - before; n != 0 {
		t.Errorf("%d media calls for refused shapes", n)
	}
}

// Upstream failures answer as the other artwork routes do, and only a refusal closes the gate.
func TestLibraryArtworkUpstreamFailures(t *testing.T) {
	r, media := newArtRig(t, nil, []byte("JPEGDATA"))
	media.open(t)
	target := "/img/l/w342/" + libraryID + "/" + artTag
	for status, want := range map[int64]int{404: 404, 400: 503, 429: 503, 500: 503, 502: 503} {
		media.status.Store(status)
		got := r.get(target)
		wantError(t, got, want, libraryErr)
		artNoLeak(t, target, got)
		if s := media.gate.Current().State; s != mediagate.Open {
			t.Fatalf("upstream %d closed the gate: %v", status, s)
		}
	}
	checkLogs(t, r.log.all(), testMediaKey, libraryUserID, libraryID, artTag, "media.test")
}

// artNoLeak fails if the answer names the media server or its key.
func artNoLeak(t testing.TB, what string, got *resp) {
	t.Helper()
	all := string(got.body)
	for k, vs := range got.header {
		all += k + ":" + strings.Join(vs, ",")
	}
	for _, bad := range []string{"media.test", testMediaKey, "/Items/", "Images", "MediaBrowser", "tag="} {
		if strings.Contains(all, bad) {
			t.Errorf("%s: answer holds %q", what, bad)
		}
	}
}

// The media client draws on HolyArrs' image budget: library images that hold it make a HolyArrs
// image wait, and it is served as soon as they give it back.
func TestLibraryArtworkSharesTheImageBudget(t *testing.T) {
	tl, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r, media := newArtRig(t, distinctSources{tl}, bytes.Repeat([]byte("J"), loadImage))
	media.stall = make(chan struct{})
	media.open(t)
	r.up.set("/api/v1/artwork/big.jpg", answer{status: 200, body: strings.Repeat("J", loadImage), ctype: "image/jpeg"})
	const held = int(upstream.DefaultImageBudget / loadImage) // the budget holds this many capped images
	var wg sync.WaitGroup
	for range held {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := r.get("/img/l/w1280/" + libraryID + "/" + artTag); got.status != 200 || len(got.body) != loadImage {
				t.Errorf("library image: %d (%d bytes)", got.status, len(got.body))
			}
		}()
	}
	deadline := time.Now().Add(5 * time.Second)
	for media.reads.Load() < int64(held) {
		if time.Now().After(deadline) {
			close(media.stall)
			t.Fatalf("%d of %d library images admitted", media.reads.Load(), held)
		}
		time.Sleep(5 * time.Millisecond)
	}
	done := make(chan *resp, 1)
	go func() { done <- r.get("/img/c/big.jpg") }()
	select {
	case got := <-done:
		close(media.stall)
		wg.Wait()
		t.Fatalf("a HolyArrs image was served (%d) while library images held the budget", got.status)
	case <-time.After(400 * time.Millisecond):
	}
	close(media.stall)
	select {
	case got := <-done:
		if got.status != 200 || len(got.body) != loadImage {
			t.Errorf("HolyArrs image: %d (%d bytes)", got.status, len(got.body))
		}
	case <-time.After(3 * time.Second):
		t.Error("the HolyArrs image still waits after the library images were released")
	}
	wg.Wait()
}

// The load probe with half its clients on library artwork: one shared budget bounds both.
func TestLibraryArtworkLoadHeapIsBounded(t *testing.T) {
	if testing.Short() {
		t.Skip("load probe")
	}
	tl, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r, media := newArtRig(t, distinctSources{tl}, bytes.Repeat([]byte("J"), loadImage),
		func(c *Config) { c.Timeouts.ReplyWrite = 30 * time.Second })
	media.open(t)
	r.up.set("/api/v1/artwork/big.jpg", answer{status: 200, body: strings.Repeat("J", loadImage), ctype: "image/jpeg"})
	probeArtworkHeap(t, r, func(i int) string {
		if i%2 == 0 {
			return "/img/l/w1280/" + libraryID + "/" + artTag
		}
		return "/img/c/big.jpg"
	})
}

// A refused image drops the Library before the gate closes, as a refused list does: once the round
// the refusal queues opens the gate again for the same user, a list is read anew, never answered from
// what was read before the refusal.
func TestLibraryArtworkRefusalDropsTheLibrary(t *testing.T) {
	r, media := newArtRig(t, nil, []byte("JPEGDATA"))
	media.open(t)
	list := "/tv/v2/library?type=movies"
	if got := r.get(list); got.status != 200 || !strings.Contains(string(got.body), `"title":"Film"`) {
		t.Fatalf("seed: %d %s", got.status, got.body)
	}
	seeded := media.lists.Load()
	if got := r.get(list); got.status != 200 || media.lists.Load() != seeded {
		t.Fatalf("the seeded lists are not cached: %d, %d list calls since", got.status, media.lists.Load()-seeded)
	}

	renamed := "Renamed"
	media.title.Store(&renamed)
	media.status.Store(403) // images only: the round the refusal queues finds the key good
	wantError(t, r.get("/img/l/w342/"+libraryID+"/"+artTag), 403, libraryErr)
	deadline := time.After(5 * time.Second)
	for reopened := false; !reopened; {
		select {
		case s := <-media.reading:
			reopened = s == mediagate.Open
		case <-deadline:
			t.Fatal("the gate never opened again after the refusal")
		}
	}
	if u := media.gate.Current(); u.State != mediagate.Open || u.UserID != libraryUserID {
		t.Fatalf("reopened as %v", u.State)
	}

	got := r.get(list)
	if got.status != 200 || strings.Contains(string(got.body), `"title":"Film"`) ||
		!strings.Contains(string(got.body), `"title":"Renamed"`) || media.lists.Load() == seeded {
		t.Fatalf("after the refusal the list answered what was read before it: %d %s", got.status, got.body)
	}
}
