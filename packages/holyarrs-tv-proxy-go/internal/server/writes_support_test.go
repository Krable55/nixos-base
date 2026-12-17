package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Paired-write test support: a writes-on rig with a paired TV, the write contracts' error bodies
// and a poster that refills the write bucket first so rate limits stay out of the way.

var writeCodes = map[string]string{
	"bad_request":          errorBody("bad_request", "The request is not allowed.", false),
	"unpaired":             errorBody("unpaired", "Pair this TV to make changes.", false),
	"not_allowed":          errorBody("not_allowed", "This TV can't do that.", false),
	"not_found":            errorBody("not_found", "Not found.", false),
	"gone":                 errorBody("gone", "That is no longer available.", false),
	"conflict":             errorBody("conflict", "That changed. Refresh and try again.", false),
	"needs_force":          errorBody("needs_force", "That release can't be picked from the TV.", false),
	"already_in_library":   errorBody("already_in_library", "That is already in the library.", false),
	"folder_unavailable":   errorBody("folder_unavailable", "That library folder is unavailable.", false),
	"feature_off":          errorBody("feature_off", "That part of HolyArrs is off.", false),
	"ask_limit":            errorBody("ask_limit", "The ask limit is reached.", false),
	"rate_limited":         errorBody("rate_limited", "Too many changes. Try again shortly.", true),
	"unsupported":          errorBody("unsupported", "That is not supported.", false),
	"upstream_unavailable": errorBody("upstream_unavailable", "HolyArrs is temporarily unavailable.", true),
	"internal":             errorBody("internal", "The proxy failed.", false),
}

var codeStatus = map[string]int{
	"bad_request": 400, "unpaired": 401, "not_allowed": 403, "not_found": 404, "gone": 410, "conflict": 409,
	"needs_force": 409, "already_in_library": 409, "folder_unavailable": 409, "feature_off": 409,
	"ask_limit": 429, "rate_limited": 429, "unsupported": 501, "upstream_unavailable": 503, "internal": 500,
}

// writeRig is a rig with writes on, a capability reading a test can change, and a paired TV.
type writeRig struct {
	*rig
	clk    *stepClock
	tok    string
	denied map[string]bool
}

func newWriteRig(t *testing.T, edit ...func(*Config)) *writeRig {
	t.Helper()
	w := &writeRig{clk: &stepClock{}, denied: map[string]bool{}}
	edits := append([]func(*Config){w.clk.edit, func(c *Config) {
		c.Writes = true
		c.Allowed = func(entry string) bool { return !w.denied[entry] }
	}}, edit...)
	w.rig = newRigOn(t, spreadSources(t), edits...)
	w.tok = w.pairToken(w.clk)
	return w
}

// write posts body (a JSON object without pairing_token) to target with the TV's token, after
// refilling the write buckets.
func (w *writeRig) write(target, body string) *resp {
	w.t.Helper()
	w.clk.advance(11 * time.Second)
	return w.writeNow(target, body)
}

// writeNow posts without touching the clock.
func (w *writeRig) writeNow(target, body string) *resp {
	w.t.Helper()
	full := strings.TrimSuffix(body, "}")
	if full != "{" {
		full += ","
	}
	full += `"pairing_token":"` + w.tok + `"}`
	return w.post(target, textPlain, full, "Origin: null")
}

// wantCode checks a write refusal: status, the fixed body, no-store and the Origin null grant.
func wantCode(t *testing.T, got *resp, code string) {
	t.Helper()
	if got.status != codeStatus[code] || !sameJSON(got.body, []byte(writeCodes[code])) {
		t.Fatalf("got %d %s, want %s", got.status, got.body, code)
	}
	if got.header.Get("Cache-Control") != "no-store" || got.header.Get("Access-Control-Allow-Origin") != "null" {
		t.Fatalf("headers %q", got.head)
	}
}

// wantState checks a write success envelope and returns its state.
func wantState(t *testing.T, got *resp) map[string]any {
	t.Helper()
	if got.status != 200 || got.header.Get("Cache-Control") != "no-store" ||
		got.header.Get("Content-Type") != "application/json; charset=utf-8" {
		t.Fatalf("got %d %q %s", got.status, got.head, got.body)
	}
	var v struct {
		SchemaVersion int            `json:"schema_version"`
		OK            bool           `json:"ok"`
		State         map[string]any `json:"state"`
	}
	dec := json.NewDecoder(strings.NewReader(string(got.body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil || v.SchemaVersion != 2 || !v.OK || v.State == nil {
		t.Fatalf("envelope %v: %s", err, got.body)
	}
	if len(got.body) > 1024+64 {
		t.Fatalf("state over 1 KiB: %d", len(got.body))
	}
	return v.State
}

// wantSent checks the writes made upstream since mark.
func (w *writeRig) wantSent(t *testing.T, mark int, want ...sentCall) {
	t.Helper()
	got := w.up.sent()[mark:]
	if len(got) != len(want) {
		t.Fatalf("upstream writes %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].method != want[i].method || got[i].uri != want[i].uri || !sameBody(got[i].body, want[i].body) {
			t.Fatalf("upstream write %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// sameBody: both empty, or the same JSON value.
func sameBody(a, b string) bool {
	if a == "" || b == "" {
		return a == b
	}
	return sameJSON([]byte(a), []byte(b))
}

// noLeak fails if body holds any of the upstream values.
func noLeak(t *testing.T, body []byte, values ...string) {
	t.Helper()
	for _, v := range values {
		if strings.Contains(string(body), v) {
			t.Fatalf("answer leaks %q: %s", v, body)
		}
	}
}

func jsonReader(b []byte) *strings.Reader { return strings.NewReader(string(b)) }
