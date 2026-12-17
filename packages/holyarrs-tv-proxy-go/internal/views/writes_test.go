package views

import (
	"reflect"
	"testing"
)

// The Review plans exist even though downloads.v2 never lists keep or Review search while G-04 is
// open: they use the row's one slot and refuse a row without exactly one.
func TestDownloadPlanReview(t *testing.T) {
	review := DownloadRow{Item: DownloadItem{Stage: "decide"}, Slots: []int64{501}}
	p, result, ok := DownloadPlan("keep", 77, review)
	if !ok || result != "kept" || p.Entry != "downloads.keep" || p.Path != "/api/v1/needs-decision/501/decide" ||
		string(p.Body) != `{"action":"stop"}` || !reflect.DeepEqual(p.Success, []int{200}) {
		t.Fatalf("keep %+v %s %v", p, result, ok)
	}
	p, result, ok = DownloadPlan("search", 77, review)
	if !ok || result != "searching" || p.Entry != "downloads.search.review" || string(p.Body) != `{"action":"search"}` ||
		!reflect.DeepEqual(p.Success, []int{202}) {
		t.Fatalf("review search %+v %s %v", p, result, ok)
	}
	for _, row := range []DownloadRow{{Item: DownloadItem{Stage: "decide"}}, {Item: DownloadItem{Stage: "decide"}, Slots: []int64{1, 2}},
		{Item: DownloadItem{Stage: "failed"}, Slots: []int64{1}}} {
		if _, _, ok := DownloadPlan("keep", 77, row); ok {
			t.Fatalf("keep planned for %+v", row)
		}
	}
	for _, a := range []string{"retry", "choose", "go", ""} {
		if _, _, ok := DownloadPlan(a, 77, review); ok {
			t.Fatalf("%q planned", a)
		}
	}
	// Review rows list neither keep nor search (G-04), whatever the capability.
	review.CanAct = true
	if got := DownloadActions(review, func(string) bool { return true }); !reflect.DeepEqual(got, []string{"choose", "remove"}) {
		t.Fatalf("review actions %v", got)
	}
}

func TestWriteBodies(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{string(ReleaseSearchPlan(9, "", 0).Body), `{"choose":false}`},
		{string(ReleaseSearchPlan(9, "0", 0).Body), `{"choose":false,"season":0}`},
		{string(ReleaseSearchPlan(9, "", 5).Body), `{"choose":false,"slot_id":5}`},
		{string(PickPlan(1, 0).Body), `{"force":false}`},
		{string(PickPlan(1, 3).Body), `{"force":false,"slot_id":3}`},
		{string(BlockPlan(1).Body), `{"block_group":true}`},
		{string(HidePlan("movie", "5").Body), `{"kind":"movie","tmdb_id":"5"}`},
		{string(AskPlan("movie", "5", true).Body), `{"id":"tmdb:5","kind":"movie","follow":true}`},
	} {
		if c.got != c.want {
			t.Errorf("body %s, want %s", c.got, c.want)
		}
	}
	if NeverPlan(1).Body != nil || FollowPlan("show", "2", false).Method != "DELETE" || FollowPlan("show", "2", false).Body != nil {
		t.Fatal("never or unfollow sends a body")
	}
}

// DownloadActionEntries names every capability entry a download action's plan can use, whatever
// the row: a catalog refuses an action none of whose entries is allowed before it reads the row.
func TestDownloadActionEntriesCoverPlans(t *testing.T) {
	rows := []DownloadRow{
		{Item: DownloadItem{Stage: "active"}},
		{Item: DownloadItem{Stage: "decide"}, Slots: []int64{501}},
		{Item: DownloadItem{Stage: "decide"}, Slots: []int64{501, 502}},
		{Item: DownloadItem{Stage: "failed"}},
	}
	if len(DownloadActionEntries) != len(DownloadWriteActions) {
		t.Fatalf("entries for %d actions, want %d", len(DownloadActionEntries), len(DownloadWriteActions))
	}
	for action := range DownloadWriteActions {
		entries := map[string]bool{}
		for _, e := range DownloadActionEntries[action] {
			entries[e] = true
		}
		if len(entries) == 0 {
			t.Fatalf("%s: no entries", action)
		}
		for _, row := range rows {
			if plan, _, ok := DownloadPlan(action, 7, row); ok && !entries[plan.Entry] {
				t.Fatalf("%s on %+v plans %q, not in %v", action, row.Item, plan.Entry, DownloadActionEntries[action])
			}
		}
	}
}
