package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/capability"
	"holyarrs-tv-proxy-go/internal/server"
	"holyarrs-tv-proxy-go/internal/upstream"
)

// Write capability. writes.enable is HOLYARRS_TV_WRITES=1; anything else leaves writes off with
// no probe and no write route. On, one all-or-nothing evaluation of the current key runs after
// argv and config checks and before the listener is bound; Writes is then on for the life of the
// process and Allowed is the live capability.Gate, probed again every ReprobeEvery and after any
// upstream 401 or 403.

// Secret-looking words the fake /auth/me sends; none may reach a log line.
const (
	meName = "Zaphod-Secret-Name"
	meCSRF = "csrf-Secret-Token"
)

// capUpstream is a HolyArrs stand-in: GET /api/v1/auth/me answers me (status meStatus), each
// write gate probe answers probeStatus, every other path {"items":[]}. hold delays every answer.
type capUpstream struct {
	mu          sync.Mutex
	paths       []string
	me          map[string]any
	meStatus    int
	probeStatus int
	readStatus  int // other GETs; 0 is 200
	hold        time.Duration
	addr        string
}

// set changes the probe and read answers while the proxy runs.
func (u *capUpstream) set(probeStatus, readStatus int) {
	u.mu.Lock()
	u.probeStatus, u.readStatus = probeStatus, readStatus
	u.mu.Unlock()
}

// meCalls counts /auth/me calls: one per evaluation round.
func (u *capUpstream) meCalls() int {
	n := 0
	for _, p := range u.seen() {
		if p == "GET "+capability.ProbePath {
			n++
		}
	}
	return n
}

func ownerMe() map[string]any {
	return map[string]any{
		"id": 1, "name": meName, "via": "api_key", "csrf": meCSRF, "role": "owner",
		"perms":      []string{"ask", "ask_four_k", "auto_approve", "auto_approve_four_k", "approve", "manage_library", "settings", "save_files"},
		"two_factor": false, "must_two_factor": false, "auth_method": "", "local_recent": false,
		"outside_recent": false, "setup_recent": false, "recent_proof": false, "setup_open": false,
		"setup_skipped": false, "has_password": true, "avatar": "", "safe_mode": false, "held": []string{},
		"max_rating": "", "rating_country": "US", "views": map[string]any{}, "opens_on": "home", "hands_off": false,
	}
}

func startCapUpstream(t *testing.T, u *capUpstream) *capUpstream {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	u.addr = l.Addr().String()
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		u.paths = append(u.paths, r.Method+" "+r.URL.Path)
		probeStatus, readStatus, hold := u.probeStatus, u.readStatus, u.hold
		u.mu.Unlock()
		if hold > 0 {
			select {
			case <-time.After(hold):
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == capability.ProbePath:
			b, _ := json.Marshal(u.me)
			w.WriteHeader(u.meStatus)
			_, _ = w.Write(b)
		case r.Method != "GET":
			w.WriteHeader(probeStatus)
			_, _ = w.Write([]byte(`{"error":"role owner perms manage_library ` + meName + `"}`))
		case readStatus != 0:
			w.WriteHeader(readStatus)
		default:
			_, _ = w.Write([]byte(`{"items":[]}`))
		}
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return u
}

func (u *capUpstream) seen() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Clone(u.paths)
}

// captured records the Config run hands to server.New.
type captured struct {
	mu  sync.Mutex
	cfg *server.Config
}

func (c *captured) newServer(cfg server.Config) (*server.Server, error) {
	c.mu.Lock()
	c.cfg = &cfg
	c.mu.Unlock()
	return server.New(cfg)
}

func (c *captured) get(t *testing.T) server.Config {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cfg == nil {
		t.Fatal("server.New never called")
	}
	return *c.cfg
}

