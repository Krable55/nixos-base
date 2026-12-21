package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/mediagate"
	"holyarrs-tv-proxy-go/internal/upstream"
)

const libraryUserID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa1"

var libraryErr = map[int]string{
	403: errorBody("not_allowed", "The media server refused the request.", false),
	404: errorBody("not_found", "Not found.", false),
	503: errorBody("upstream_unavailable", "The library is temporarily unavailable.", true),
}

// libraryMedia is a media server with one user and one movie, and the gate in front of it.
type libraryMedia struct {
	t       testing.TB
	gate    *mediagate.Gate
	calls   atomic.Int64
	refuse  atomic.Bool
	title   atomic.Pointer[string] // the movie's name if set, else Film
	lists   atomic.Int64           // list calls: /Items
	reading chan mediagate.State
}

func (f *libraryMedia) RoundTrip(req *http.Request) (*http.Response, error) {
	f.calls.Add(1)
	if !strings.Contains(req.Header.Get("Authorization"), testMediaKey) || req.Header.Get("X-Api-Key") != "" {
		f.t.Errorf("media call without exactly the media key: %q", req.URL.RequestURI())
	}
	title := "Film"
	if p := f.title.Load(); p != nil {
		title = *p
	}
	if req.URL.Path == "/Items" {
		f.lists.Add(1)
	}
	movie := `{"Type":"Movie","Id":"` + libraryID + `","Name":"` + title + `","UserData":{"PlaybackPositionTicks":7}}`
	status, body := 200, `{"Items":[`+movie+`],"TotalRecordCount":1}`
	switch req.URL.Path {
	case "/System/Info":
		body = "{}"
	case "/Users/Me":
		status = 400
	case "/Users":
		body = `[{"Id":"` + libraryUserID + `","Policy":{"IsDisabled":false}}]`
	case "/Items/" + libraryID:
		body = movie
	}
	if f.refuse.Load() {
		status = 403
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)), Request: req}, nil
}

// open makes the gate's first round and waits for it to open.
func (f *libraryMedia) open(t testing.TB) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.gate.Run(ctx, func(time.Duration) <-chan time.Time { return nil })
	}()
	t.Cleanup(func() { cancel(); <-done })
	select {
	case s := <-f.reading:
		if s != mediagate.Open {
			t.Fatalf("the gate is %v", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no round ended")
	}
}

func newLibraryRig(t testing.TB) (*rig, *libraryMedia) {
	t.Helper()
	f := &libraryMedia{t: t, reading: make(chan mediagate.State, 16)}
	r := newRig(t, func(c *Config) {
		key := func() string { return testMediaKey }
		client, err := upstream.New(upstream.Config{BaseURL: "http://media.test", Credential: upstream.MediaServer,
			Key: key, ShareImages: c.Upstream, Transport: f})
		if err != nil {
			t.Fatal(err)
		}
		f.gate = mediagate.New(client, key, func(r mediagate.Reading) { f.reading <- r.State })
		c.MediaServer = &MediaServer{Client: client, Gate: f.gate}
	})
	return r, f
}

// The gate's readings and a refusal as the TV sees them, headers included.
func TestLibraryOverHTTP(t *testing.T) {
	list, item := "/tv/v2/library?type=movies", "/tv/v2/library/item/"+libraryID
	const names = jsonNames + " Cache-Control Access-Control-Allow-Origin Vary"
	r, media := newLibraryRig(t)
	for _, target := range []string{list, item} {
		got := r.get(target, "Origin: null")
		wantError(t, got, 503, libraryErr)
		wantNames(t, target, got, names)
	}
	if n := media.calls.Load(); n != 0 {
		t.Fatalf("%d calls before the first round", n)
	}
	media.open(t)
	for _, target := range []string{list, item} {
		got := r.get(target, "Origin: null")
		var v map[string]any
		if err := json.Unmarshal(got.body, &v); err != nil || got.status != 200 || v["schema_version"] != float64(2) ||
			!strings.Contains(string(got.body), `"title":"Film"`) || got.header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: %d %v %s", target, got.status, got.header, got.body)
		}
		wantNames(t, target, got, names)
	}
	media.refuse.Store(true)
	got := r.get(item, "Origin: null")
	wantError(t, got, 403, libraryErr)
	wantNames(t, "403", got, names)
	wantError(t, r.get(item), 404, libraryErr)
	wantError(t, r.get(list), 404, libraryErr)
	if n := r.up.total(); n != 0 {
		t.Errorf("%d HolyArrs calls", n)
	}
	checkLogs(t, r.log.all(), testMediaKey, libraryUserID, libraryID, "Film", "media.test")
}

func TestNewRefusesAnIncompleteMediaServer(t *testing.T) {
	r, _ := newLibraryRig(t)
	for name, m := range map[string]*MediaServer{"no client": {Gate: r.cfg.MediaServer.Gate}, "no gate": {Client: r.cfg.MediaServer.Client}} {
		cfg := r.cfg
		cfg.MediaServer = m
		if s, err := New(cfg); !errors.Is(err, ErrConfig) || s != nil {
			t.Errorf("%s: %v, %v", name, s, err)
		}
	}
}
