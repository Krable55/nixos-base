package difftest

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/media/transport"
	"holyarrs-tv-proxy-go/internal/server"
	"holyarrs-tv-proxy-go/internal/upstream"
)

// CommittedSeed is the corpus seed every run includes; DIFFTEST_SEEDS adds more (comma separated).
const CommittedSeed = 20261204

const (
	epochUnix = 1893456000 // 2030-01-01T00:00:00Z, the oracle's EPOCH
	mono0     = time.Hour  // the oracle's MONO0
)

var (
	moduleRoot, _ = filepath.Abs("..")
	repoRoot, _   = filepath.Abs("../../..")
)

func quietLog() *log.Logger { return log.New(io.Discard, "", 0) }

// ---- protected manifest precondition (plan §7) ----

// manifestPath is package-relative tracked test data, deliberately not $HOME scratch: the
// manifest was lost once to scratch-directory pruning and had to be reconstructed from
// session history before this test could run at all.
const manifestPath = "testdata/protected-manifest.json"
const manifestSHA = "8c2d1a3b6b41bcaa9524937cdfe2cac88eb06eaf8066119a0d9ea176ca7fd24b"

func checkManifest(t testing.TB) {
	t.Helper()
	b, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("protected manifest: %v", err)
	}
	if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != manifestSHA {
		t.Fatalf("protected manifest sha256 %x, want %s", sum, manifestSHA)
	}
	var files map[string]string
	if err := json.Unmarshal(b, &files); err != nil || len(files) != 73 {
		t.Fatalf("protected manifest: %d files, err %v", len(files), err)
	}
	for rel, want := range files {
		got, err := os.ReadFile(filepath.Join(repoRoot, rel))
		if err != nil {
			t.Fatalf("protected file %s: %v", rel, err)
		}
		if sum := sha256.Sum256(got); hex.EncodeToString(sum[:]) != want {
			t.Fatalf("protected file %s changed", rel)
		}
	}
}

// ---- oracle process ----

type oracle struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Reader
	stderr *bytes.Buffer
	mu     sync.Mutex
}

var pinned struct {
	once sync.Once
	bin  string
	err  error
}

// pythonBin is $PYTHON, checked once against OraclePython (no PATH fallback).
func pythonBin(t testing.TB) string {
	t.Helper()
	pinned.once.Do(func() { pinned.bin, pinned.err = oracleBinary(os.Getenv("PYTHON")) })
	if pinned.err != nil {
		t.Fatal(pinned.err)
	}
	return pinned.bin
}

func startOracle(t testing.TB, caFile string, gvAddr string) *oracle {
	t.Helper()
	keydir := t.TempDir()
	if err := os.WriteFile(filepath.Join(keydir, "api-key"), []byte(testKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(gvAddr)
	cmd := exec.Command(pythonBin(t), "-I", "-B", "-s", filepath.Join(moduleRoot, "difftest", "oracle", "server.py"),
		"--pkg", filepath.Join(repoRoot, "packages", "holyarrs-tv-proxy"), "--keydir", keydir, "--ca", caFile, "--gv-port", port)
	cmd.Env = []string{"PYTHONDONTWRITEBYTECODE=1", "PYTHONHASHSEED=0", "LC_ALL=C.UTF-8", "PATH=/usr/bin:/bin"}
	o := &oracle{cmd: cmd, stderr: &bytes.Buffer{}}
	cmd.Stderr = o.stderr
	var err error
	if o.in, err = cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	o.out = bufio.NewReader(stdout)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { o.stop(t) })
	return o
}

func (o *oracle) call(t testing.TB, msg map[string]any) map[string]any {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	b, _ := json.Marshal(msg)
	if _, err := o.in.Write(append(b, '\n')); err != nil {
		t.Fatalf("oracle write: %v (stderr %s)", err, o.stderr.String())
	}
	line, err := o.out.ReadBytes('\n')
	if err != nil {
		t.Fatalf("oracle read: %v (stderr %s)", err, o.stderr.String())
	}
	var out map[string]any
	if err := json.Unmarshal(line, &out); err != nil {
		t.Fatalf("oracle answer %q: %v", line, err)
	}
	if e, ok := out["error"]; ok {
		t.Fatalf("oracle: %v", e)
	}
	return out
}

// stop ends the oracle process and waits for it (task-owned process, exact pid).
func (o *oracle) stop(t testing.TB) {
	if o.cmd.ProcessState != nil {
		return
	}
	b, _ := json.Marshal(map[string]any{"op": "quit"})
	o.in.Write(append(b, '\n'))
	o.in.Close()
	done := make(chan error, 1)
	go func() { done <- o.cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("oracle exit: %v (stderr %s)", err, o.stderr.String())
		}
	case <-time.After(15 * time.Second):
		o.cmd.Process.Kill()
		<-done
		t.Errorf("oracle did not exit; killed pid %d", o.cmd.Process.Pid)
	}
}

