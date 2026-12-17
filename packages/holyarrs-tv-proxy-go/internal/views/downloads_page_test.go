package views

import (
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"
)

// dlLoader answers from a fixture scenario, records each call's names and paths, and leaves out
// the names in drop.
type dlLoader struct {
	mu    sync.Mutex
	t     testing.TB
	files map[string]string
	drop  map[string]bool
	calls [][]string
	stale bool
}

func (l *dlLoader) load(specs []Spec) map[string]Part {
	out := map[string]Part{}
	var call []string
	for _, s := range specs {
		call = append(call, s.Name+" "+s.Path)
		if l.drop[s.Name] {
			continue
		}
		if v := s.Parse(dlFixture(l.t, l.files[s.Name])); v != nil {
			out[s.Name] = Part{Fetched: dlNow, Value: v, Stale: l.stale}
		}
	}
	l.mu.Lock()
	l.calls = append(l.calls, call)
	l.mu.Unlock()
	return out
}

func dlLoaders(t testing.TB, scenario string, drop ...string) (live, slow *dlLoader) {
	files := map[string]string{downloadsViewName: "view_" + scenario + ".json",
		downloadsTitlesName: "titles_" + scenario + ".json", downloadsClientsName: "clients.json"}
	dropped := map[string]bool{}
	for _, d := range drop {
		dropped[d] = true
	}
	return &dlLoader{t: t, files: files, drop: dropped}, &dlLoader{t: t, files: files, drop: dropped}
}

func TestDownloadsPageReadsBothPartitions(t *testing.T) {
	ids := NewDownloadIDs([]byte(dlKey))
	live, slow := dlLoaders(t, "mixed")
	r, body, err := DownloadsPage("all", ids, live.load, slow.load)
	if err != nil {
		t.Fatal(err)
	}
	want, wantBody, _ := BuildDownloads("all", dlParts(t, "mixed"))
	if !reflect.DeepEqual(r, want) || string(body) != string(wantBody) {
		t.Errorf("page differs from the builder:\n%s\n%s", body, wantBody)
	}
	if !reflect.DeepEqual(live.calls, [][]string{{"downloads view /api/v1/downloads/view?limit=100&outside_limit=1"}}) {
		t.Errorf("live calls = %q", live.calls)
	}
	if !reflect.DeepEqual(slow.calls, [][]string{{"downloads titles /api/v1/titles?brief=1",
		"downloads clients /api/v1/downloads/clients"}}) {
		t.Errorf("slow calls = %q", slow.calls)
	}
	if !r.NoStore() || !r.CORS() {
		t.Error("a downloads answer must be no-store and readable by Origin null")
	}
}

func TestDownloadsPageMissingAndPartial(t *testing.T) {
	ids := NewDownloadIDs([]byte(dlKey))
	live, slow := dlLoaders(t, "mixed", downloadsViewName)
	if _, _, err := DownloadsPage("all", ids, live.load, slow.load); !errors.Is(err, ErrUnavailable) {
		t.Errorf("no view: %v", err)
	}
	if len(slow.calls) != 1 {
		t.Errorf("the slow parts are asked for even when the view is missing (as Python): %q", slow.calls)
	}
	live, slow = dlLoaders(t, "mixed", downloadsTitlesName, downloadsClientsName)
	r, _, err := DownloadsPage("shows", ids, live.load, slow.load)
	if err != nil || r.Source != "partial" || r.Type != "shows" {
		t.Errorf("no slow parts: %v %+v", err, r)
	}
	live, slow = dlLoaders(t, "mixed")
	live.stale = true
	if r, _, _ := DownloadsPage("all", ids, live.load, slow.load); r.Source != "stale" {
		t.Errorf("stale view: %s", r.Source)
	}
}

func TestDownloadsPageRefusesBeforeLoading(t *testing.T) {
	ids := NewDownloadIDs([]byte(dlKey))
	live, slow := dlLoaders(t, "mixed")
	if _, _, err := DownloadsPage("music", ids, live.load, slow.load); !errors.Is(err, ErrBadType) {
		t.Errorf("music: %v", err)
	}
	if _, _, err := DownloadsPage("all", nil, live.load, slow.load); !errors.Is(err, ErrNoDownloadIDs) {
		t.Errorf("no ids: %v", err)
	}
	if _, _, err := DownloadsPage("all", ids, nil, slow.load); !errors.Is(err, ErrNoDownloadLoader) {
		t.Errorf("no live loader: %v", err)
	}
	if _, _, err := DownloadsPage("all", ids, live.load, nil); !errors.Is(err, ErrNoDownloadLoader) {
		t.Errorf("no slow loader: %v", err)
	}
	if len(live.calls)+len(slow.calls) != 0 {
		t.Errorf("loaded before refusing: %q %q", live.calls, slow.calls)
	}
}

// The two partitions are read together, as Python's thread pool does: the live read does not wait
// for the slow one.
func TestDownloadsPageReadsThePartitionsTogether(t *testing.T) {
	ids := NewDownloadIDs([]byte(dlKey))
	live, slow := dlLoaders(t, "mixed")
	liveStarted := make(chan struct{})
	slowLoad := func(specs []Spec) map[string]Part {
		select {
		case <-liveStarted:
		case <-time.After(2 * time.Second):
			t.Error("the slow read blocked the live read")
		}
		return slow.load(specs)
	}
	liveLoad := func(specs []Spec) map[string]Part {
		close(liveStarted)
		return live.load(specs)
	}
	r, _, err := DownloadsPage("all", ids, liveLoad, slowLoad)
	if err != nil || r.Source != "live" {
		t.Errorf("%v %+v", err, r)
	}
}