// startWith runs runWith on real TCP; st's zero fields take the production values.
func startWith(t *testing.T, st startup, args []string, env func(string) (string, bool)) *proc {
	t.Helper()
	p := &proc{sig: make(chan os.Signal, 2), done: make(chan int, 1), stdout: &syncBuf{}, stderr: &syncBuf{}}
	go func() { p.done <- runWith(st, args, env, net.Listen, p.sig, p.stdout, p.stderr) }()
	t.Cleanup(func() {
		if !p.ended {
			p.sig <- syscall.SIGTERM
			p.wait(t, 20*time.Second)
		}
	})
	deadline := time.After(10 * time.Second)
	for {
		if m := listeningLine.FindStringSubmatch(p.stderr.String()); m != nil {
			p.ip, p.port = m[1], m[2]
			return p
		}
		select {
		case code := <-p.done:
			p.ended, p.code = true, code
			t.Fatalf("run ended before listening: %d %q", code, p.stderr.String())
		case <-deadline:
			t.Fatalf("no listening line: %q", p.stderr.String())
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// keyedEnv holds a key and turns writes on (HOLYARRS_TV_WRITES=1).
func keyedEnv(t *testing.T) func(string) (string, bool) {
	t.Helper()
	return keyedEnvWith(t, map[string]string{writesSetting: "1"})
}

func keyedEnvWith(t *testing.T, vars map[string]string) func(string) (string, bool) {
	t.Helper()
	dir := t.TempDir()
	writeKey(t, dir, testKey)
	all := map[string]string{"CREDENTIALS_DIRECTORY": dir}
	for k, v := range vars {
		all[k] = v
	}
	return newEnv(all).lookup
}

// writesOnEnv turns writes on without a key.
var writesOnEnv = newEnv(map[string]string{writesSetting: "1"}).lookup

func upArgs(u *capUpstream) []string {
	return []string{"--upstream", "http://" + u.addr, "--listen", "127.0.0.1", "--port", "0"}
}

func requestStatus(t *testing.T, p *proc) int {
	t.Helper()
	return requestStatusFor(t, p, 1)
}

// requestStatusFor reads one write-rollout route; distinct ids miss the cache.
func requestStatusFor(t *testing.T, p *proc, id int) int {
	t.Helper()
	code, _ := get(t, p.addr(), "127.0.0.1:"+p.port, "/tv/v2/request/movie:"+strconv.Itoa(id))
	return code
}

// waitFor polls cond for up to 5 s.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func allowsAll(cfg server.Config) bool {
	return cfg.Allowed != nil && !slices.ContainsFunc(capability.AllIDs(),
		func(id capability.ID) bool { return !cfg.Allowed(string(id)) })
}

func allowsAny(cfg server.Config) bool {
	return cfg.Allowed != nil && slices.ContainsFunc(capability.AllIDs(),
		func(id capability.ID) bool { return cfg.Allowed(string(id)) })
}

// assertPrivateLog fails if any line could carry role, perms, key, upstream or body text.
func assertPrivateLog(t *testing.T, p *proc, u *capUpstream) {
	t.Helper()
	// The writes line is checked against the fixed code set below; scan everything else.
	var rest []string
	for _, line := range strings.Split(p.stderr.String()+p.stdout.String(), "\n") {
		if !strings.HasPrefix(line, "INFO writes disabled ") && line != "INFO writes off" {
			rest = append(rest, line)
		}
	}
	out := strings.Join(rest, "\n")
	for _, bad := range []string{"hak_", testKey, u.addr, meName, meCSRF, "owner", "member", "admin",
		"manage_library", "perms", "role", "api_key", "auth/me", "http://", "{"} {
		if strings.Contains(out, bad) {
			t.Errorf("log carries %q: %q", bad, out)
		}
	}
	for _, line := range strings.Split(strings.TrimSuffix(p.stderr.String(), "\n"), "\n") {
		if !strings.HasPrefix(line, "INFO writes ") {
			continue
		}
		if line == "INFO writes enabled" || line == "INFO writes off" {
			continue
		}
		code, ok := strings.CutPrefix(line, "INFO writes disabled ")
		if !ok || !(code == "internal" || slices.Contains(capability.AllReasons(), capability.Reason(code))) ||
			code == string(capability.ReasonOK) {
			t.Errorf("writes line %q is not a fixed reason code", line)
		}
	}
}

func TestWritesAllowedAtStartup(t *testing.T) {
	u := startCapUpstream(t, &capUpstream{me: ownerMe(), meStatus: 200, probeStatus: 400})
	var c captured
	p := startWith(t, startup{newServer: c.newServer}, upArgs(u), keyedEnv(t))
	cfg := c.get(t)
	if !cfg.Writes || cfg.Allowed == nil {
		t.Fatalf("Writes=%v Allowed=%v", cfg.Writes, cfg.Allowed != nil)
	}
	for _, id := range capability.AllIDs() {
		if !cfg.Allowed(string(id)) {
			t.Errorf("Allowed(%q) false", id)
		}
	}
	if cfg.Allowed("downloads.unknown") || cfg.Allowed("") {
		t.Error("Allowed admits an id outside the allowlist")
	}
	want := "INFO writes enabled\nINFO listening on 127.0.0.1:" + p.port + "\n"
	if got := p.stderr.String(); got != want {
		t.Fatalf("stderr %q, want %q", got, want)
	}
	// The probe round left the shared upstream client usable: the write-rollout read reaches
	// upstream instead of answering absent.
	before := len(u.seen())
	if code := requestStatus(t, p); code == 404 {
		t.Fatalf("request read %d with writes enabled", code)
	}
	if len(u.seen()) == before {
		t.Fatal("request read never reached upstream after the probe round")
	}
	assertPrivateLog(t, p, u)
}

func TestWritesDeniedAtStartup(t *testing.T) {
	member := ownerMe()
	member["role"], member["perms"] = "member", []string{"ask"}
	for name, tc := range map[string]struct {
		u      *capUpstream
		reason capability.Reason
	}{
		"probe 403":     {&capUpstream{me: ownerMe(), meStatus: 200, probeStatus: 403}, capability.ReasonProbeDenied},
		"probe 401":     {&capUpstream{me: ownerMe(), meStatus: 200, probeStatus: 401}, capability.ReasonProbeDenied},
		"probe 500":     {&capUpstream{me: ownerMe(), meStatus: 200, probeStatus: 500}, capability.ReasonProbeUnknown},
		"member role":   {&capUpstream{me: member, meStatus: 200, probeStatus: 400}, capability.ReasonRoleInsufficient},
		"auth/me 401":   {&capUpstream{me: ownerMe(), meStatus: 401, probeStatus: 400}, capability.ReasonUpstreamStatus},
		"unknown field": {&capUpstream{me: func() map[string]any { m := ownerMe(); m["x"] = 1; return m }(), meStatus: 200, probeStatus: 400}, capability.ReasonUnknownField},
	} {
		t.Run(name, func(t *testing.T) {
			u := startCapUpstream(t, tc.u)
			var c captured
			p := startWith(t, startup{newServer: c.newServer}, upArgs(u), keyedEnv(t))
			// writes.enable is on, so Writes is on for the process; the closed gate allows nothing
			// (pairing.v2 rule 9: 403 not_allowed, no upstream call).
			if cfg := c.get(t); !cfg.Writes || cfg.Allowed == nil || allowsAny(cfg) {
				t.Fatalf("Writes=%v Allowed=%v with reason %s", cfg.Writes, cfg.Allowed != nil, tc.reason)
			}
			want := "INFO writes disabled " + string(tc.reason) + "\nINFO listening on 127.0.0.1:" + p.port + "\n"
			if got := p.stderr.String(); got != want {
				t.Fatalf("stderr %q, want %q", got, want)
			}
			// Read-only routes still serve.
			if s, ready := health(t, p); s != "ok" || !ready {
				t.Fatalf("health %q ready=%v", s, ready)
			}
			assertPrivateLog(t, p, u)
		})
	}
}

// No key at startup: no probe goes out and the gate stays closed.
func TestWritesNoKeyNoProbe(t *testing.T) {
	u := startCapUpstream(t, &capUpstream{me: ownerMe(), meStatus: 200, probeStatus: 400})
	var c captured
	p := startWith(t, startup{newServer: c.newServer}, upArgs(u), writesOnEnv)
	if allowsAny(c.get(t)) {
		t.Fatal("writes allowed without a key")
	}
	if n := len(u.seen()); n != 0 {
		t.Fatalf("upstream saw %v", u.seen())
	}
	if got := p.stderr.String(); !strings.HasPrefix(got, "INFO writes disabled upstream_unavailable\n") {
		t.Fatalf("stderr %q", got)
	}
}

// The startup deadline bounds the whole round: an upstream that never answers in time fails
// closed with a timeout code, one attempt, then the proxy serves read-only.
func TestWritesTimeoutFailsClosed(t *testing.T) {
	u := startCapUpstream(t, &capUpstream{me: ownerMe(), meStatus: 200, probeStatus: 400, hold: 3 * time.Second})
	var c captured
	began := time.Now()
	p := startWith(t, startup{newServer: c.newServer, wait: 200 * time.Millisecond}, upArgs(u), keyedEnv(t))
	if took := time.Since(began); took > 2*time.Second {
		t.Fatalf("listening after %v; the startup deadline was 200ms", took)
	}
	if allowsAny(c.get(t)) {
		t.Fatal("writes allowed after a timeout")
	}
	want := "INFO writes disabled upstream_timeout\nINFO listening on 127.0.0.1:" + p.port + "\n"
	if got := p.stderr.String(); got != want {
		t.Fatalf("stderr %q, want %q", got, want)
	}
	if got := u.seen(); len(got) != 1 || got[0] != "GET "+capability.ProbePath {
		t.Fatalf("upstream saw %v, want one /auth/me and no retry", got)
	}
	assertPrivateLog(t, p, u)
}

// A check that ignores its context cannot hold startup past the deadline.
func TestWritesStuckCheckFailsClosed(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	stuck := func(context.Context, *upstream.Client, func() string) capability.Result {
		<-release
		return capability.Result{}
	}
	var c captured
	p := startWith(t, startup{check: stuck, newServer: c.newServer, wait: 100 * time.Millisecond}, localArgs(), writesOnEnv)
	if allowsAny(c.get(t)) {
		t.Fatal("writes allowed")
	}
	if got := p.stderr.String(); !strings.HasPrefix(got, "INFO writes disabled upstream_timeout\n") {
		t.Fatalf("stderr %q", got)
	}
}

func TestWritesPanicFailsClosed(t *testing.T) {
	boom := func(context.Context, *upstream.Client, func() string) capability.Result {
		panic("role owner " + testKey)
	}
	var c captured
	p := startWith(t, startup{check: boom, newServer: c.newServer}, localArgs(), writesOnEnv)
	if cfg := c.get(t); allowsAny(cfg) {
		t.Fatal("writes allowed after a panic")
	}
	want := "INFO writes disabled internal\nINFO listening on 127.0.0.1:" + p.port + "\n"
	if got := p.stderr.String(); got != want {
		t.Fatalf("stderr %q, want %q", got, want)
	}
	if s, _ := health(t, p); s != "ok" {
		t.Fatalf("health %q", s)
	}
}

// The check gets the very client and key the server will use, and the evaluator respects ctx.
func TestWritesCheckSharesClient(t *testing.T) {
	var gotUp *upstream.Client
	var gotKey func() string
	var hadDeadline bool
	spy := func(ctx context.Context, up *upstream.Client, key func() string) capability.Result {
		gotUp, gotKey = up, key
		_, hadDeadline = ctx.Deadline()
		return capability.Result{}
	}
	var c captured
	startWith(t, startup{check: spy, newServer: c.newServer}, localArgs(), writesOnEnv)
	cfg := c.get(t)
	if gotUp == nil || gotUp != cfg.Upstream || gotKey == nil {
		t.Fatal("check did not get the server's upstream client")
	}
	if !hadDeadline {
		t.Fatal("check ran without a startup deadline")
	}
}

// The listener is not bound until the evaluation has finished.
func TestWritesNoListenBeforeProbe(t *testing.T) {
	release := make(chan struct{})
	var finished, listenedEarly atomic.Bool
	gate := func(context.Context, *upstream.Client, func() string) capability.Result {
		<-release
		finished.Store(true)
		return capability.Result{}
	}
	listen := func(network, addr string) (net.Listener, error) {
		if !finished.Load() {
			listenedEarly.Store(true)
		}
		return net.Listen(network, addr)
	}
	sig := make(chan os.Signal, 1)
	done := make(chan int, 1)
	stderr := &syncBuf{}
	go func() {
		done <- runWith(startup{check: gate}, localArgs(), writesOnEnv, listen, sig, &syncBuf{}, stderr)
	}()
	time.Sleep(150 * time.Millisecond)
	if listenedEarly.Load() || strings.Contains(stderr.String(), "listening") {
		t.Fatalf("listened before the probe finished: %q", stderr.String())
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(stderr.String(), "listening on") {
		if time.Now().After(deadline) {
			t.Fatalf("never listened: %q", stderr.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if listenedEarly.Load() {
		t.Fatal("listen called before the probe finished")
	}
	sig <- syscall.SIGTERM
	if code := <-done; code != 0 {
		t.Fatalf("exit %d", code)
	}
}

// A stop signal during the evaluation cancels it and exits 0 without binding.
func TestWritesSignalDuringProbe(t *testing.T) {
	var canceled atomic.Bool
	wait := func(ctx context.Context, _ *upstream.Client, _ func() string) capability.Result {
		<-ctx.Done()
		canceled.Store(errorsIsCanceled(ctx.Err()))
		return capability.Result{}
	}
	var listened atomic.Bool
	listen := func(network, addr string) (net.Listener, error) {
		listened.Store(true)
		return net.Listen(network, addr)
	}
	sig := make(chan os.Signal, 1)
	done := make(chan int, 1)
	stderr := &syncBuf{}
	go func() {
		done <- runWith(startup{check: wait}, localArgs(), writesOnEnv, listen, sig, &syncBuf{}, stderr)
	}()
	time.Sleep(50 * time.Millisecond)
	sig <- syscall.SIGTERM
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not return after a signal during the probe")
	}
	if listened.Load() {
		t.Fatal("bound after a stop signal")
	}
	if !canceled.Load() {
		t.Fatal("evaluation context was not canceled")
	}
	if got := stderr.String(); got != "INFO shutting down\n" {
		t.Fatalf("stderr %q", got)
	}
}

func errorsIsCanceled(err error) bool { return err == context.Canceled }

// writes.enable off (HOLYARRS_TV_WRITES unset or anything but "1"): no probe, no write route,
// no live gate, even with a key that could do everything.
func TestWritesOffByDefault(t *testing.T) {
	for name, vars := range map[string]map[string]string{
		"unset": nil, "zero": {writesSetting: "0"}, "true": {writesSetting: "true"},
		"empty": {writesSetting: ""}, "padded": {writesSetting: " 1"},
	} {
		t.Run(name, func(t *testing.T) {
			u := startCapUpstream(t, &capUpstream{me: ownerMe(), meStatus: 200, probeStatus: 400})
			var c captured
			tick := make(chan time.Time)
			p := startWith(t, startup{newServer: c.newServer, tick: tick}, upArgs(u), keyedEnvWith(t, vars))
			cfg := c.get(t)
			if cfg.Writes || cfg.Allowed != nil {
				t.Fatalf("Writes=%v Allowed=%v with writes off", cfg.Writes, cfg.Allowed != nil)
			}
			if got := u.seen(); len(got) != 0 {
				t.Fatalf("upstream saw %v before any TV request", got)
			}
			want := "INFO writes off\nINFO listening on 127.0.0.1:" + p.port + "\n"
			if got := p.stderr.String(); got != want {
				t.Fatalf("stderr %q, want %q", got, want)
			}
			if code := requestStatus(t, p); code != 404 {
				t.Fatalf("write-rollout read %d with writes off", code)
			}
			// No refresher: a tick is never taken, and upstream refusals start no probe.
			select {
			case tick <- time.Time{}:
				t.Fatal("a refresher runs with writes off")
			case <-time.After(50 * time.Millisecond):
			}
			if n := u.meCalls(); n != 0 {
				t.Fatalf("%d probe rounds with writes off", n)
			}
			assertPrivateLog(t, p, u)
		})
	}
}

// Every ReprobeEvery (a tick here) the key is probed again; the reading changes without restart.
func TestWritesReprobeOnTick(t *testing.T) {
	u := startCapUpstream(t, &capUpstream{me: ownerMe(), meStatus: 200, probeStatus: 403})
	var c captured
	tick := make(chan time.Time)
	p := startWith(t, startup{newServer: c.newServer, tick: tick}, upArgs(u), keyedEnv(t))
	cfg := c.get(t)
	if !cfg.Writes || allowsAny(cfg) {
		t.Fatalf("Writes=%v allowsAny=%v after a denied start", cfg.Writes, allowsAny(cfg))
	}
	u.set(400, 0)
	tick <- time.Time{}
	waitFor(t, "writes enabled after the upgrade", func() bool { return allowsAll(cfg) })
	u.set(403, 0)
	tick <- time.Time{}
	waitFor(t, "writes disabled after the downgrade", func() bool { return !allowsAny(cfg) })
	if n := u.meCalls(); n != 3 {
		t.Fatalf("%d rounds, want start plus 2 ticks", n)
	}
	want := "INFO writes disabled probe_denied\nINFO listening on 127.0.0.1:" + p.port + "\n" +
		"INFO writes enabled\nINFO writes disabled probe_denied\n"
	waitFor(t, "log lines", func() bool { return p.stderr.String() == want })
	assertPrivateLog(t, p, u)
}

// An upstream 401 or 403 on TV traffic closes the gate at once and starts one round. The
// round's own refused probes start no further round, and a failed round is not retried.
func TestWritesReprobeAfterUpstreamRefusal(t *testing.T) {
	u := startCapUpstream(t, &capUpstream{me: ownerMe(), meStatus: 200, probeStatus: 400})
	var c captured
	p := startWith(t, startup{newServer: c.newServer, tick: make(chan time.Time)}, upArgs(u), keyedEnv(t))
	cfg := c.get(t)
	if !allowsAll(cfg) {
		t.Fatal("not allowed at start")
	}
	// A refused read; the key still passes every probe, so the round reopens the gate.
	u.set(400, 401)
	requestStatusFor(t, p, 2)
	waitFor(t, "a second round", func() bool { return u.meCalls() == 2 })
	waitFor(t, "writes enabled again", func() bool { return allowsAll(cfg) })

	// The key lost its write scope: the read is refused and so are the probes.
	u.set(403, 403)
	requestStatusFor(t, p, 3)
	waitFor(t, "a third round", func() bool { return u.meCalls() == 3 })
	waitFor(t, "writes disabled", func() bool { return !allowsAny(cfg) })
	time.Sleep(300 * time.Millisecond)
	if n := u.meCalls(); n != 3 {
		t.Fatalf("%d rounds: the probes' own 403 started more rounds", n)
	}
	for _, line := range []string{"INFO writes disabled upstream_refused\n", "INFO writes disabled probe_denied\n"} {
		if !strings.Contains(p.stderr.String(), line) {
			t.Fatalf("stderr %q lacks %q", p.stderr.String(), line)
		}
	}
	assertPrivateLog(t, p, u)
}

// Stopping the process stops the refresher and its round in flight.
func TestWritesRefresherStopsOnSignal(t *testing.T) {
	u := startCapUpstream(t, &capUpstream{me: ownerMe(), meStatus: 200, probeStatus: 400})
	tick := make(chan time.Time, 1)
	p := startWith(t, startup{tick: tick}, upArgs(u), keyedEnv(t))
	u.mu.Lock()
	u.hold = 10 * time.Second // the next round hangs until canceled
	u.mu.Unlock()
	tick <- time.Time{}
	waitFor(t, "the held round", func() bool { return u.meCalls() == 2 })
	p.sig <- syscall.SIGTERM
	if code := p.wait(t, 8*time.Second); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.HasSuffix(p.stderr.String(), "INFO shutting down\n") {
		t.Fatalf("stderr %q", p.stderr.String())
	}
}

// The writes-on upstream client keeps the production transport's settings.
func TestUpstreamTransportSettings(t *testing.T) {
	tr := upstreamTransport()
	if tr.Proxy != nil || !tr.DisableCompression || !tr.DisableKeepAlives || tr.ForceAttemptHTTP2 ||
		tr.DialContext == nil || tr.TLSHandshakeTimeout != upstream.DefaultTimeout ||
		tr.TLSClientConfig == nil || tr.TLSClientConfig.MinVersion != tls.VersionTLS12 {
		t.Fatalf("transport settings differ from server.Wire's: %+v", tr)
	}
}

type stubRT struct {
	status int
	err    error
}

func (s stubRT) RoundTrip(req *http.Request) (*http.Response, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &http.Response{StatusCode: s.status, Body: io.NopCloser(strings.NewReader("")), Request: req}, nil
}

// Only an unmarked 401 or 403 counts as a refusal; the answer passes through unchanged.
func TestRefusalWatch(t *testing.T) {
	probeCtx := probeContextForTest(t)
	for _, tc := range []struct {
		name    string
		rt      stubRT
		ctx     context.Context
		refused bool
	}{
		{"401", stubRT{status: 401}, context.Background(), true},
		{"403", stubRT{status: 403}, context.Background(), true},
		{"probe 401", stubRT{status: 401}, probeCtx, false},
		{"probe 403", stubRT{status: 403}, probeCtx, false},
		{"200", stubRT{status: 200}, context.Background(), false},
		{"404", stubRT{status: 404}, context.Background(), false},
		{"429", stubRT{status: 429}, context.Background(), false},
		{"500", stubRT{status: 500}, context.Background(), false},
		{"error", stubRT{err: errors.New("dial")}, context.Background(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var n atomic.Int32
			rt := refusalWatch{inner: tc.rt, refused: func() { n.Add(1) }}
			req, _ := http.NewRequestWithContext(tc.ctx, "GET", "http://holyarrs.test/x", nil)
			resp, err := rt.RoundTrip(req)
			if (err != nil) != (tc.rt.err != nil) || (err == nil && resp.StatusCode != tc.rt.status) {
				t.Fatalf("answer changed: %v %v", resp, err)
			}
			if got := n.Load() == 1; got != tc.refused {
				t.Fatalf("refused=%v, want %v", got, tc.refused)
			}
		})
	}
}

// probeContextForTest captures the context an Evaluator round sends with.
func probeContextForTest(t *testing.T) context.Context {
	t.Helper()
	var got context.Context
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		got = req.Context()
		return nil, errors.New("stop")
	})
	up, err := upstream.New(upstream.Config{BaseURL: "http://holyarrs.test", Key: func() string { return testKey }, Transport: rt})
	if err != nil {
		t.Fatal(err)
	}
	capability.New(up, upstream.NewWriteKey(func() string { return testKey })).Evaluate(context.Background())
	if got == nil || !capability.IsProbe(got) {
		t.Fatal("no marked probe context")
	}
	return got
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
