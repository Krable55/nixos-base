package capability

import (
	"bufio"
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

var probeKeys = []string{
	"POST /api/v1/hidden", "POST /api/v1/titles", "POST /api/v1/asks", "PUT /api/v1/metadata/movie/0/follow",
}

func TestProbeStatusClassification(t *testing.T) {
	cases := map[int]Reason{
		401: ReasonProbeDenied, 403: ReasonProbeDenied,
		// 404 is not an after-gate answer for these probes: the mux (no such route) and the
		// Kid gate both answer 404 before accounts.Gate. Everything but 400 is unknown.
		404: ReasonProbeUnknown, 405: ReasonProbeUnknown, 409: ReasonProbeUnknown, 429: ReasonProbeUnknown,
		200: ReasonProbeUnknown, 201: ReasonProbeUnknown, 202: ReasonProbeUnknown, 204: ReasonProbeUnknown,
		302: ReasonProbeUnknown, 413: ReasonProbeUnknown, 500: ReasonProbeUnknown, 502: ReasonProbeUnknown, 503: ReasonProbeUnknown,
	}
	me := ok200(encode(t, meBody(nil)))
	for _, target := range probeKeys {
		for status, want := range cases {
			t.Run(target+"/"+itoa(status), func(t *testing.T) {
				rt := &fakeRT{next: routed(me, func(k string) reply {
					if k == target {
						return reply{status: status, body: []byte(`{"error":"` + testName + `","part":"movies"}`)}
					}
					return probe400
				})}
				res := newEval(t, rt, time.Second).Evaluate(context.Background())
				if res.Allowed() || res.Reason() != want || len(res.IDs()) != 0 {
					t.Fatalf("Allowed=%v Reason=%q, want denied %q", res.Allowed(), res.Reason(), want)
				}
				// No probe after the first one that is not allowed, and none repeated.
				reqs := rt.requests()
				last := reqs[len(reqs)-1]
				if last.method+" "+last.path != target {
					t.Fatalf("probing went on after %s: %+v", target, reqs)
				}
				seen := map[string]bool{}
				for _, r := range reqs {
					k := r.method + " " + r.path
					if seen[k] {
						t.Fatalf("%s sent twice", k)
					}
					seen[k] = true
				}
			})
		}
	}
}

func TestProbeTransportFailures(t *testing.T) {
	me := ok200(encode(t, meBody(nil)))
	cases := map[string]struct {
		r    reply
		want Reason
	}{
		"transport error": {reply{err: errTransport}, ReasonUpstreamUnavailable},
		"timeout":         {reply{block: true}, ReasonUpstreamTimeout},
		"oversized":       {reply{status: 400, body: make([]byte, 16*1024+1)}, ReasonUpstreamUnavailable},
		"length lie":      {reply{status: 400, body: []byte(`{}`), length: 50}, ReasonUpstreamUnavailable},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			rt := &fakeRT{next: routed(me, func(k string) reply {
				if k == "POST /api/v1/asks" {
					return c.r
				}
				return probe400
			})}
			res := newEval(t, rt, 100*time.Millisecond).Evaluate(context.Background())
			if res.Allowed() || res.Reason() != c.want {
				t.Fatalf("Reason=%q, want %q", res.Reason(), c.want)
			}
		})
	}
}

// The cheap /auth/me gate refuses before any write probe is sent.
func TestNoProbeAfterCheapGateDenies(t *testing.T) {
	cases := map[string]func(m map[string]any){
		"member":           func(m map[string]any) { m["role"] = "member"; m["perms"] = []string{"ask", "manage_library"} },
		"admin no ask":     func(m map[string]any) { m["role"] = "admin"; m["perms"] = []string{"manage_library"} },
		"scope sent short": func(m map[string]any) { m["api_key_scope"] = []string{"read", "write"} },
		"two factor":       func(m map[string]any) { m["must_two_factor"] = true },
		"session":          func(m map[string]any) { m["via"] = "session" },
		"unknown field":    func(m map[string]any) { m["extra"] = 1 },
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			rt := &fakeRT{next: routed(ok200(encode(t, meBody(edit))), nil)}
			res := newEval(t, rt, time.Second).Evaluate(context.Background())
			if res.Allowed() || rt.count() != 1 {
				t.Fatalf("Reason=%q requests=%d, want denied after /auth/me only", res.Reason(), rt.count())
			}
		})
	}
	rt := &fakeRT{next: routed(reply{status: 403}, nil)}
	if res := newEval(t, rt, time.Second).Evaluate(context.Background()); res.Reason() != ReasonUpstreamStatus || rt.count() != 1 {
		t.Fatalf("/auth/me 403: Reason=%q requests=%d", res.Reason(), rt.count())
	}
}

func TestProbeFailureCachedNoRetry(t *testing.T) {
	calls := 0
	rt := &fakeRT{next: routed(ok200(encode(t, meBody(nil))), func(k string) reply {
		if k == "POST /api/v1/titles" {
			calls++
			if calls == 1 {
				return reply{status: 503}
			}
		}
		return probe400
	})}
	e := newEval(t, rt, time.Second)
	for i := 0; i < 4; i++ {
		if r := e.Evaluate(context.Background()); r.Allowed() || r.Reason() != ReasonProbeUnknown {
			t.Fatalf("call %d: Reason=%q", i, r.Reason())
		}
	}
	if calls != 1 || rt.count() != 3 {
		t.Fatalf("titles probes=%d requests=%d, want 1 and 3", calls, rt.count())
	}
}

