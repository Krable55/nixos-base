package catalog

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/views"
)

// Differential against the unchanged Python proxy (testdata/oracle.py): every scenario is replayed
// on a fresh Catalog with the same scripted upstream and clock; each request must give the same
// status, no-store flag, decoded body (download ids by first appearance), upstream calls and log
// lines (keyed digests as H). The corpus file is DIFF_CORPUS, or testdata/differential.json.gz.

type diffStep struct {
	Op      string   `json:"op"`
	Path    string   `json:"path"`
	Status  int      `json:"status"`
	Body    any      `json:"body"`
	Seconds float64  `json:"seconds"`
	Target  string   `json:"target"`
	NoStore bool     `json:"no_store"`
	Calls   []string `json:"calls"`
	Logs    []string `json:"logs"`
}

type diffCorpus struct {
	Seed      int          `json:"seed"`
	Python    string       `json:"python"`
	Scenarios [][]diffStep `json:"scenarios"`
}

var (
	digestRe = regexp.MustCompile(`\b[0-9a-f]{16}\b`)
	dlRe     = regexp.MustCompile(`^dl-[0-9a-f]{16}$`)
)

// normIDs replaces download ids by D<n>, in first-seen order of a walk with sorted keys.
func normIDs(v any, seen map[string]string) any {
	switch x := v.(type) {
	case string:
		if dlRe.MatchString(x) {
			if _, ok := seen[x]; !ok {
				seen[x] = fmt.Sprintf("D%d", len(seen))
			}
			return seen[x]
		}
		return x
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = normIDs(e, seen)
		}
		return out
	case map[string]any:
		keys := sortedKeys(x)
		out := make(map[string]any, len(x))
		for _, k := range keys {
			out[k] = normIDs(x[k], seen)
		}
		return out
	}
	return v
}

// corpusNames is every part name the corpus targets can ask for.
func (r *rig) corpusNames() []string {
	names := []string{views.HeadSpec("all").Name, views.StripSpec("all").Name, views.TopSpec("all").Name,
		"trending", "popular", views.CategorySpec("movies", "action").Name, views.GenreSpec("shows", "18").Name,
		views.IndexSpec("movies").Name, views.SectionSpec("movies", "moods").Name,
		views.SectionSpec("movies", "genres").Name, views.PopularSpec("all", 0).Name, views.PopularSpec("all", 1).Name,
		views.PeopleLibrarySpec().Name}
	for n := 0; n < views.TailPages; n++ {
		names = append(names, views.TailSpec("all", n).Name)
	}
	for _, s := range append(views.DownloadsLiveSpecs(r.cfg.DownloadIDs), views.DownloadsSlowSpecs()...) {
		names = append(names, s.Name)
	}
	for _, s := range r.searchSpecs("all", "ab") {
		names = append(names, s.Name)
	}
	_, people, _ := views.PeopleSearchSpec("tom", r.cfg.SearchLabel)
	names = append(names, people.Name)
	for _, ti := range [][2]string{{"movie", "501"}, {"show", "601"}} {
		for _, stage := range []string{"page", "extras", "more_from", "reviews", "people", "library", "season 1", "files 1"} {
			names = append(names, r.cfg.TitleLabel(stage, ti[0], ti[1]))
		}
	}
	return names
}

// settle waits until no part of names has a flight in any partition.
func (r *rig) settle(names []string) {
	r.t.Helper()
	waitFor(r.t, "flights to finish", func() bool {
		for _, s := range r.cat.parts {
			for _, n := range names {
				if _, ok := s.cache.Inflight(n); ok {
					return false
				}
			}
		}
		return true
	})
}

func loadCorpus(t *testing.T) diffCorpus {
	t.Helper()
	path := os.Getenv("DIFF_CORPUS")
	if path == "" {
		path = "testdata/differential.json.gz"
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var c diffCorpus
	if err := json.NewDecoder(z).Decode(&c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDifferentialAgainstPython(t *testing.T) {
	corpus := loadCorpus(t)
	asks, statuses := 0, map[int]int{}
	for n, steps := range corpus.Scenarios {
		r := newRig(t)
		names := r.corpusNames()
		pyIDs, goIDs := map[string]string{}, map[string]string{}
		for i, st := range steps {
			switch st.Op {
			case "set":
				body, _ := st.Body.(string)
				r.up.set(st.Path, reply{status: st.Status, body: body})
			case "advance":
				r.clk.Advance(time.Duration(st.Seconds * float64(time.Second)))
			case "ask":
				asks++
				statuses[st.Status]++
				calls0, logs0 := r.up.total(), len(r.log.all())
				a := r.ask(st.Target)
				r.settle(names)
				calls := r.up.callList()[calls0:]
				sort.Strings(calls)
				logs := []string{}
				for _, l := range r.log.all()[logs0:] {
					logs = append(logs, digestRe.ReplaceAllString(l, "H"))
				}
				sort.Strings(logs)
				where := fmt.Sprintf("scenario %d step %d %s", n, i, st.Target)
				if a.Status != st.Status {
					t.Fatalf("%s: status go %d python %d", where, a.Status, st.Status)
				}
				if a.NoStore != st.NoStore {
					t.Fatalf("%s: no-store go %v python %v", where, a.NoStore, st.NoStore)
				}
				var got any
				if a.Status == 200 {
					if err := json.Unmarshal(a.Body, &got); err != nil {
						t.Fatalf("%s: %v", where, err)
					}
				}
				if g, p := normIDs(got, goIDs), normIDs(st.Body, pyIDs); !reflect.DeepEqual(g, p) {
					gb, _ := json.Marshal(g)
					pb, _ := json.Marshal(p)
					t.Fatalf("%s: body\ngo     %s\npython %s", where, gb, pb)
				}
				if st.Calls == nil {
					st.Calls = []string{}
				}
				if !reflect.DeepEqual(calls, st.Calls) && !(len(calls) == 0 && len(st.Calls) == 0) {
					t.Fatalf("%s: calls\ngo     %q\npython %q", where, calls, st.Calls)
				}
				if st.Logs == nil {
					st.Logs = []string{}
				}
				if strings.Join(logs, "\n") != strings.Join(st.Logs, "\n") {
					t.Fatalf("%s: logs\ngo     %q\npython %q", where, logs, st.Logs)
				}
			}
		}
		r.cat.Close()
	}
	t.Logf("seed %d (python %s): %d scenarios, %d requests equal, statuses %v", corpus.Seed, corpus.Python,
		len(corpus.Scenarios), asks, statuses)
}
