package views

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// downloads.v2 write-rollout extensions: attention_count and per-row actions.

func actsRow(id int64, kind, phase string, extra map[string]any) map[string]any {
	r := map[string]any{"id": id, "kind": kind, "phase": phase, "title": "Row " + kind, "title_id": 7}
	for k, v := range extra {
		r[k] = v
	}
	return r
}

func actsParts(t *testing.T, rows ...map[string]any) map[string]Part {
	t.Helper()
	b, err := json.Marshal(map[string]any{"downloads": rows})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	ids := func(n int64) string { return "dl-" + strings.Repeat("0", 15) + string(rune('0'+n%10)) }
	at := time.Date(2026, 12, 5, 20, 15, 0, 0, time.UTC)
	return map[string]Part{
		downloadsViewName:    {Fetched: at, Value: DownloadsLiveSpecs(ids)[0].Parse(raw)},
		downloadsTitlesName:  {Fetched: at, Value: &DownloadPosters{ByTitle: map[int64]string{}}},
		downloadsClientsName: {Fetched: at, Value: &DownloadFree{}},
	}
}

func allowAll(string) bool { return true }

func itemActions(t *testing.T, r *DownloadsResponse) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, g := range r.Groups {
		for _, it := range g.Items {
			if it.Actions == nil {
				t.Fatalf("item %s has no actions while writes are on", it.ID)
			}
			out[it.ID] = *it.Actions
		}
	}
	return out
}

