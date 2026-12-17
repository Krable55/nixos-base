package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/rand"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

const testKey = "hak_" + "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

var errNoListen = errors.New("test: listen refused")

// failListen refuses every listen and records the request.
type failListen struct{ network, address string }

func (f *failListen) listen(network, address string) (net.Listener, error) {
	f.network, f.address = network, address
	return nil, errNoListen
}

func itoa(n int) string { return strconv.Itoa(n) }

func noEnv(string) (string, bool) { return "", false }

// runNoBind runs the whole process with a listen that always fails, so nothing binds.
func runNoBind(args []string) (code int, stdout, stderr string, fl *failListen) {
	var out, errb bytes.Buffer
	fl = &failListen{}
	code = run(args, noEnv, fl.listen, nil, &out, &errb)
	return code, out.String(), errb.String(), fl
}

func valid(extra ...string) []string {
	return append([]string{"--upstream", "http://192.168.50.154:6262", "--listen", "127.0.0.1", "--port", "5410"}, extra...)
}

type argCase struct {
	name     string
	args     []string
	want     outcome
	listen   string
	port     int
	upstream string
	hosts    []string
}

var argCases = []argCase{
	{name: "unit argv", args: []string{"--upstream", "http://192.168.50.154:6262", "--listen", "0.0.0.0", "--port", "5410",
		"--allow-host", "pi4.local:5410", "--allow-host", "192.168.50.238:5410"},
		want: outcomeRun, listen: "0.0.0.0", port: 5410, upstream: "http://192.168.50.154:6262",
		hosts: []string{"pi4.local:5410", "192.168.50.238:5410"}},
	{name: "equals forms", args: []string{"--upstream=https://h.example/base", "--listen=", "--port=0", "--allow-host="},
		want: outcomeRun, listen: "", port: 0, upstream: "https://h.example/base", hosts: []string{""}},
	{name: "last wins", args: valid("--port", "1", "--port", "2", "--listen", "localhost"),
		want: outcomeRun, listen: "localhost", port: 2, upstream: "http://192.168.50.154:6262", hosts: []string{}},
	{name: "port spaces", args: valid("--port", " 7 "), want: outcomeRun, listen: "127.0.0.1", port: 7,
		upstream: "http://192.168.50.154:6262", hosts: []string{}},
	{name: "port plus", args: valid("--port", "+5"), want: outcomeRun, listen: "127.0.0.1", port: 5,
		upstream: "http://192.168.50.154:6262", hosts: []string{}},
	{name: "port underscore", args: valid("--port", "0_1"), want: outcomeRun, listen: "127.0.0.1", port: 1,
		upstream: "http://192.168.50.154:6262", hosts: []string{}},
	{name: "port arabic-indic digit", args: valid("--port", "٣"), want: outcomeRun, listen: "127.0.0.1", port: 3,
		upstream: "http://192.168.50.154:6262", hosts: []string{}},
	{name: "port leading zeros", args: valid("--port", "00080"), want: outcomeRun, listen: "127.0.0.1", port: 80,
		upstream: "http://192.168.50.154:6262", hosts: []string{}},
	{name: "port double-struck digits", args: valid("--port", "\U0001D7E1\U0001D7D8"), want: outcomeRun,
		listen: "127.0.0.1", port: 90, upstream: "http://192.168.50.154:6262", hosts: []string{}},
	{name: "port 4300 digits", args: valid("--port", strings.Repeat("0", 4299)+"5"), want: outcomeRun,
		listen: "127.0.0.1", port: 5, upstream: "http://192.168.50.154:6262", hosts: []string{}},
	{name: "negative-number listen", args: valid("--listen", "-5"), want: outcomeRun, listen: "-5", port: 5410,
		upstream: "http://192.168.50.154:6262", hosts: []string{}},
	{name: "spaced dash listen", args: valid("--listen", "--x y"), want: outcomeRun, listen: "--x y", port: 5410,
		upstream: "http://192.168.50.154:6262", hosts: []string{}},

	{name: "help", args: []string{"--help"}, want: outcomeHelp},
	{name: "short help", args: []string{"-h"}, want: outcomeHelp},
	{name: "short help glued", args: []string{"-hx"}, want: outcomeHelp},
	{name: "short help twice", args: []string{"-hh"}, want: outcomeHelp},
	{name: "help after unknown", args: []string{"--bogus", testKey, "--help"}, want: outcomeHelp},
	{name: "help before bad port", args: []string{"--help", "--port", testKey}, want: outcomeHelp},

	{name: "empty", args: []string{}, want: outcomeInvalid},
	{name: "missing port", args: []string{"--upstream", "http://h", "--listen", "x"}, want: outcomeInvalid},
	{name: "bad port before help", args: []string{"--port", testKey, "--help"}, want: outcomeInvalid},
	{name: "bad upstream before help", args: []string{"--upstream", "ftp://" + testKey, "-h"}, want: outcomeInvalid},
	{name: "port too big", args: valid("--port", "65536"), want: outcomeInvalid},
	{name: "port negative", args: valid("--port", "-1"), want: outcomeInvalid},
	{name: "port double underscore", args: valid("--port", "1__0"), want: outcomeInvalid},
	{name: "port leading underscore", args: valid("--port", "_1"), want: outcomeInvalid},
	{name: "port 4301 digits", args: valid("--port", strings.Repeat("0", 4300)+"5"), want: outcomeInvalid},
	{name: "port hex", args: valid("--port", "0x10"), want: outcomeInvalid},
	{name: "abbreviation", args: valid("--up", "http://h"), want: outcomeInvalid},
	{name: "positional key", args: valid(testKey), want: outcomeInvalid},
	{name: "double dash", args: valid("--"), want: outcomeInvalid},
	{name: "missing value", args: []string{"--listen", "--port", "1", "--upstream", "http://h"}, want: outcomeInvalid},
	{name: "value at end", args: valid("--allow-host"), want: outcomeInvalid},
	{name: "dash value", args: valid("--listen", "-x"), want: outcomeInvalid},
	{name: "unknown single dash", args: valid("-x"), want: outcomeInvalid},
	{name: "help with equals", args: []string{"-h="}, want: outcomeInvalid},
	{name: "long help with value", args: []string{"--help=" + testKey}, want: outcomeInvalid},
	{name: "short help dash", args: []string{"-h-"}, want: outcomeInvalid},
	{name: "chained help dash", args: []string{"-hh-"}, want: outcomeInvalid},
	{name: "chained help equals", args: []string{"-hh=x"}, want: outcomeInvalid},
	{name: "upstream credentials", args: []string{"--upstream", "http://u:" + testKey + "@h", "--listen", "x", "--port", "1"},
		want: outcomeInvalid},
	{name: "upstream query", args: []string{"--upstream", "http://h/?k=" + testKey, "--listen", "x", "--port", "1"},
		want: outcomeInvalid},
	{name: "upstream port zero", args: []string{"--upstream", "http://h:0", "--listen", "x", "--port", "1"},
		want: outcomeInvalid},
	{name: "key as option", args: []string{"--key", testKey}, want: outcomeInvalid},
}

