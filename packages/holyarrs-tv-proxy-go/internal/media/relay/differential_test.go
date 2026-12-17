package relay

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"testing"
	"time"
)

// testdata/differential.json is written by .swarm/evidence/T5c3/oracle.py, which replays the same
// scenarios through the unchanged Python media.Tokens (resolve, offer, offer_hls) with injected
// clocks. Each Go answer, with tokens renamed T<n> by first appearance, must equal Python's.
type diffStep struct {
	Op, Title, Body, Master string
	Advance                 int
}

type diffScenario struct {
	Steps []diffStep
	Want  []map[string]any
}

var tokenInURL = regexp.MustCompile(`/tv/v1/(?:media|hls)/([A-Za-z0-9_-]{32})`)

func TestDifferentialAgainstPython(t *testing.T) {
	path := "testdata/differential.json"
	if p := os.Getenv("RELAY_DIFFERENTIAL"); p != "" { // another oracle seed, for a wider run
		path = p
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var scenarios []diffScenario
	if err := json.Unmarshal(raw, &scenarios); err != nil {
		t.Fatal(err)
	}
	masters := map[string][]byte{"ok": fixtureFile(t, "master"), "dubbed": fixtureFile(t, "master-dubbed"),
		"unusable": []byte("#EXTM3U\n")}
	steps := 0
	for i, sc := range scenarios {
		f := newFixture(t)
		r := f.relay()
		names := map[string]string{}
		for j, st := range sc.Steps {
			steps++
			f.clock.Advance(time.Duration(st.Advance) * time.Second)
			if m, ok := masters[st.Master]; ok {
				f.lists.files[masterPath] = m
			} else {
				delete(f.lists.files, masterPath)
			}
			got := goAnswer(t, r, st)
			text, _ := json.Marshal(got)
			s := string(text)
			for _, m := range tokenInURL.FindAllStringSubmatch(s, -1) {
				if _, ok := names[m[1]]; !ok {
					names[m[1]] = "T" + strconv.Itoa(len(names))
				}
			}
			for tok, name := range names {
				s = regexp.MustCompile(regexp.QuoteMeta(tok)).ReplaceAllString(s, name)
			}
			var norm map[string]any
			_ = json.Unmarshal([]byte(s), &norm)
			if !reflect.DeepEqual(norm, sc.Want[j]) {
				t.Fatalf("scenario %d step %d (%s %s master=%s +%ds):\n go: %v\n py: %v",
					i, j, st.Op, st.Title, st.Master, st.Advance, norm, sc.Want[j])
			}
		}
	}
	t.Logf("%d scenarios, %d steps equal", len(scenarios), steps)
}

// goAnswer encodes the Go answer in the contract's JSON shape (Python's dicts).
func goAnswer(t testing.TB, r *Relay, st diffStep) map[string]any {
	l := loader([]byte(st.Body), nil)
	if st.Op == "v1" {
		v, err := r.ResolveV1(context.Background(), st.Title, l)
		if err != nil {
			return map[string]any{"status": statusOf(t, err)}
		}
		return map[string]any{"url": v.URL, "expires_in": v.ExpiresIn, "audio": v.Audio}
	}
	v, err := r.OfferV2(context.Background(), st.Title, l)
	if err != nil {
		return map[string]any{"status": statusOf(t, err)}
	}
	var sources []any
	for _, o := range v.Sources {
		m := map[string]any{"type": o.Type, "url": o.URL, "audio": o.Audio}
		if o.Type == "hls" {
			m["width"], m["height"] = o.Width, o.Height
		}
		sources = append(sources, m)
	}
	return map[string]any{"expires_in": v.ExpiresIn, "sources": sources}
}
