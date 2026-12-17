package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
)

// testdata/corpus.json is produced by .swarm/evidence/T5b/oracle.py from the unchanged Python
// media.Relay.open: python3 -I -B oracle.py <repo> testdata/corpus.json 1500
type pyCase struct {
	ID    int                   `json:"id"`
	URL   string                `json:"url"`
	Range *string               `json:"range"`
	DNS   map[string][][]string `json:"dns"`
	Hops  []string              `json:"hops"`
	Tags  []string              `json:"tags"`
	Py    struct {
		Outcome   []json.RawMessage `json:"outcome"`
		Resolved  []string          `json:"resolved"`
		Connected [][2]string       `json:"connected"`
		Requests  []pyRequest       `json:"requests"`
	} `json:"py"`
}

type pyRequest struct {
	Target, Host string
	Range        string // "<none>" when the request had no Range header
	Names        []string
}

func (r *pyRequest) UnmarshalJSON(b []byte) error {
	var raw [4]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	json.Unmarshal(raw[0], &r.Target)
	json.Unmarshal(raw[1], &r.Host)
	var rng *string
	json.Unmarshal(raw[2], &rng)
	r.Range = "<none>"
	if rng != nil {
		r.Range = *rng
	}
	return json.Unmarshal(raw[3], &r.Names)
}

type outcome struct {
	kind      string // ok, refused, resolve, error
	reason    string
	status    int
	headers   []string
	length    int64
	chunked   bool
	redirects int
}

func pyOutcome(c *pyCase) outcome {
	var kind string
	json.Unmarshal(c.Py.Outcome[0], &kind)
	o := outcome{kind: kind}
	switch kind {
	case "refused":
		json.Unmarshal(c.Py.Outcome[1], &o.reason)
	case "ok":
		json.Unmarshal(c.Py.Outcome[1], &o.status)
		var hs [][2]string
		json.Unmarshal(c.Py.Outcome[2], &hs)
		for _, h := range hs {
			o.headers = append(o.headers, strings.ToLower(h[0])+": "+h[1])
		}
		sort.Strings(o.headers)
		json.Unmarshal(c.Py.Outcome[3], &o.length)
		json.Unmarshal(c.Py.Outcome[4], &o.chunked)
		o.redirects = len(c.Py.Connected) - 1
	}
	return o
}

type goTrace struct {
	out       outcome
	resolved  []string
	connected [][2]string
	requests  []pyRequest
}

func replay(t *testing.T, c *pyCase) goTrace {
	w := newWorld(t)
	var mu sync.Mutex
	next := 0
	dispatch := func(s *Session) {
		mu.Lock()
		raw := "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"
		if next < len(c.Hops) {
			raw = c.Hops[next]
		}
		next++
		mu.Unlock()
		io.WriteString(s.W, raw)
	}
	calls := map[string]int{}
	w.dnsFunc = func(ctx context.Context, host string) ([]netip.Addr, error) {
		seq, ok := c.DNS[host]
		if !ok {
			return nil, errors.New("no such host")
		}
		i := min(calls[host], len(seq)-1)
		calls[host]++
		var out []netip.Addr
		for _, a := range seq[i] {
			parsed, err := netip.ParseAddr(a)
			if err != nil {
				parsed = netip.Addr{} // not an address at all
			}
			out = append(out, parsed)
		}
		return out, nil
	}
	for _, seq := range c.DNS {
		for _, answers := range seq {
			for _, a := range answers {
				if p, err := netip.ParseAddr(a); err == nil {
					w.origins[p] = dispatch
				}
			}
		}
	}
	rng := ""
	if c.Range != nil {
		rng = *c.Range
	}
	resp, err := w.client(t).Open(context.Background(), Request{URL: c.URL, Range: rng})
	var tr goTrace
	switch {
	case err == nil:
		tr.out = outcome{kind: "ok", status: resp.Status, length: resp.ContentLength, chunked: resp.Chunked, redirects: resp.Redirects}
		for name, vs := range resp.Header {
			for _, v := range vs {
				tr.out.headers = append(tr.out.headers, strings.ToLower(name)+": "+v)
			}
		}
		sort.Strings(tr.out.headers)
		resp.Body.Close()
	case errors.Is(err, ErrDestination):
		tr.out = outcome{kind: "refused", reason: "destination"}
	case errors.Is(err, ErrRedirects):
		tr.out = outcome{kind: "refused", reason: "redirects"}
	case errors.Is(err, ErrAddress):
		tr.out = outcome{kind: "refused", reason: "address"}
	case errors.Is(err, ErrNoAddress):
		tr.out = outcome{kind: "refused", reason: "no address"}
	case errors.Is(err, ErrResolve):
		tr.out = outcome{kind: "resolve"}
	case errors.Is(err, ErrResponse):
		tr.out = outcome{kind: "error"}
	default:
		tr.out = outcome{kind: "other:" + err.Error()}
	}
	w.shutdown()
	tr.resolved = w.Resolved
	for i, d := range w.Dialed {
		ap := netip.MustParseAddrPort(strings.TrimPrefix(d, "tcp "))
		sni := ""
		if i < len(w.Sessions) {
			sni = w.Sessions[i].SNI
		}
		tr.connected = append(tr.connected, [2]string{ap.Addr().String(), sni})
	}
	for _, s := range w.Sessions {
		if s.Request == "" {
			continue
		}
		lines := strings.Split(s.Request, "\r\n")
		r := pyRequest{Target: strings.Split(lines[0], " ")[1], Range: "<none>"}
		for _, l := range lines[1:] {
			if l == "" {
				continue
			}
			name, val, _ := strings.Cut(l, ": ")
			r.Names = append(r.Names, name)
			switch name {
			case "Host":
				r.Host = val
			case "Range":
				r.Range = val
			}
		}
		tr.requests = append(tr.requests, r)
	}
	return tr
}

