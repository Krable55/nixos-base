package views

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"sync"
	"testing"
	"time"
)

// The golden corpus is written by testdata/downloads/gen_golden.py from the unchanged downloads.py.

type dlGoldenPart struct {
	Body    string `json:"body"`
	Status  int    `json:"status"`
	Fetched *int64 `json:"fetched"`
	Stale   bool   `json:"stale"`
}

type dlGoldenWant struct {
	Error     string     `json:"error"`
	Status    int        `json:"status"`
	Answer    any        `json:"answer"`
	Size      int        `json:"size"`
	LiveCalls [][]string `json:"live_calls"`
	SlowCalls [][]string `json:"slow_calls"`
}

type dlGoldenCase struct {
	Family   string                  `json:"family"`
	Kind     string                  `json:"kind"`
	Parts    map[string]dlGoldenPart `json:"parts"`
	Want     dlGoldenWant            `json:"want"`
	Fallback *dlGoldenWant           `json:"fallback"`
	Why      []string                `json:"fallback_why"`
}

type dlGolden struct {
	Base   int64             `json:"base"`
	Bodies map[string]string `json:"bodies"`
	Cases  []dlGoldenCase    `json:"cases"`
	Routes [][2]any          `json:"routes"`
	Prims  map[string][][]any
	IDs    [][2]any `json:"ids"`
	Meta   struct {
		Path        string      `json:"path"`
		AnswerBytes int         `json:"answer_bytes"`
		Live        [3]int64    `json:"live"`
		Slow        [3]int64    `json:"slow"`
		NoStore     bool        `json:"no_store"`
		CORS        bool        `json:"cors"`
		LiveSpecs   [][2]string `json:"live_specs"`
		SlowSpecs   [][2]string `json:"slow_specs"`
		Groups      [][4]any    `json:"groups"`
	} `json:"meta"`
}

var dlGoldenOnce = sync.OnceValues(func() (*dlGolden, error) {
	f, err := os.Open("testdata/downloads/golden.json.gz")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(z)
	dec.UseNumber()
	var g dlGolden
	return &g, dec.Decode(&g)
})

func dlLoadGolden(t testing.TB) *dlGolden {
	t.Helper()
	g, err := dlGoldenOnce()
	if err != nil {
		t.Fatalf("golden: %v", err)
	}
	return g
}

// dlCaseLoader is one partition's loader for a golden case: an upstream error or a missing body
// leaves a part out, as does a body its parser cannot use. Calls are recorded as "name path".
type dlCaseLoader struct {
	g     *dlGolden
	c     *dlGoldenCase
	t     testing.TB
	calls [][]string
}

func (l *dlCaseLoader) load(specs []Spec) map[string]Part {
	out := map[string]Part{}
	call := []string{}
	for _, s := range specs {
		call = append(call, s.Name+" "+s.Path)
		p, ok := l.c.Parts[s.Name]
		if !ok || p.Status != 0 || p.Body == "" {
			continue
		}
		raw, err := Decode([]byte(l.g.Bodies[p.Body]))
		if err != nil {
			l.t.Errorf("body %s: %v", p.Body, err)
			continue
		}
		v := s.Parse(raw)
		if v == nil {
			continue
		}
		fetched := l.g.Base
		if p.Fetched != nil {
			fetched = *p.Fetched
		}
		out[s.Name] = Part{Fetched: time.Unix(fetched, 0), Value: v, Stale: p.Stale}
	}
	l.calls = append(l.calls, call)
	return out
}

