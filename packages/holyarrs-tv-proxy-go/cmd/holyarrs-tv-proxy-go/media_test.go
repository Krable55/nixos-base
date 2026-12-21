package main

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/capability"
	"holyarrs-tv-proxy-go/internal/mediagate"
	"holyarrs-tv-proxy-go/internal/upstream"
)

// The media server (library.v2) is configured by HOLYARRS_TV_MEDIA_UPSTREAM, never by argv, and
// its key is $CREDENTIALS_DIRECTORY/media-api-key. Its probe never delays the listener, a bad
// setting turns only the Library off, and the gate's loop ends with the process.

const (
	testMediaKey  = "0123456789abcdef0123456789abcdef"
	testMediaUser = "4f1c2b9a8e7d6c5b4a3f2e1d0c9b8a7f"
	testMediaName = "Arthur-Secret-Name"
)

// mediaLine is every log line the media wiring may write.
var mediaLine = regexp.MustCompile(`^INFO media (open|off [a-z_]+|down [a-z_]+)$`)

var mediaReasons = []mediagate.Reason{
	mediagate.ReasonNotConfigured, mediagate.ReasonNoKey, mediagate.ReasonKeyRefused, mediagate.ReasonUserToken,
	mediagate.ReasonNoUser, mediagate.ReasonManyUsers, mediagate.ReasonNoMovies, mediagate.ReasonRefused,
	mediagate.ReasonNotProbed, mediagate.ReasonTimeout, mediagate.ReasonUnavailable, mediagate.ReasonStatus,
	mediagate.ReasonMalformed, mediagate.ReasonKeyChanged, mediagate.ReasonCanceled,
}

// fakeMedia is a media-server stand-in that passes a probe round. It records the credential
// headers of every request; hold, if set, keeps every answer back until the request ends.
type fakeMedia struct {
	mu      sync.Mutex
	auth    []string
	apiKeys []string
	hold    bool
	status  int // if set, every answer is this bare status (a refusal)
	addr    string
}