func TestArgs(t *testing.T) {
	for _, c := range argCases {
		t.Run(c.name, func(t *testing.T) {
			o, got := parseArgs(c.args, func() string { return "" })
			if got != c.want {
				t.Fatalf("outcome %d, want %d", got, c.want)
			}
			code, stdout, stderr, fl := runNoBind(c.args)
			switch c.want {
			case outcomeRun:
				if o.listen != c.listen || o.port != c.port || o.upstream != c.upstream ||
					!reflect.DeepEqual(append([]string{}, o.hosts...), c.hosts) {
					t.Errorf("parsed listen=%q port=%d upstream=%q hosts=%q", o.listen, o.port, o.upstream, o.hosts)
				}
				if code != 1 || stdout != "" || stderr != "INFO writes off\nERROR listen failed\n" {
					t.Errorf("run = %d %q %q", code, stdout, stderr)
				}
				if fl.network != "tcp4" || fl.address != net.JoinHostPort(c.listen, itoa(c.port)) {
					t.Errorf("listen(%q, %q)", fl.network, fl.address)
				}
			case outcomeHelp:
				if code != 0 || stdout != helpText || stderr != "" || fl.network != "" {
					t.Errorf("run = %d %q %q", code, stdout, stderr)
				}
			case outcomeInvalid:
				if code != 2 || stdout != "" || stderr != usageText+invalidText || fl.network != "" {
					t.Errorf("run = %d %q %q", code, stdout, stderr)
				}
			}
		})
	}
}