// ---- Go side ----

// fakeClock is the oracle's clock: Wall and Mono frozen, moved only by "advance" steps. Timers
// (AfterFunc) are real, as are Python's request deadlines (time.monotonic in proxy.py).
type fakeClock struct {
	mu     sync.Mutex
	offset time.Duration
}

func (c *fakeClock) clock() server.Clock {
	return server.Clock{
		Wall: func() time.Time {
			c.mu.Lock()
			defer c.mu.Unlock()
			return time.Unix(epochUnix, 0).UTC().Add(c.offset)
		},
		Mono: func() time.Duration {
			c.mu.Lock()
			defer c.mu.Unlock()
			return mono0 + c.offset
		},
		AfterFunc: func(d time.Duration, f func()) func() bool { return time.AfterFunc(d, f).Stop },
	}
}

func (c *fakeClock) advance(d time.Duration) { c.mu.Lock(); c.offset += d; c.mu.Unlock() }

type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) log(level server.Level, msg string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	name := [...]string{"INFO", "WARNING", "ERROR"}[level%3]
	l.lines = append(l.lines, name+" "+msg)
}

func (l *logs) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.lines
	l.lines = nil
	return out
}

type goSide struct {
	srv    *server.Server
	addr   string
	clk    *fakeClock
	log    *logs
	served chan error
}

func startGo(t testing.TB, seed uint64, scen string, up *holyarrs, gv *googlevideo, allow []string) *goSide {
	t.Helper()
	key := func() string { return testKey }
	client, err := upstream.New(upstream.Config{BaseURL: up.base(scen, "go"), Key: key})
	if err != nil {
		t.Fatal(err)
	}
	media, err := transport.New(transport.Config{Resolver: gvResolver{}, Dialer: gvDialer{gv.addr},
		TLS: &tls.Config{RootCAs: gv.pool}})
	if err != nil {
		t.Fatal(err)
	}
	var nd net.Dialer
	origin, err := transport.NewHLSOrigin(transport.HLSOriginConfig{BaseURL: up.base(scen, "go"), Key: key, Dial: nd.DialContext})
	if err != nil {
		t.Fatal(err)
	}
	g := &goSide{clk: &fakeClock{}, log: &logs{}, served: make(chan error, 1)}
	h := sha256.Sum256([]byte(fmt.Sprintf("%d/%s", seed, scen)))
	var cs [32]byte
	copy(cs[:], h[:])
	g.srv, err = server.New(server.Config{Upstream: client, Media: media, Segments: origin.Open, Key: key,
		Clock: g.clk.clock(), Rand: rand.NewChaCha8(cs), Log: g.log.log, AllowHosts: allow})
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g.addr = l.Addr().String()
	go func() { g.served <- g.srv.Serve(l) }()
	return g
}

func (g *goSide) stop(t testing.TB) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	g.srv.Shutdown(ctx)
	select {
	case err := <-g.served:
		if !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("go Serve returned %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Errorf("go Serve did not return")
	}
}

// ---- wire ----