// same compares by printed form, so a nil and an empty slice are equal.
func same(a, b any) bool { return fmt.Sprintf("%+v", a) == fmt.Sprintf("%+v", b) }

func prefixOf[T any](short, long []T) bool {
	return len(short) <= len(long) && same(short, long[:len(short)])
}

// Go may only be stricter than Python, only for these documented reasons, and only by refusing.
var deviationTags = map[string]string{
	"fragment":      "fragments are refused outright (Python ignores them)",
	"escape":        "a malformed percent escape is refused (Python passes it through)",
	"scheme-nohost": "https:path is refused (Python's urljoin resolves it)",
	"table":         "Go's special-purpose table is a superset of Python's ipaddress rules",
}

func TestMatchesProtectedPythonRelayOpen(t *testing.T) {
	raw, err := os.ReadFile("testdata/corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Python string   `json:"python"`
		Cases  []pyCase `json:"cases"`
	}
	if err := json.Unmarshal(raw, &corpus); err != nil {
		t.Fatal(err)
	}
	if len(corpus.Cases) < 1000 {
		t.Fatalf("corpus has only %d cases", len(corpus.Cases))
	}
	seen := map[string]int{}
	devs := map[string]int{}
	failures := 0
	for i := range corpus.Cases {
		c := &corpus.Cases[i]
		want := pyOutcome(c)
		got := replay(t, c)
		key := want.kind + ":" + want.reason
		if want.kind == "ok" && want.redirects > 0 {
			key = "ok-with-redirects"
		}
		seen[key]++
		if same(got.out, want) && same(got.resolved, c.Py.Resolved) && same(got.connected, c.Py.Connected) && same(got.requests, c.Py.Requests) {
			continue
		}
		// a divergence must be a documented tightening: tagged, Go refused, Go's trace a prefix of Python's
		tagged := ""
		for _, tag := range c.Tags {
			if _, ok := deviationTags[tag]; ok {
				tagged = tag
			}
		}
		goRefused := got.out.kind == "refused" && (got.out.reason == "destination" || got.out.reason == "address" || got.out.reason == "no address")
		shorter := len(got.resolved) < len(c.Py.Resolved) || len(got.connected) < len(c.Py.Connected) || len(got.requests) < len(c.Py.Requests)
		// a refusal on both sides may differ in reason alone when the address table is the cause
		reasonOnly := tagged == "table" && want.kind == "refused" && got.out.kind == "refused"
		if tagged == "" || !goRefused || !shorter && !reasonOnly || !prefixOf(got.resolved, c.Py.Resolved) ||
			!prefixOf(got.connected, c.Py.Connected) || !prefixOf(got.requests, c.Py.Requests) {
			t.Errorf("case %d (%q range=%v tags=%v) diverges beyond the documented deviations:\npython: %+v resolved=%v connected=%v requests=%v\ngo:     %+v resolved=%v connected=%v requests=%v",
				c.ID, c.URL, c.Range, c.Tags, want, c.Py.Resolved, c.Py.Connected, c.Py.Requests, got.out, got.resolved, got.connected, got.requests)
			if failures++; failures > 10 {
				t.FailNow()
			}
			continue
		}
		devs[tagged]++
	}
	// the corpus must exercise every class, or agreement means nothing
	for _, k := range []string{"ok:", "ok-with-redirects", "refused:destination", "refused:address", "refused:no address", "refused:redirects", "resolve:", "error:"} {
		if seen[k] < 10 {
			t.Errorf("only %d corpus cases of class %s", seen[k], k)
		}
	}
	for tag := range deviationTags {
		if devs[tag] == 0 {
			t.Errorf("no case documents the %q deviation", tag)
		}
	}
	t.Logf("python %s: %d cases, classes %v, documented deviations %v", corpus.Python, len(corpus.Cases), seen, devs)
}