// TestArgsText pins the help and error bytes to Python 3.13 argparse output for prog
// "holyarrs-tv-proxy-go" at the default 80 columns.
func TestArgsText(t *testing.T) {
	const usage = "usage: holyarrs-tv-proxy-go [-h] --upstream UPSTREAM --listen LISTEN\n" +
		"                            --port PORT [--allow-host HOST:PORT]\n"
	if usageText != usage {
		t.Errorf("usage %q", usageText)
	}
	if invalidText != "Invalid arguments. See --help. A key is never accepted as an argument.\n" {
		t.Errorf("invalid %q", invalidText)
	}
	help := usage + "\nRun proxy.py on a chosen address, answering only to the named Host headers.\n\n" +
		"options:\n" +
		"  -h, --help            show this help message and exit\n" +
		"  --upstream UPSTREAM   HolyArrs base URL\n" +
		"  --listen LISTEN       address to bind\n" +
		"  --port PORT\n" +
		"  --allow-host HOST:PORT\n" +
		"                        extra Host header to accept; loopback is always\n" +
		"                        accepted\n"
	if helpText != help {
		t.Errorf("help %q", helpText)
	}
}

// generated returns a seeded corpus of argv lists that stress serve.py's grammar.
func generated(seed int64, n int) [][]string {
	r := rand.New(rand.NewSource(seed))
	opts := []string{"--upstream", "--listen", "--port", "--allow-host", "-h", "--help"}
	tokens := []string{
		"--", "-", "-x", "-hx", "-hh", "-h-", "-h=", "-h=x", "--help=", "--help=x", "--up", "--port5", "--upstream_",
		"--Port", "-5", "-1.5", "-.5", "-٣", "-5\n", "--x y", "-x y", "", " ", "x", testKey, "--key", "-p", "--allow",
		"--port=", "--upstream=", "--listen=-", "--allow-host=--",
	}
	ups := []string{"http://h", "http://h:1", "https://x.example/p", "http://[::1]:80/", "http://u@h", "http://h:0",
		"http://h:99999", "ftp://h", "http://h/?q", "http://h/#f", "http://h/ä", "http:/h", "http://", "http://h:-1",
		"HTTP://H", "http://h:+5", "http://h: 5", "http://h:65535", "http://h:080", "http://[::1", "http://h\\x",
		"https://h:443/a/b/", "http://1.2.3.4", "http:h", "//h", "http://:80", "http://h:", "http://h%41",
		"http://[fe80::1%25en0]/", "http://h_h", "http://h/a b", "https://h.example:8443"}
	ports := []string{"0", "1", "65535", "65536", "-1", "+5", " 7 ", "0_1", "1__0", "_1", "1_", "٣", "５", "1e3", "0x10",
		"\t9\n", "", "00080", "5410", "-0", "+0", "1 2", "\x1c3", "3 ", "99999999999999999999", "٣_٣", "+", "-"}
	pick := func(s []string) string { return s[r.Intn(len(s))] }
	value := func(opt string) string {
		switch opt {
		case "--upstream":
			return pick(ups)
		case "--port":
			return pick(ports)
		}
		return pick(append(tokens, "127.0.0.1", "0.0.0.0", "localhost", "a.local:5410"))
	}
	var out [][]string
	for len(out) < n {
		var argv []string
		if r.Intn(3) > 0 {
			argv = []string{"--upstream", pick(ups[:3]), "--listen", "127.0.0.1", "--port", pick(ports[:3])}
		}
		for k := r.Intn(5); k > 0; k-- {
			switch r.Intn(4) {
			case 0:
				argv = append(argv, pick(tokens))
			case 1:
				o := pick(opts)
				argv = append(argv, o, value(o))
			case 2:
				o := pick(opts[:4])
				argv = append(argv, o+"="+value(o))
			default:
				o := pick(opts)
				argv = append(argv, o)
			}
		}
		if len(argv) > 0 && r.Intn(4) == 0 {
			i, j := r.Intn(len(argv)), r.Intn(len(argv))
			argv[i], argv[j] = argv[j], argv[i]
		}
		out = append(out, argv)
	}
	return out
}