// exchange writes raw to addr and reads until the answer is complete, EOF or the deadline.
func exchange(addr, raw string, head bool) (wire []byte, eof bool, err error) {
	c, err := net.DialTimeout("tcp4", addr, 5*time.Second)
	if err != nil {
		return nil, false, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := io.WriteString(c, raw); err != nil {
		return nil, false, err
	}
	buf := make([]byte, 64<<10)
	for {
		n, rerr := c.Read(buf)
		wire = append(wire, buf[:n]...)
		if done(wire, head) {
			return wire, false, nil
		}
		if rerr == io.EOF {
			return wire, true, nil
		}
		if rerr != nil {
			// A reset after the answer counts as its end.
			if errors.Is(rerr, os.ErrDeadlineExceeded) {
				return wire, false, rerr
			}
			return wire, true, nil
		}
	}
}

// done reports whether wire holds a complete length-framed (or bodiless) answer.
func done(wire []byte, head bool) bool {
	end := bytes.Index(wire, []byte("\r\n\r\n"))
	if !bytes.HasPrefix(wire, []byte("HTTP/")) || end < 0 {
		return false
	}
	if head {
		return true
	}
	length := -1
	for _, l := range strings.Split(string(wire[:end]), "\r\n")[1:] {
		if n, v, ok := strings.Cut(l, ":"); ok && strings.EqualFold(n, "Content-Length") {
			length, _ = strconv.Atoi(strings.TrimSpace(v))
		}
	}
	return length >= 0 && len(wire)-end-4 >= length
}

func fill(raw string, host string, toks []string) (string, error) {
	_, port, _ := net.SplitHostPort(host)
	raw = strings.ReplaceAll(raw, "{{HOST}}", host)
	raw = strings.ReplaceAll(raw, "{{PORT}}", port)
	for i := len(toks) - 1; i >= 0; i-- {
		raw = strings.ReplaceAll(raw, fmt.Sprintf("{{T%d}}", i), toks[i])
	}
	if strings.Contains(raw, "{{") {
		return "", fmt.Errorf("unfilled placeholder in %q", raw)
	}
	return raw, nil
}

// ---- run ----

// runCorpus runs every scenario of c and returns the canonical pairs.
func runCorpus(t *testing.T, c Corpus) []Case {
	sc := newScripts()
	up := startHolyArrs(t, sc)
	gv := startGoogleVideo(t, sc)
	py := startOracle(t, gv.caFile, gv.addr)
	var cases []Case
	for _, s := range c.Scenarios {
		cases = append(cases, runScenario(t, c.Seed, s, sc, up, gv, py)...)
	}
	py.stop(t)
	return cases
}

func runScenario(t *testing.T, seed uint64, s Scenario, sc *scripts, up *holyarrs, gv *googlevideo, py *oracle) []Case {
	t.Helper()
	pyAns := py.call(t, map[string]any{"op": "new", "upstream": up.base(s.ID, "py"), "allow": s.Allow})
	pyID := pyAns["id"]
	pyAddr := "127.0.0.1:" + strconv.Itoa(int(pyAns["port"].(float64)))
	g := startGo(t, seed, s.ID, up, gv, s.Allow)
	defer g.stop(t)
	defer py.call(t, map[string]any{"op": "close", "id": pyID})
	pyTok, goTok := NewTokens(), NewTokens()
	var out []Case
	for i, st := range s.Steps {
		switch st.Op {
		case "up", "gv":
			sc.set(st.Op, s.ID, st.Path, st.Answer)
		case "advance":
			py.call(t, map[string]any{"op": "advance", "id": pyID, "seconds": st.Seconds})
			g.clk.advance(time.Duration(st.Seconds * float64(time.Second)))
		case "ask":
			a := st.Ask
			pk, gk := s.ID+"/py", s.ID+"/go"
			pm, gm := sc.mark(pk), sc.mark(gk)
			rawPy, err1 := fill(a.Raw, pyAddr, pyTok.Req)
			rawGo, err2 := fill(a.Raw, g.addr, goTok.Req)
			if err1 != nil || err2 != nil {
				// The corpus expected a token that neither or only one side handed out: the earlier
				// answer's comparison reports why; this request cannot be sent.
				t.Errorf("%s step %d %s: %v %v", s.ID, i, a.Name, err1, err2)
				continue
			}
			pw, peof, perr := exchange(pyAddr, rawPy, a.Head)
			gw, geof, gerr := exchange(g.addr, rawGo, a.Head)
			if perr != nil || gerr != nil {
				t.Fatalf("%s %s: exchange python %v go %v", s.ID, a.Name, perr, gerr)
			}
			// Quiescence: no flight in the oracle's catalogs and no upstream call in progress on
			// either side for a while, so late calls and log lines belong to this request.
			py.call(t, map[string]any{"op": "settle", "id": pyID})
			quiet(t, sc, pk, gk)
			pyLogs := toStrings(py.call(t, map[string]any{"op": "logs"})["lines"])
			pc, err := Canon(Exchange{Wire: pw, Head: a.Head, EOF: peof, Calls: sc.since(pk, pm), Logs: pyLogs}, pyTok)
			if err != nil {
				t.Fatalf("%s %s: python: %v\n%q", s.ID, a.Name, err, clip(pw))
			}
			gc, err := Canon(Exchange{Wire: gw, Head: a.Head, EOF: geof, Calls: sc.since(gk, gm), Logs: g.log.take()}, goTok)
			if err != nil {
				t.Fatalf("%s %s: go: %v\n%q", s.ID, a.Name, err, clip(gw))
			}
			out = append(out, Case{Scenario: s.ID, Name: a.Name, Expect: a.Expect, Kind: a.Kind, Py: pc, Go: gc,
				PyEcho: bytes.Contains(pw, []byte(marker)), GoEcho: bytes.Contains(gw, []byte(marker))})
		}
	}
	return out
}

func quiet(t *testing.T, sc *scripts, keys ...string) {
	deadline := time.Now().Add(70 * time.Second)
	still := 0
	for still < 3 {
		busy := false
		for _, k := range keys {
			busy = busy || sc.inflight(k) > 0
		}
		if busy {
			still = 0
		} else {
			still++
		}
		if time.Now().After(deadline) {
			t.Fatalf("upstream calls never finished")
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func toStrings(v any) []string {
	xs, _ := v.([]any)
	out := make([]string, 0, len(xs))
	for _, x := range xs {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

func clip(b []byte) []byte {
	if len(b) > 600 {
		return b[:600]
	}
	return b
}

func seeds(t *testing.T) []uint64 {
	out := []uint64{CommittedSeed}
	for _, s := range strings.Split(os.Getenv("DIFFTEST_SEEDS"), ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			t.Fatalf("DIFFTEST_SEEDS: %q", s)
		}
		out = append(out, n)
	}
	return out
}

func loadInventory(t testing.TB) Inventory {
	t.Helper()
	b, err := os.ReadFile("divergences.json")
	if err != nil {
		t.Fatal(err)
	}
	inv, err := ParseInventory(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateInventory(inv, moduleRoot); err != nil {
		t.Fatal(err)
	}
	return inv
}

// TestDifferential is the whole-handler Python-vs-Go differential (T6c).
func TestDifferential(t *testing.T) {
	if testing.Short() {
		t.Skip("differential needs the Python oracle")
	}
	checkManifest(t)
	inv := loadInventory(t)
	outDir := os.Getenv("DIFFTEST_OUT")
	for _, seed := range seeds(t) {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			c, err := Generate(seed, moduleRoot)
			if err != nil {
				t.Fatal(err)
			}
			cases := runCorpus(t, c)
			rep, err := Admit(cases, inv)
			if outDir != "" {
				writeJSON(t, filepath.Join(outDir, fmt.Sprintf("report-%d.json", seed)), rep)
				writeJSON(t, filepath.Join(outDir, fmt.Sprintf("cases-%d.json", seed)), cases)
			}
			asks := 0
			for _, s := range c.Scenarios {
				for _, st := range s.Steps {
					if st.Op == "ask" {
						asks++
					}
				}
			}
			t.Logf("seed %d: %d scenarios, %d requests, %d equal, %d admitted, hits %v, unit-only %v, close-to-cap %d, statuses %v",
				seed, len(c.Scenarios), asks, rep.Equal, rep.Admitted, rep.Hits, rep.Unhit, rep.CloseToCap, rep.Statuses)
			for _, f := range rep.Findings {
				t.Errorf("%s / %s: %s", f.Scenario, f.Name, f.Reason)
				for _, d := range f.Diffs {
					t.Errorf("    %s:\n      python %q\n      go     %q", d.Field, clipS(d.Python), clipS(d.Go))
				}
			}
			if err != nil && len(rep.Findings) == 0 {
				t.Fatal(err)
			}
		})
	}
	checkManifest(t)
}

func clipS(s string) string {
	if len(s) > 1500 {
		return s[:1500] + "…"
	}
	return s
}

func writeJSON(t testing.TB, path string, v any) {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}