// dlRunCase runs one golden case through DownloadsPage and says what differs from Python, or "".
func dlRunCase(t testing.TB, g *dlGolden, c *dlGoldenCase, ids DownloadIDs) string {
	want := c.Want
	if c.Fallback != nil {
		want = *c.Fallback // Python's answer for the input as Go reads it (see gen_golden.py)
	}
	if want.Error != "" {
		return "python failed (" + want.Error + ") with no usable fallback"
	}
	live, slow := &dlCaseLoader{g: g, c: c, t: t}, &dlCaseLoader{g: g, c: c, t: t}
	r, body, err := DownloadsPage(c.Kind, ids, live.load, slow.load)
	if !reflect.DeepEqual(live.calls, want.LiveCalls) || !reflect.DeepEqual(slow.calls, want.SlowCalls) {
		return "calls differ"
	}
	if want.Status == 503 {
		if !errors.Is(err, ErrUnavailable) {
			return "want 503, got " + errString(err)
		}
		return ""
	}
	if err != nil {
		return "unexpected error " + err.Error()
	}
	if len(body) != want.Size {
		return "size differs"
	}
	got, err := Decode(body)
	if err != nil {
		return "body does not decode"
	}
	if !reflect.DeepEqual(got, want.Answer) {
		return "answer differs"
	}
	if r == nil || r.Source != want.Answer.(map[string]any)["source"] {
		return "response value differs from its body"
	}
	return ""
}

func errString(err error) string {
	if err == nil {
		return "nil"
	}
	return err.Error()
}

func TestDownloadsDifferentialCases(t *testing.T) {
	g := dlLoadGolden(t)
	ids := NewDownloadIDs([]byte(dlKey))
	counts, fallbacks, sized, failures := map[string]int{}, 0, 0, 0
	for i := range g.Cases {
		c := &g.Cases[i]
		if why := dlRunCase(t, g, c, ids); why != "" {
			failures++
			if failures <= 15 {
				t.Errorf("case %d (%s, %s): %s", i, c.Family, c.Kind, why)
			}
			continue
		}
		counts[c.Family]++
		for _, why := range c.Why {
			counts["fallback:"+why]++
		}
		if c.Fallback != nil {
			fallbacks++
		}
		if c.Want.Size > 0 || (c.Fallback != nil && c.Fallback.Size > 0) {
			sized++
		}
	}
	if failures > 0 {
		t.Fatalf("%d of %d cases differ", failures, len(g.Cases))
	}
	if len(g.Cases) < 5000 {
		t.Fatalf("only %d cases", len(g.Cases))
	}
	t.Logf("%d cases agree (%d via a fallback; %d sizes compared exactly): %v",
		len(g.Cases), fallbacks, sized, counts)
}

func TestDownloadsDifferentialRoutesIDsMeta(t *testing.T) {
	g := dlLoadGolden(t)
	for _, r := range g.Routes {
		path := r[0].(string)
		kind, ok := DownloadsTarget(path)
		want, _ := r[1].([]any)
		if ok != (want != nil) || (ok && kind != want[0]) {
			t.Errorf("DownloadsTarget(%q) = %q, %v; python %v", path, kind, ok, r[1])
		}
	}
	ids := NewDownloadIDs([]byte(dlKey))
	for _, p := range g.IDs {
		n, _ := p[0].(json.Number).Int64()
		if got := ids(n); got != p[1] {
			t.Errorf("ids(%d) = %q; python %q", n, got, p[1])
		}
	}
	m := g.Meta
	if m.Path != DownloadsPath || m.AnswerBytes != DownloadsBytes || !m.NoStore || !m.CORS {
		t.Errorf("meta = %+v", m)
	}
	r := &DownloadsResponse{}
	if !r.NoStore() || !r.CORS() {
		t.Error("response metadata")
	}
	sec := func(d time.Duration) int64 { return int64(d / time.Second) }
	if m.Live != [3]int64{sec(DownloadsLive.Fresh), sec(DownloadsLive.Stale), int64(DownloadsLive.Entries)} ||
		m.Slow != [3]int64{sec(DownloadsSlow.Fresh), sec(DownloadsSlow.Stale), int64(DownloadsSlow.Entries)} {
		t.Errorf("partitions: python live %v slow %v; go %+v %+v", m.Live, m.Slow, DownloadsLive, DownloadsSlow)
	}
	var specs [][2]string
	for _, s := range DownloadsLiveSpecs(ids) {
		specs = append(specs, [2]string{s.Name, s.Path})
	}
	if !reflect.DeepEqual(specs, m.LiveSpecs) {
		t.Errorf("live specs %v; python %v", specs, m.LiveSpecs)
	}
	specs = nil
	for _, s := range DownloadsSlowSpecs() {
		specs = append(specs, [2]string{s.Name, s.Path})
	}
	if !reflect.DeepEqual(specs, m.SlowSpecs) {
		t.Errorf("slow specs %v; python %v", specs, m.SlowSpecs)
	}
	if len(m.Groups) != len(downloadGroups) {
		t.Fatalf("groups %d", len(m.Groups))
	}
	for i, pg := range m.Groups {
		dg := downloadGroups[i]
		stages := []any{}
		for _, s := range dg.stages {
			stages = append(stages, s)
		}
		limit, _ := pg[3].(json.Number).Int64()
		if pg[0] != dg.id || pg[1] != dg.heading || !reflect.DeepEqual(pg[2], stages) || int(limit) != dg.limit {
			t.Errorf("group %d: python %v go %+v", i, pg, dg)
		}
	}
	t.Logf("%d routes, %d ids, partition metadata and specs agree", len(g.Routes), len(g.IDs))
}