func startFakeMedia(t *testing.T, m *fakeMedia) *fakeMedia {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	m.addr = l.Addr().String()
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.auth = append(m.auth, r.Header.Get("Authorization"))
		m.apiKeys = append(m.apiKeys, r.Header.Get("X-Api-Key"))
		hold, status := m.hold, m.status
		m.mu.Unlock()
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		if hold {
			<-r.Context().Done()
			return
		}
		serveImageOr(w, r, func() {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/System/Info":
				_, _ = w.Write([]byte(`{"ServerName":"x"}`))
			case "/Users/Me":
				w.WriteHeader(http.StatusBadRequest)
			case "/Users":
				_, _ = w.Write([]byte(`[{"Name":"` + testMediaName + `","Id":"` + testMediaUser + `","Policy":{"IsDisabled":false}}]`))
			case "/Items":
				_, _ = w.Write([]byte(`{"Items":[],"TotalRecordCount":7}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return m
}

func (m *fakeMedia) requests() (auth, apiKeys []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.auth), slices.Clone(m.apiKeys)
}

// serveImageOr answers /img/* with one capped JPEG, anything else with other.
func serveImageOr(w http.ResponseWriter, r *http.Request, other func()) {
	if !strings.HasPrefix(r.URL.Path, "/img/") {
		other()
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Length", strconv.Itoa(upstream.ImageCap))
	_, _ = w.Write(bytes.Repeat([]byte{0xff}, upstream.ImageCap))
}

// closedAddr is a loopback address nothing listens on.
func closedAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

func writeMediaKey(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "media-api-key"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// mediaEnv holds the HolyArrs key, mediaKey in media-api-key unless it is "", and the setting.
func mediaEnv(t *testing.T, setting, mediaKey string, extra map[string]string) (*envRecorder, string) {
	t.Helper()
	dir := t.TempDir()
	writeKey(t, dir, testKey)
	if mediaKey != "" {
		writeMediaKey(t, dir, mediaKey)
	}
	vars := map[string]string{"CREDENTIALS_DIRECTORY": dir, mediaSetting: setting}
	for k, v := range extra {
		vars[k] = v
	}
	return newEnv(vars), dir
}

// waitLine waits for the exact stderr line.
func waitLine(t *testing.T, p *proc, line string) {
	t.Helper()
	waitFor(t, "line "+line, func() bool { return slices.Contains(strings.Split(p.stderr.String(), "\n"), line) })
}

// assertMediaLog fails on any media line that is not fixed words, and on any secret in the output.
func assertMediaLog(t *testing.T, p *proc, secrets ...string) {
	t.Helper()
	out := p.stderr.String() + p.stdout.String()
	for _, line := range strings.Split(strings.TrimSuffix(p.stderr.String(), "\n"), "\n") {
		if !strings.Contains(line, "media") {
			continue
		}
		m := mediaLine.FindStringSubmatch(line)
		if m == nil {
			t.Errorf("media line %q is not fixed words", line)
			continue
		}
		if reason, ok := strings.CutPrefix(m[1], "off "); ok && !slices.Contains(mediaReasons, mediagate.Reason(reason)) {
			t.Errorf("media line %q has an unknown reason", line)
		}
		if reason, ok := strings.CutPrefix(m[1], "down "); ok && !slices.Contains(mediaReasons, mediagate.Reason(reason)) {
			t.Errorf("media line %q has an unknown reason", line)
		}
	}
	for _, bad := range append([]string{testKey, testMediaKey, testMediaUser, testMediaName, "hak_", "http://", "MediaBrowser"}, secrets...) {
		if bad != "" && strings.Contains(out, bad) {
			t.Errorf("output carries %q: %q", bad, out)
		}
	}
}

// holyArrsWorks: the proxy is ready and a TV read reaches HolyArrs with the HolyArrs key.
func holyArrsWorks(t *testing.T, p *proc, up *fakeUpstream) {
	t.Helper()
	if s, ready := health(t, p); s != "ok" || !ready {
		t.Fatalf("health %q ready=%v", s, ready)
	}
	before := len(up.seen())
	if code, _ := get(t, p.addr(), "127.0.0.1:"+p.port, "/tv/v1/home"); code == 0 {
		t.Fatal("no answer")
	}
	keys := up.seen()
	if len(keys) == before || keys[len(keys)-1] != testKey {
		t.Fatalf("HolyArrs saw keys %q", keys)
	}
}

func TestMediaUnsetIsAbsent(t *testing.T) {
	for name, vars := range map[string]map[string]string{"unset": nil, "empty": {mediaSetting: ""}} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeKey(t, dir, testKey)
			writeMediaKey(t, dir, testMediaKey)
			all := map[string]string{"CREDENTIALS_DIRECTORY": dir}
			for k, v := range vars {
				all[k] = v
			}
			var c captured
			p := startWith(t, startup{newServer: c.newServer}, localArgs(), newEnv(all).lookup)
			if c.get(t).MediaServer != nil {
				t.Fatal("MediaServer configured with no setting")
			}
			if s, _ := health(t, p); s != "ok" {
				t.Fatalf("health %q", s)
			}
			p.sig <- syscall.SIGTERM
			if code := p.wait(t, 5*time.Second); code != 0 {
				t.Fatalf("exit %d", code)
			}
			want := "INFO writes off\nINFO listening on 127.0.0.1:" + p.port + "\nINFO shutting down\n"
			if got := p.stderr.String(); got != want {
				t.Fatalf("stderr %q, want %q", got, want)
			}
		})
	}
}

// The listener opens at once while the media server cannot be reached, and HolyArrs reads work.
func TestMediaListensWhileUnreachable(t *testing.T) {
	up := startUpstream(t, 0)
	env, _ := mediaEnv(t, "http://"+closedAddr(t), testMediaKey, nil)
	var c captured
	args := []string{"--upstream", "http://" + up.addr, "--listen", "127.0.0.1", "--port", "0"}
	p := startWith(t, startup{newServer: c.newServer}, args, env.lookup)
	if c.get(t).MediaServer == nil {
		t.Fatal("MediaServer not configured")
	}
	if s, ready := health(t, p); s != "ok" || !ready {
		t.Fatalf("health %q ready=%v", s, ready)
	}
	waitLine(t, p, "INFO media down unavailable")
	holyArrsWorks(t, p, up)
	assertMediaLog(t, p, up.addr)
}

// A value the base-URL check refuses turns the Library off with a fixed line and nothing else.
func TestMediaBadURLLeavesHolyArrs(t *testing.T) {
	for _, bad := range []string{"ftp://media.lan", "http://user:pw@media.lan", "media.lan:8096", "http://media.lan/?q=1", "http://media.lan/#f"} {
		t.Run(bad, func(t *testing.T) {
			up := startUpstream(t, 0)
			env, _ := mediaEnv(t, bad, testMediaKey, nil)
			var c captured
			args := []string{"--upstream", "http://" + up.addr, "--listen", "127.0.0.1", "--port", "0"}
			p := startWith(t, startup{newServer: c.newServer}, args, env.lookup)
			if c.get(t).MediaServer != nil {
				t.Fatal("MediaServer configured from a refused URL")
			}
			holyArrsWorks(t, p, up)
			p.sig <- syscall.SIGTERM
			if code := p.wait(t, 5*time.Second); code != 0 {
				t.Fatalf("exit %d", code)
			}
			want := "INFO writes off\nINFO media off not_configured\nINFO listening on 127.0.0.1:" + p.port + "\nINFO shutting down\n"
			if got := p.stderr.String(); got != want {
				t.Fatalf("stderr %q, want %q", got, want)
			}
			assertMediaLog(t, p, "media.lan", "user:pw")
		})
	}
}

// No key file, or a key of the wrong kind in it: the Library is off, nothing is sent to the
// media server, and the HolyArrs routes keep working.
func TestMediaNoKeyLeavesHolyArrs(t *testing.T) {
	for name, content := range map[string]string{"missing": "", "holyarrs key": testKey, "garbage": "not a key"} {
		t.Run(name, func(t *testing.T) {
			up := startUpstream(t, 0)
			m := startFakeMedia(t, &fakeMedia{})
			env, _ := mediaEnv(t, "http://"+m.addr, content, nil)
			var c captured
			args := []string{"--upstream", "http://" + up.addr, "--listen", "127.0.0.1", "--port", "0"}
			p := startWith(t, startup{newServer: c.newServer}, args, env.lookup)
			if c.get(t).MediaServer == nil {
				t.Fatal("MediaServer not configured")
			}
			waitLine(t, p, "INFO media off no_key")
			holyArrsWorks(t, p, up)
			if auth, _ := m.requests(); len(auth) != 0 {
				t.Fatalf("media server got %d requests with no media key", len(auth))
			}
			assertMediaLog(t, p, m.addr)
		})
	}
}

// A healthy media server opens the gate. Each upstream sees only its own credential.
func TestMediaOpensWithIsolatedCredentials(t *testing.T) {
	up := startUpstream(t, 0)
	m := startFakeMedia(t, &fakeMedia{})
	env, dir := mediaEnv(t, "http://"+m.addr, testMediaKey, nil)
	var c captured
	args := []string{"--upstream", "http://" + up.addr, "--listen", "127.0.0.1", "--port", "0"}
	p := startWith(t, startup{newServer: c.newServer}, args, env.lookup)
	waitLine(t, p, "INFO media open")
	ms := c.get(t).MediaServer
	if ms == nil || ms.Gate.Current().State != mediagate.Open || ms.Gate.Current().UserID != testMediaUser {
		t.Fatalf("gate not open for the user: %v", ms)
	}
	holyArrsWorks(t, p, up)
	auth, apiKeys := m.requests()
	if len(auth) < 4 {
		t.Fatalf("media server got %d requests", len(auth))
	}
	for i := range auth {
		if apiKeys[i] != "" || !strings.HasPrefix(auth[i], "MediaBrowser ") || !strings.Contains(auth[i], `Token="`+testMediaKey+`"`) {
			t.Fatalf("media request %d: Authorization %q X-Api-Key %q", i, auth[i], apiKeys[i])
		}
	}
	for _, k := range up.seen() {
		if k != testKey {
			t.Fatalf("HolyArrs saw key %q", k)
		}
	}
	assertMediaLog(t, p, m.addr, up.addr, dir)
}

// Down rounds are retried after 15 s, doubling to 10 min; a healthy round resets the wait.
func TestMediaDownBacksOff(t *testing.T) {
	var mu sync.Mutex
	var waits []time.Duration
	enough := make(chan struct{})
	tick := func(d time.Duration) <-chan time.Time {
		mu.Lock()
		defer mu.Unlock()
		waits = append(waits, d)
		if len(waits) == 9 {
			close(enough)
		}
		if len(waits) >= 9 {
			return nil // never fires: the loop waits here until shutdown
		}
		ch := make(chan time.Time, 1)
		ch <- time.Time{}
		return ch
	}
	env, _ := mediaEnv(t, "http://"+closedAddr(t), testMediaKey, nil)
	p := startWith(t, startup{mediaTick: tick}, localArgs(), env.lookup)
	select {
	case <-enough:
	case <-time.After(10 * time.Second):
		t.Fatal("the media loop never reached nine waits")
	}
	mu.Lock()
	got := slices.Clone(waits)
	mu.Unlock()
	want := []time.Duration{15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute,
		8 * time.Minute, 10 * time.Minute, 10 * time.Minute, 10 * time.Minute}
	if !slices.Equal(got, want) {
		t.Fatalf("waits %v, want %v", got, want)
	}
	assertMediaLog(t, p)
}

// Shutdown ends the loop, cancelling a round in flight, and leaves no goroutine behind.
func TestMediaShutdownStopsLoop(t *testing.T) {
	baseG := runtime.NumGoroutine()
	var mu sync.Mutex
	calls := 0
	func() {
		m := startMediaUnmanaged(t)
		defer m.close()
		env, _ := mediaEnv(t, "http://"+m.fake.addr, testMediaKey, nil)
		tick := func(time.Duration) <-chan time.Time {
			mu.Lock()
			calls++
			mu.Unlock()
			return nil
		}
		p := startWith(t, startup{mediaTick: tick}, localArgs(), env.lookup)
		waitFor(t, "a round in flight", func() bool { a, _ := m.fake.requests(); return len(a) > 0 })
		start := time.Now()
		p.sig <- syscall.SIGTERM
		if code := p.wait(t, 8*time.Second); code != 0 {
			t.Fatalf("exit %d", code)
		}
		if took := time.Since(start); took > 3*time.Second {
			t.Fatalf("shutdown took %v with a round in flight", took)
		}
		assertMediaLog(t, p, m.fake.addr)
	}()
	mu.Lock()
	after := calls
	mu.Unlock()
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	if calls != after {
		t.Fatalf("the loop ticked after shutdown: %d then %d", after, calls)
	}
	mu.Unlock()
	settle(t, baseG)
}

// managedMedia is a holding fakeMedia whose server the test closes itself, so that settle can
// count goroutines before t.Cleanup runs.
type managedMedia struct {
	fake *fakeMedia
	srv  *http.Server
}

func startMediaUnmanaged(t *testing.T) *managedMedia {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeMedia{hold: true, addr: l.Addr().String()}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		f.apiKeys = append(f.apiKeys, r.Header.Get("X-Api-Key"))
		f.mu.Unlock()
		<-r.Context().Done()
	})}
	go func() { _ = srv.Serve(l) }()
	return &managedMedia{fake: f, srv: srv}
}

func (m *managedMedia) close() { _ = m.srv.Close() }

// imageUpstream answers /img/* with a capped JPEG and everything else {"items":[]}.
func imageUpstream(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveImageOr(w, r, func() {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[]}`))
		})
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return l.Addr().String()
}