// stricterList is divergence D1: upstream URLs serve.py's upstream_url accepts but
// server.Wire (internal/upstream parseBase, internal/media/transport) refuses. The process
// therefore exits 2 before binding, where Python would start. Every entry is checked
// against the oracle so the list cannot go stale. No URL is accepted by Go and refused by
// Python (any such case fails TestArgsMatchPython).
var stricterList = []string{"http://h%41", "http://h\\x", "http://h:", "http://[fe80::1%25en0]/"}

var stricterUpstream = func() map[string]bool {
	m := map[string]bool{}
	for _, u := range stricterList {
		m[u] = true
	}
	return m
}()

func stricterIndex(u string) int {
	for i, v := range stricterList {
		if v == u {
			return i
		}
	}
	return -1
}

func hasStricterUpstream(argv []string) bool {
	for i, a := range argv {
		if v, ok := strings.CutPrefix(a, "--upstream="); ok && stricterUpstream[v] {
			return true
		}
		if a == "--upstream" && i+1 < len(argv) && stricterUpstream[argv[i+1]] {
			return true
		}
	}
	return false
}

type oracleResult struct {
	Code     *int     `json:"code"`
	Stdout   string   `json:"stdout"`
	Stderr   string   `json:"stderr"`
	Upstream string   `json:"upstream"`
	Listen   string   `json:"listen"`
	Port     int      `json:"port"`
	Hosts    []string `json:"hosts"`
}