// Day one (G-04, G-05 open, every probe allowed): the contract's listed sets.
func TestDownloadActionsDayOne(t *testing.T) {
	act := map[string]any{"can_act": true}
	parts := actsParts(t,
		actsRow(1, "movie", "downloading", act),
		actsRow(2, "movie", "stalled", act),
		actsRow(3, "movie", "waiting", act),
		actsRow(4, "movie", "paused", act),
		actsRow(5, "movie", "importing", act),
		actsRow(6, "movie", "failed", act),
		actsRow(7, "show", "needs_a_decision", map[string]any{"can_act": true,
			"episodes": []any{map[string]any{"slot_id": 41, "season": 1, "episode": 2}}}),
		actsRow(8, "movie", "done", act),
	)
	r, body, err := BuildDownloadsActs("all", parts, allowAll)
	if err != nil {
		t.Fatal(err)
	}
	got := itemActions(t, r)
	want := map[string][]string{
		"dl-0000000000000001": {"pause", "search", "cancel"},
		"dl-0000000000000002": {"pause", "search", "cancel"},
		"dl-0000000000000003": {"pause", "cancel"},
		"dl-0000000000000004": {"resume", "cancel"},
		"dl-0000000000000005": {},
		"dl-0000000000000006": {"search", "remove"},
		"dl-0000000000000007": {"choose", "remove"},
		"dl-0000000000000008": {"remove"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("actions\n got %v\nwant %v", got, want)
	}
	if r.AttentionCount == nil || *r.AttentionCount != 2 {
		t.Fatalf("attention_count %v, want 2", r.AttentionCount)
	}
	// [] is sent for a read-only row, never omitted.
	if !strings.Contains(string(body), `"actions":[]`) || !strings.Contains(string(body), `"attention_count":2`) {
		t.Fatalf("body lacks [] actions or attention_count: %s", body)
	}
}

// Writes off: no attention_count and no actions anywhere: the read-only page, byte-identical to
// the existing answer.
func TestDownloadActionsWritesOff(t *testing.T) {
	parts := actsParts(t, actsRow(1, "movie", "failed", map[string]any{"can_act": true}))
	_, off, err := BuildDownloadsActs("all", parts, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, plain, err := BuildDownloads("all", parts)
	if err != nil {
		t.Fatal(err)
	}
	if string(off) != string(plain) {
		t.Fatalf("writes-off answer differs from the read answer:\n%s\n%s", off, plain)
	}
	if strings.Contains(string(off), "actions") || strings.Contains(string(off), "attention_count") {
		t.Fatalf("writes-off answer carries write fields: %s", off)
	}
}

// Each condition of the contract's table, one at a time.
func TestDownloadActionConditions(t *testing.T) {
	only := func(entries ...string) func(string) bool {
		return func(e string) bool {
			for _, x := range entries {
				if x == e {
					return true
				}
			}
			return false
		}
	}
	slot := []any{map[string]any{"slot_id": 41}}
	cases := []struct {
		name    string
		row     map[string]any
		allowed func(string) bool
		want    []string
	}{
		{"cannot act", actsRow(1, "movie", "downloading", nil), allowAll, []string{}},
		{"client locked", actsRow(1, "movie", "downloading", map[string]any{"can_act": true, "client_locked": true}),
			allowAll, []string{"search"}},
		{"downloader gone", actsRow(1, "movie", "paused", map[string]any{"can_act": true, "downloader_gone": true,
			"client_locked": true}), allowAll, []string{}},
		{"gone, failed", actsRow(1, "movie", "failed", map[string]any{"can_act": true, "downloader_gone": true,
			"client_locked": true}), allowAll, []string{"search", "remove"}},
		{"pause probe only", actsRow(1, "movie", "downloading", map[string]any{"can_act": true}),
			only("downloads.pause"), []string{"pause"}},
		{"resume probe", actsRow(1, "movie", "paused", map[string]any{"can_act": true}),
			only("downloads.pause"), []string{}},
		{"cancel probe", actsRow(1, "movie", "waiting", map[string]any{"can_act": true}),
			only("downloads.cancel"), []string{"cancel"}},
		{"remove probe", actsRow(1, "movie", "done", map[string]any{"can_act": true}),
			only("downloads.cancel"), []string{}},
		{"search probe", actsRow(1, "movie", "failed", map[string]any{"can_act": true}),
			only("downloads.search.active_or_failed"), []string{"search"}},
		{"choose needs pick probe", actsRow(1, "show", "needs_a_decision", map[string]any{"can_act": true,
			"episodes": slot}), only("downloads.remove"), []string{"remove"}},
		{"choose needs one slot", actsRow(1, "show", "needs_a_decision", map[string]any{"can_act": true,
			"episodes": []any{map[string]any{"slot_id": 41}, map[string]any{"slot_id": 42}}}), allowAll,
			[]string{"remove"}},
		{"same slot twice is one", actsRow(1, "show", "needs_a_decision", map[string]any{
			"episodes": []any{map[string]any{"slot_id": 41}, map[string]any{"slot_id": 41}}}), allowAll,
			[]string{"choose"}},
		// A movie row carries no slot id in the downloads view: choose cannot be listed.
		{"movie review has no slot", actsRow(1, "movie", "needs_a_decision", map[string]any{"can_act": true}),
			allowAll, []string{"remove"}},
		{"bad slot ids", actsRow(1, "show", "needs_a_decision", map[string]any{
			"episodes": []any{map[string]any{"slot_id": 0}, map[string]any{"slot_id": "41"}}}), allowAll, []string{}},
		{"can_act not a bool", actsRow(1, "movie", "failed", map[string]any{"can_act": "true"}), allowAll, []string{}},
		{"nothing allowed", actsRow(1, "movie", "downloading", map[string]any{"can_act": true}),
			func(string) bool { return false }, []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, _, err := BuildDownloadsActs("all", actsParts(t, c.row), c.allowed)
			if err != nil {
				t.Fatal(err)
			}
			got := itemActions(t, r)["dl-0000000000000001"]
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

// attention_count counts failed and Review rows of both kinds, whatever the type filter.
func TestDownloadAttentionCountIgnoresType(t *testing.T) {
	parts := actsParts(t,
		actsRow(1, "movie", "failed", nil),
		actsRow(2, "show", "needs_a_decision", nil),
		actsRow(3, "show", "import_refused", nil),
		actsRow(4, "movie", "downloading", nil),
		actsRow(5, "movie", "failed", map[string]any{"replaced": true}), // done, not attention
	)
	for _, kind := range []string{"all", "movies", "shows"} {
		r, _, err := BuildDownloadsActs(kind, parts, allowAll)
		if err != nil {
			t.Fatal(err)
		}
		if r.AttentionCount == nil || *r.AttentionCount != 3 {
			t.Fatalf("%s: attention_count %v, want 3", kind, r.AttentionCount)
		}
	}
}

// The new private row fields never reach the encoding.
func TestDownloadActionsPrivacy(t *testing.T) {
	parts := actsParts(t, actsRow(1, "show", "needs_a_decision", map[string]any{"can_act": true,
		"episodes": []any{map[string]any{"slot_id": 987654}}, "client_locked": false, "downloader_gone": false}))
	_, body, err := BuildDownloadsActs("all", parts, allowAll)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"987654", "slot", "can_act", "locked", "gone", "title_id"} {
		if strings.Contains(string(body), bad) {
			t.Fatalf("body leaks %q: %s", bad, body)
		}
	}
}

// A row whose handle cannot be issued (the id map refused it) is left out, never sent without an id.
func TestDownloadRowWithoutHandleIsDropped(t *testing.T) {
	ids := func(n int64) string {
		if n == 2 {
			return ""
		}
		return "dl-000000000000000" + string(rune('0'+n))
	}
	raw := map[string]any{"downloads": []any{
		map[string]any{"id": json.Number("1"), "kind": "movie", "phase": "waiting", "title": "A"},
		map[string]any{"id": json.Number("2"), "kind": "movie", "phase": "waiting", "title": "B"},
	}}
	got := parseDownloadView(ids, raw)
	if len(got.Rows) != 1 || got.Rows[0].Item.Title != "A" {
		t.Fatalf("rows %+v", got.Rows)
	}
}