// The media client draws on the final HolyArrs client's image budget: with writes on that is the
// client that replaced Wire's, so artwork held there leaves no room for the media server's.
func TestMediaSharesFinalImageBudget(t *testing.T) {
	addr := imageUpstream(t)
	env, _ := mediaEnv(t, "http://"+addr, testMediaKey, map[string]string{writesSetting: "1"})
	var c captured
	deny := func(context.Context, *upstream.Client, func() string) capability.Result {
		return capability.Denied(capability.ReasonUpstreamTimeout)
	}
	never := func(time.Duration) <-chan time.Time { return nil }
	args := []string{"--upstream", "http://" + addr, "--listen", "127.0.0.1", "--port", "0"}
	startWith(t, startup{check: deny, newServer: c.newServer, mediaTick: never}, args, env.lookup)
	cfg := c.get(t)
	if cfg.MediaServer == nil {
		t.Fatal("MediaServer not configured")
	}
	// The configured client sends only a key the gate has checked; this server never passes a round.
	if r, err := cfg.MediaServer.Client.Image(context.Background(), "/img/unchecked"); err == nil {
		r.Release()
		t.Fatal("media client sent a key the gate never checked")
	}
	media := cfg.MediaServer.Client.WithKey(func() string { return testMediaKey }) // same budget
	held := upstream.DefaultImageBudget / upstream.ImageCap
	var hold []*upstream.Response
	defer func() {
		for _, r := range hold {
			r.Release()
		}
	}()
	for i := range held {
		r, err := cfg.Upstream.Image(context.Background(), "/img/"+strconv.Itoa(i))
		if err != nil {
			t.Fatalf("HolyArrs image %d: %v", i, err)
		}
		hold = append(hold, r)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if r, err := media.Image(ctx, "/img/media"); err == nil {
		r.Release()
		t.Fatal("media image admitted beyond the shared budget")
	}
	hold[0].Release()
	hold = hold[1:]
	r, err := media.Image(context.Background(), "/img/media")
	if err != nil {
		t.Fatalf("media image after a release: %v", err)
	}
	r.Release()
}

// A media-server 401 or 403, and the gate refusal it causes, are the media gate's own: they send
// HolyArrs no request, and so start no write capability re-probe (which reads /auth/me).
func TestMediaRefusalDoesNotReprobeWrites(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			u := startCapUpstream(t, &capUpstream{me: ownerMe(), meStatus: 200, probeStatus: 400})
			m := startFakeMedia(t, &fakeMedia{})
			env, _ := mediaEnv(t, "http://"+m.addr, testMediaKey, map[string]string{writesSetting: "1"})
			var c captured
			never := func(time.Duration) <-chan time.Time { return nil }
			p := startWith(t, startup{newServer: c.newServer, tick: make(chan time.Time), mediaTick: never}, upArgs(u), env.lookup)
			waitLine(t, p, "INFO media open")
			cfg := c.get(t)
			if !allowsAll(cfg) {
				t.Fatal("writes not allowed at start")
			}
			before := u.seen()
			if n := u.meCalls(); n != 1 {
				t.Fatalf("%d capability rounds at start", n)
			}

			m.mu.Lock()
			m.status = status
			m.mu.Unlock()
			art := "/img/l/w342/" + testMediaUser + "/tag"
			if code, _ := get(t, p.addr(), "127.0.0.1:"+p.port, art); code != 403 {
				t.Fatalf("artwork status %d, want 403", code)
			}
			// The refusal closed the gate; its queued round meets the same refusal and keeps it closed.
			waitLine(t, p, "INFO media off refused")
			waitFor(t, "the gate to stay refused", func() bool {
				r := cfg.MediaServer.Gate.Current()
				return r.State != mediagate.Open && r.Reason == mediagate.ReasonKeyRefused
			})
			if code, _ := get(t, p.addr(), "127.0.0.1:"+p.port, art); code == 200 {
				t.Fatal("artwork served through a closed gate")
			}
			time.Sleep(300 * time.Millisecond)

			if after := u.seen(); !slices.Equal(before, after) {
				t.Fatalf("HolyArrs saw requests after the media refusal: before %q after %q", before, after)
			}
			if n := u.meCalls(); n != 1 {
				t.Fatalf("%d capability rounds: a media refusal started a re-probe", n)
			}
			if !allowsAll(cfg) {
				t.Fatal("writes closed by a media refusal")
			}
			if strings.Contains(p.stderr.String(), "INFO writes disabled") {
				t.Fatalf("stderr %q", p.stderr.String())
			}
		})
	}
}