// TestArgsMatchPython runs serve.py's real parser (Python 3.13, the Pi's version) on the
// table plus a seeded corpus and requires identical outcomes, values and output bytes.
// Set HOLYARRS_ORACLE_PYTHON to a Python 3.13 interpreter; it is skipped otherwise.
func TestArgsMatchPython(t *testing.T) {
	py := os.Getenv("HOLYARRS_ORACLE_PYTHON")
	if py == "" {
		t.Skip("HOLYARRS_ORACLE_PYTHON not set")
	}
	pkg := os.Getenv("HOLYARRS_PY_PACKAGE") // the read-only Python package; default: this repo's
	if pkg == "" {
		pkg = "../../../holyarrs-tv-proxy"
	}
	pkg, err := filepath.Abs(pkg)
	if err != nil {
		t.Fatal(err)
	}
	var cases [][]string
	for _, c := range argCases {
		cases = append(cases, c.args)
	}
	cases = append(cases, generated(1, 3000)...)
	cases = append(cases, generated(2, 3000)...)
	if extra := os.Getenv("HOLYARRS_ARGV_CORPUS"); extra != "" { // JSON list of argv lists, e.g. fuzz finds
		b, err := os.ReadFile(extra)
		if err != nil {
			t.Fatal(err)
		}
		var more [][]string
		if err := json.Unmarshal(b, &more); err != nil {
			t.Fatal(err)
		}
		cases = append(cases, more...)
	}
	for _, u := range stricterList {
		cases = append(cases, []string{"--upstream", u, "--listen", "127.0.0.1", "--port", "1"})
	}
	in, _ := json.Marshal(cases)
	cmd := exec.Command(py, "-I", "-B", "testdata/argv_oracle.py", pkg)
	cmd.Env = []string{"COLUMNS=80"}
	cmd.Stdin = bytes.NewReader(in)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("oracle: %v\n%s", err, stderr.String())
	}
	var want []oracleResult
	if err := json.Unmarshal(raw, &want); err != nil || len(want) != len(cases) {
		t.Fatalf("oracle output: %v (%d results)", err, len(want))
	}
	counts := map[string]int{}
	for i, argv := range cases {
		w := want[i]
		o, got := parseArgs(argv, func() string { return "" })
		code, stdout, stderrS, _ := runNoBind(argv)
		if got == outcomeInvalid && (w.Code == nil || *w.Code == 0) && hasStricterUpstream(argv) {
			// D1: server.Wire refuses an upstream Python accepts. Fail-closed, before any bind.
			counts["D1"]++
			if code != 2 || stdout != "" || stderrS != usageText+invalidText {
				t.Errorf("argv %q: D1 run = %d %q %q", argv, code, stdout, stderrS)
			}
			continue
		}
		switch {
		case w.Code == nil:
			counts["run"]++
			if got != outcomeRun || o.upstream != w.Upstream || o.listen != w.Listen || o.port != w.Port ||
				!reflect.DeepEqual(append([]string{}, o.hosts...), append([]string{}, w.Hosts...)) || code != 1 {
				t.Errorf("argv %q: go outcome %d listen=%q port=%d up=%q hosts=%q code=%d; python %+v",
					argv, got, o.listen, o.port, o.upstream, o.hosts, code, w)
			}
		case *w.Code == 0:
			counts["help"]++
			if got != outcomeHelp || code != 0 || stdout != w.Stdout || stderrS != w.Stderr {
				t.Errorf("argv %q: go outcome %d code %d; python help", argv, got, code)
			}
		default:
			counts["invalid"]++
			if got != outcomeInvalid || code != *w.Code || stdout != w.Stdout || stderrS != w.Stderr {
				t.Errorf("argv %q: go outcome %d code %d stderr %q; python %d %q", argv, got, code, stderrS, *w.Code, w.Stderr)
			}
		}
	}
	t.Logf("compared %d argv lists with Python: %v", len(cases), counts)
	for u := range stricterUpstream {
		i := len(cases) - len(stricterUpstream) + stricterIndex(u)
		if w := want[i]; w.Code != nil || w.Upstream != u {
			t.Errorf("D1 %q: python no longer accepts it: %+v", u, w)
		}
	}
	if counts["run"] < 200 || counts["help"] < 200 || counts["invalid"] < 200 {
		t.Errorf("corpus too thin: %v", counts)
	}
}

// FuzzArgs: whatever argv is given, the process writes only fixed texts. With listen
// refused, the only outputs are help (0), the usage error (2) or "listen failed" (1).
func FuzzArgs(f *testing.F) {
	for _, c := range argCases {
		f.Add(strings.Join(c.args, "\x00"))
	}
	for _, argv := range generated(3, 200) {
		f.Add(strings.Join(argv, "\x00"))
	}
	f.Fuzz(func(t *testing.T, joined string) {
		var argv []string
		if joined != "" {
			argv = strings.Split(joined, "\x00")
		}
		o, got := parseArgs(argv, func() string { return "" })
		code, stdout, stderr, fl := runNoBind(argv)
		switch {
		case code == 0 && got == outcomeHelp && stdout == helpText && stderr == "" && fl.network == "":
		case code == 2 && got == outcomeInvalid && stdout == "" && stderr == usageText+invalidText && fl.network == "":
		case code == 1 && got == outcomeRun && stdout == "" && stderr == "INFO writes off\nERROR listen failed\n" &&
			fl.network == "tcp4" && fl.address == net.JoinHostPort(o.listen, itoa(o.port)) &&
			o.port >= 0 && o.port <= 65535:
		default:
			t.Fatalf("argv %q: outcome %d code %d stdout %q stderr %q listen %q %q", argv, got, code, stdout, stderr,
				fl.network, fl.address)
		}
	})
}