func TestProbeCancelBetweenProbes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	rt := &fakeRT{next: routed(ok200(encode(t, meBody(nil))), func(k string) reply {
		if k == "POST /api/v1/hidden" {
			cancel()
		}
		return probe400
	})}
	res := newEval(t, rt, time.Second).Evaluate(ctx)
	if res.Allowed() || res.Reason() != ReasonCanceled {
		t.Fatalf("Reason=%q", res.Reason())
	}
	if rt.count() > 3 {
		t.Fatalf("kept probing after cancel: %d", rt.count())
	}
}

func TestZeroWriteKeyFailsClosed(t *testing.T) {
	rt := &fakeRT{next: routed(ok200(encode(t, meBody(nil))), nil)}
	res := New(newClient(t, rt, time.Second), writeKeyZero()).Evaluate(context.Background())
	if res.Allowed() || res.Reason() != ReasonUpstreamUnavailable || rt.count() != 1 {
		t.Fatalf("Reason=%q requests=%d", res.Reason(), rt.count())
	}
}

// Proof that four probes cover the rollout: accounts.Gate decides an api_key request from
// the route's (permission, scope) pair alone (MustTwoFactor and via are fixed per key, read
// from /auth/me; needsRecentLocal is false for api_key; alsoScopes only names the hands-off
// route), so every route sharing a pair gets the same gate answer. Every write route of the
// rollout falls in one of four pairs, one probe each; every read route needs the read scope,
// which a 200 from /auth/me (itself a read-scope route) proves.
func TestProbesCoverEveryRolloutGateClass(t *testing.T) {
	gate := gateTable(t)
	if len(gateProbes) != 4 {
		t.Fatalf("%d probes", len(gateProbes))
	}
	probeClass := map[[2]string]bool{}
	for _, p := range gateProbes {
		key := p.route.method + " " + p.route.pattern
		want, ok := gate[key]
		if !ok || want != [2]string{p.route.perm, p.route.scope} {
			t.Fatalf("probe %s: route %s not %v in the upstream gate table", p.path, key, want)
		}
		if !patternMatches(p.route.pattern, p.path) || p.route.method != p.method {
			t.Fatalf("probe %s %s does not hit %s", p.method, p.path, key)
		}
		probeClass[[2]string{p.route.perm, p.route.scope}] = true
	}
	if gate["GET "+ProbePath][1] != scopeRead {
		t.Fatal("/auth/me is not a read-scope route")
	}
	for _, id := range wantIDs {
		for _, r := range requirements[id] {
			if r.method == "GET" {
				if r.scope != scopeRead {
					t.Fatalf("%s: read %s needs %s, not read", id, r.pattern, r.scope)
				}
				continue
			}
			if !probeClass[[2]string{r.perm, r.scope}] {
				t.Fatalf("%s: write %s %s (%s/%s) has no probe of its class", id, r.method, r.pattern, r.perm, r.scope)
			}
		}
	}
}

// Each probe is one of upstream-map.v2.json's listed probes and cannot act on a row: its
// body is empty or "{}", and its 7e27952 handler answers 400 for it before any write
// (hidden: checkHide kind; titles: id ""; asks: id ""; follow: tmdbIDOK("0")).
func TestProbesAreMapProbesAndNonMutating(t *testing.T) {
	mapProbes := map[string]string{
		"POST /api/v1/hidden":                 "{}",
		"POST /api/v1/titles":                 "{}",
		"POST /api/v1/asks":                   "{}",
		"PUT /api/v1/metadata/movie/0/follow": "",
	}
	for _, p := range gateProbes {
		body, ok := mapProbes[p.method+" "+p.path]
		if !ok || string(p.body) != body {
			t.Fatalf("probe %s %s %q is not an upstream-map probe", p.method, p.path, p.body)
		}
		if strings.ContainsAny(p.path, "?#") {
			t.Fatalf("probe %s has a query", p.path)
		}
	}
}

// The live 7e27952 run: for every key, the four probes give the full-map verdict, answer only
// 400 or 403, and no DB table changed.
func TestLiveUpstreamEvidence(t *testing.T) {
	f, err := os.Open("testdata/probes-7e27952.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var keys, allowed int
	var chosen, full string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(line, "KEY "):
			keys++
		case strings.HasPrefix(line, "chosen "):
			chosen = line
			for _, field := range strings.Fields(line)[2:] {
				st := field[strings.LastIndex(field, "=")+1:]
				if st != "400" && st != "403" {
					t.Fatalf("chosen probe answered %s: %s", st, line)
				}
			}
		case strings.HasPrefix(line, "map "):
			full = line
		case strings.HasPrefix(line, "changed tables:"):
			if line != "changed tables: []" {
				t.Fatalf("probes changed upstream state: %s", line)
			}
			cv := strings.Fields(chosen)[1]
			mv := strings.Fields(full)[1]
			if cv != mv {
				t.Fatalf("four-probe verdict %s differs from full map %s", cv, mv)
			}
			if cv == "allAllowed=true" {
				allowed++
			}
		}
	}
	if keys < 15 || allowed < 3 || allowed == keys {
		t.Fatalf("evidence too thin: %d keys, %d allowed", keys, allowed)
	}
}

func patternMatches(pattern, path string) bool {
	ps, xs := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(ps) != len(xs) {
		return false
	}
	for i := range ps {
		if strings.HasPrefix(ps[i], "{") {
			if xs[i] != "0" {
				return false
			}
			continue
		}
		if ps[i] != xs[i] {
			return false
		}
	}
	return true
}