func TestDownloadsDifferentialPrimitives(t *testing.T) {
	g := dlLoadGolden(t)
	raw := func(sha any) map[string]any {
		v, err := Decode([]byte(g.Bodies[sha.(string)]))
		if err != nil {
			t.Fatalf("body %v: %v", sha, err)
		}
		return v.(map[string]any)
	}
	opt := func(v any) string { s, _ := v.(string); return s }
	n := 0
	for _, p := range g.Prims["stamp"] {
		if got := downloadStamp(p[0]); got != opt(p[1]) {
			t.Errorf("stamp(%q) = %q; python %v", p[0], got, p[1])
		}
		n++
	}
	for _, p := range g.Prims["note"] {
		if got := downloadNote(raw(p[0])); got != opt(p[1]) {
			t.Errorf("note(%s) = %q; python %v", g.Bodies[p[0].(string)], got, p[1])
		}
		n++
	}
	for _, p := range g.Prims["progress"] {
		want, _ := p[1].(json.Number).Int64()
		if got := downloadProgress(raw(p[0])); int64(got) != want {
			t.Errorf("progress(%s) = %d; python %v", g.Bodies[p[0].(string)], got, p[1])
		}
		n++
	}
	for _, p := range g.Prims["stage"] {
		if got := downloadStage(raw(p[0])); got != p[1] {
			t.Errorf("stage(%s) = %q; python %v", g.Bodies[p[0].(string)], got, p[1])
		}
		n++
	}
	for _, p := range g.Prims["word"] {
		if got := downloadWord(raw(p[0]), p[1].(string)); got != p[2] {
			t.Errorf("word(%s, %v) = %q; python %v", g.Bodies[p[0].(string)], p[1], got, p[2])
		}
		n++
	}
	for _, p := range g.Prims["whole"] {
		lo, _ := p[1].(json.Number).Int64()
		hi, _ := p[2].(json.Number).Int64()
		got, ok := downloadWhole(raw(p[0])["v"], lo, hi)
		if p[3] == nil {
			if ok {
				t.Errorf("whole(%s, %d, %d) = %d; python None", g.Bodies[p[0].(string)], lo, hi, got)
			}
		} else if want, _ := p[3].(json.Number).Int64(); !ok || got != want {
			t.Errorf("whole(%s, %d, %d) = %d, %v; python %v", g.Bodies[p[0].(string)], lo, hi, got, ok, p[3])
		}
		n++
	}
	t.Logf("%d primitive values agree", n)
}
