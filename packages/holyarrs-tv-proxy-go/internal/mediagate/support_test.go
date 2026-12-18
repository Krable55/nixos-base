package mediagate

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/upstream"
)

// Every value here is made up.
const (
	testKey   = "0123456789abcdef0123456789abcdef"
	otherKey  = "fedcba9876543210fedcba9876543210"
	testUser  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa1"
	otherUser = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb2"
	testName  = "Synthetic Person"

	meAnswer = `{"error":"bad request: no user for token"}`
)

// user is one /Users entry with the private fields a real one has.
func user(id string, disabled bool) string {
	flag := "false"
	if disabled {
		flag = "true"
	}
	return `{"Name":"` + testName + `","Id":"` + id + `","Policy":{"IsAdministrator":true,"IsDisabled":` + flag + `}}`
}

func users(entries ...string) string { return "[" + strings.Join(entries, ",") + "]" }

// reply is one canned answer. hang waits for the caller to give up instead.
type reply struct {
	status int
	body   string
	hang   bool
}

// fakeServer answers as the measured server does: 2082 movies for testUser, 1773 to a query that
// names no user. override replaces the answer of a path. It is the client's transport, so no test but
// the key file's depends on sockets.
type fakeServer struct {
	mu       sync.Mutex
	override map[string]reply
	scoped   string // the count answered for testUser
	unscoped string
	seen     []string // request URIs in order
	auth     []string
	counts   []string // the counts handed out
	before   func(path string)
}

func newServer(t *testing.T) *fakeServer {
	t.Helper()
	return &fakeServer{override: map[string]reply{}, scoped: "2082", unscoped: "1773"}
}

// RoundTrip answers as a network does: the caller may give up while the server is still at work.
func (f *fakeServer) RoundTrip(r *http.Request) (*http.Response, error) {
	done := make(chan *http.Response, 1)
	go func() {
		rec := httptest.NewRecorder()
		f.ServeHTTP(rec, r)
		done <- rec.Result()
	}()
	select {
	case res := <-done:
		return res, nil
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
}

func (f *fakeServer) set(path string, r reply) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.override[path] = r
}

func (f *fakeServer) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.seen...)
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.seen = append(f.seen, r.Method+" "+r.URL.RequestURI())
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	rep, ok := f.override[r.URL.Path]
	before := f.before
	f.mu.Unlock()
	if before != nil {
		before(r.URL.Path)
	}
	if !ok {
		rep = f.healthy(r)
	}
	if rep.hang {
		<-r.Context().Done()
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(rep.status)
	_, _ = io.WriteString(w, rep.body)
}

func (f *fakeServer) healthy(r *http.Request) reply {
	switch r.URL.Path {
	case infoPath:
		return reply{status: 200, body: `{"ServerName":"synthetic"}`}
	case mePath:
		return reply{status: 400, body: meAnswer}
	case usersPath:
		return reply{status: 200, body: users(user(testUser, false))}
	case "/Items":
		f.mu.Lock()
		defer f.mu.Unlock()
		count := f.unscoped
		if named, ok := r.URL.Query()["UserId"]; ok {
			count = "0" // a user with no movies
			if len(named) == 1 && named[0] == testUser {
				count = f.scoped
			}
		}
		f.counts = append(f.counts, count)
		return reply{status: 200, body: `{"Items":[],"TotalRecordCount":` + count + `,"StartIndex":0}`}
	}
	return reply{status: 404}
}

func newClient(t *testing.T, rt http.RoundTripper, key func() string, timeout time.Duration) *upstream.Client {
	t.Helper()
	tv, err := upstream.New(upstream.Config{BaseURL: "http://holyarrs.test:8080", Key: func() string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	c, err := upstream.New(upstream.Config{BaseURL: "http://media.test:8096", Key: key, Credential: upstream.MediaServer,
		ShareImages: tv, Timeout: timeout, Transport: rt})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func fixedKey() string { return testKey }

// opened is the reading of a healthy round that checked key.
func opened(key string) Reading {
	return Reading{State: Open, Reason: ReasonOK, UserID: testUser, key: identify(key)}
}

// keyFile is a key file a test may swap at any time.
type keyFile struct{ atomic.Value }

func newKeyFile(key string) *keyFile {
	f := &keyFile{}
	f.Store(key)
	return f
}

func (f *keyFile) read() string { return f.Load().(string) }

// newGate is a Gate on f, with its changes.
func newGate(t *testing.T, f *fakeServer) (*Gate, *changes) {
	t.Helper()
	c := &changes{ch: make(chan Reading, 64)}
	return New(newClient(t, f, fixedKey, 5*time.Second), fixedKey, c.note), c
}

// once is the reading one round leaves.
func once(g *Gate) Reading {
	g.round(context.Background())
	return g.Current()
}

type changes struct{ ch chan Reading }

func (c *changes) note(r Reading) { c.ch <- r }

func (c *changes) next(t *testing.T, want Reason) Reading {
	t.Helper()
	select {
	case r := <-c.ch:
		if r.Reason != want {
			t.Fatalf("reading changed to %v, want %s", r, want)
		}
		return r
	case <-time.After(10 * time.Second):
		t.Fatalf("no change to %s", want)
	}
	return Reading{}
}

// clock is a tick whose waits end only when the test says so.
type clock struct {
	waits chan time.Duration
	fire  chan time.Time
}

func newClock() *clock {
	return &clock{waits: make(chan time.Duration, 64), fire: make(chan time.Time)}
}

func (c *clock) tick(d time.Duration) <-chan time.Time {
	c.waits <- d
	return c.fire
}

func (c *clock) wait(t *testing.T) time.Duration {
	t.Helper()
	select {
	case d := <-c.waits:
		return d
	case <-time.After(10 * time.Second):
		t.Fatal("Run started no wait")
	}
	return 0
}

// run starts g.Run on c; stop cancels it and waits for it to return.
func run(t *testing.T, g *Gate, c *clock) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); g.Run(ctx, c.tick) }()
	stop = func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("Run did not return after cancel")
		}
	}
	t.Cleanup(stop)
	return stop
}
