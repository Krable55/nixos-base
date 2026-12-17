package cache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"
)

// cupModel is an independent, single-threaded statement of the Python rules, used as the
// oracle for the real cache: tiers (fresh: age < Fresh, stale: age <= Stale), per-key
// verdicts, LRU bound. It shares no code with the cache.
type cupModel struct {
	pol     Policy
	cap     int
	now     time.Duration
	entries []cupModelEntry // most recently used first
}

type cupModelEntry struct {
	key string
	at  time.Duration
	val string
}

func (m *cupModel) find(key string) int {
	for i, e := range m.entries {
		if e.key == key {
			return i
		}
	}
	return -1
}

func (m *cupModel) touch(i int) {
	e := m.entries[i]
	m.entries = append([]cupModelEntry{e}, append(m.entries[:i:i], m.entries[i+1:]...)...)
}

func (m *cupModel) drop(key string) {
	if i := m.find(key); i >= 0 {
		m.entries = append(m.entries[:i:i], m.entries[i+1:]...)
	}
}

// cupOutcome is what a loader does: "ok:V", "fallback", "revoke", "gone" or "error".
type cupOutcome string

// cupResult is one key's answer: value with stale flag, or absent.
type cupResult struct {
	val   string
	stale bool
}

// get is one key's read. The second result is the error the key contributes, if any.
func (m *cupModel) get(key string, out cupOutcome) (res *cupResult, err bool) {
	if i := m.find(key); i >= 0 && m.now-m.entries[i].at < m.pol.Fresh {
		m.touch(i)
		return &cupResult{val: m.entries[0].val}, false
	}
	staleOrNone := func() *cupResult {
		if i := m.find(key); i >= 0 && m.now-m.entries[i].at <= m.pol.Stale {
			m.touch(i)
			return &cupResult{val: m.entries[0].val, stale: true}
		}
		return nil
	}
	switch {
	case strings.HasPrefix(string(out), "ok:"):
		m.drop(key)
		m.entries = append([]cupModelEntry{{key, m.now, strings.TrimPrefix(string(out), "ok:")}}, m.entries...)
		if len(m.entries) > m.cap {
			m.entries = m.entries[:m.cap]
		}
		return &cupResult{val: m.entries[0].val}, false
	case out == "fallback":
		return staleOrNone(), false
	case out == "revoke":
		m.drop(key)
		return nil, false
	case out == "gone":
		m.drop(key)
		return nil, true
	}
	return nil, true // "error": nothing kept, nothing evicted
}

func (m *cupModel) keys() []string {
	k := make([]string, len(m.entries))
	for i, e := range m.entries {
		k[i] = e.key
	}
	sort.Strings(k)
	return k
}

// cupLoader makes the loader for an outcome; it returns at once.
func cupLoader(calls *cupCalls, key string, out cupOutcome) Item[string] {
	switch {
	case strings.HasPrefix(string(out), "ok:"):
		return calls.ok(key, strings.TrimPrefix(string(out), "ok:"))
	case out == "fallback":
		return calls.bad(key, cupUnavailable)
	case out == "revoke":
		return calls.bad(key, cupAuth)
	case out == "gone":
		return calls.bad(key, cupMissing)
	}
	return calls.bad(key, errors.New("bug"))
}

type cupPair struct{ key, out string }

func (p *cupPair) UnmarshalJSON(b []byte) error {
	var a [2]string
	if err := json.Unmarshal(b, &a); err != nil {
		return err
	}
	p.key, p.out = a[0], a[1]
	return nil
}

type cupStep struct {
	AtNs   int64             `json:"at_ns"`
	Get    []cupPair         `json:"get"`
	Expect map[string]string `json:"expect"`
	Error  bool              `json:"error"`
	Loads  *int              `json:"loads"`
	Kept   *[]string         `json:"kept"`
	Len    *int              `json:"len"`
}

type cupScenario struct {
	Name    string `json:"name"`
	Source  string `json:"source"`
	Entries int    `json:"entries"`
	// OrderFree: concurrent flights settle in no fixed order, so only the bound is asserted.
	OrderFree bool      `json:"order_free"`
	Steps     []cupStep `json:"steps"`
}

func cupLoadCorpus(t testing.TB) []cupScenario {
	t.Helper()
	raw, err := os.ReadFile("testdata/python_corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Scenarios []cupScenario `json:"scenarios"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Scenarios
}

func cupQuiesce(t testing.TB, c *Cache[string], keys ...string) {
	t.Helper()
	cupEventually(t, "flights to finish", func() bool {
		for _, k := range keys {
			if _, ok := c.Inflight(k); ok {
				return false
			}
		}
		return true
	})
}

func cupAnswerText(e Entry[string], ok bool) string {
	if !ok {
		return "<absent>"
	}
	if e.Stale {
		return e.Value + "*"
	}
	return e.Value
}

// TestPythonCorpus replays scenarios derived from the protected tests against the real cache and
// the model; both must satisfy the Python-derived expectations and agree with each other.
func TestPythonCorpus(t *testing.T) {
	scenarios := cupLoadCorpus(t)
	if len(scenarios) < 15 {
		t.Fatalf("corpus too small: %d", len(scenarios))
	}
	for _, sc := range scenarios {
		sc := sc
		t.Run(sc.Name, func(t *testing.T) {
			clk := newCupClock()
			start := clk.Mono()
			c := cupNew(t, clk, func(cfg *Config) { cfg.Entries = sc.Entries })
			m := &cupModel{pol: cupHome, cap: sc.Entries, now: start}
			calls := &cupCalls{}
			for n, st := range sc.Steps {
				clk.Set(start + time.Duration(st.AtNs))
				m.now = clk.Mono()
				before := len(calls.list())
				var items []Item[string]
				var keys []string
				for _, g := range st.Get {
					items = append(items, cupLoader(calls, g.key, cupOutcome(g.out)))
					keys = append(keys, g.key)
				}
				got, err := c.Get(context.Background(), items, Forever)
				cupQuiesce(t, c, keys...)
				// model: every key's effect applies; an error is the first failing key's
				want := map[string]cupResult{}
				modelErr := false
				for _, g := range st.Get {
					r, e := m.get(g.key, cupOutcome(g.out))
					if r != nil {
						want[g.key] = *r
					}
					modelErr = modelErr || e
				}
				if (err != nil) != st.Error || (err != nil) != modelErr {
					t.Fatalf("step %d: error=%v, corpus %v, model %v", n, err, st.Error, modelErr)
				}
				if err == nil {
					for _, g := range st.Get {
						e, ok := got[g.key]
						text := cupAnswerText(e, ok)
						exp, listed := st.Expect[g.key]
						if st.Expect != nil {
							if !listed {
								exp = "<absent>"
							}
							if text != exp {
								t.Fatalf("step %d key %s: got %s, corpus says %s", n, g.key, text, exp)
							}
						}
						w, wok := want[g.key]
						mt := cupAnswerText(Entry[string]{Value: w.val, Stale: w.stale}, wok)
						if text != mt {
							t.Fatalf("step %d key %s: cache %s, model %s", n, g.key, text, mt)
						}
					}
				}
				if st.Loads != nil && len(calls.list())-before != *st.Loads {
					t.Fatalf("step %d: %d loads, corpus says %d", n, len(calls.list())-before, *st.Loads)
				}
				if st.Kept != nil {
					if fmt.Sprint(m.keys()) != fmt.Sprint(append([]string{}, *st.Kept...)) {
						t.Fatalf("step %d: model keeps %v, corpus says %v", n, m.keys(), *st.Kept)
					}
				}
				if st.Len != nil && c.Len() != *st.Len {
					t.Fatalf("step %d: len %d, corpus says %d", n, c.Len(), *st.Len)
				}
				if sc.OrderFree {
					if c.Len() > sc.Entries {
						t.Fatalf("step %d: len %d over the bound %d", n, c.Len(), sc.Entries)
					}
					m.entries = m.entries[:0]
					for _, k := range keys {
						if c.Has(k) {
							m.entries = append(m.entries, cupModelEntry{key: k})
						}
					}
					continue
				}
				cupSameState(t, c, m, n)
			}
		})
	}
}

// cupSameState: the cache holds exactly the model's keys, within its bound.
func cupSameState(t testing.TB, c *Cache[string], m *cupModel, step int) {
	t.Helper()
	if c.Len() != len(m.entries) || c.Len() > m.cap {
		t.Fatalf("step %d: cache len %d, model %d (cap %d)", step, c.Len(), len(m.entries), m.cap)
	}
	for _, e := range m.entries {
		if !c.Has(e.key) {
			t.Fatalf("step %d: model keeps %s, cache does not", step, e.key)
		}
	}
}

// FuzzCacheSequence drives random op sequences through the cache and the model: it must never
// panic, never exceed its bound, never leave a flight behind, and always agree with the model.
func FuzzCacheSequence(f *testing.F) {
	f.Add([]byte{3, 0, 1, 0, 1, 0, 0, 2, 2, 0, 3, 0, 0, 4, 2, 3, 1})
	f.Add([]byte{1, 0, 1, 1, 2, 1, 5, 3, 2, 4, 3, 7, 0, 1, 2})
	f.Add([]byte{50, 9, 0, 1, 9, 0, 2, 9, 0, 3})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) == 0 {
			return
		}
		caps := []int{1, 2, 3, 50}
		capacity := caps[int(data[0])%len(caps)]
		data = data[1:]
		clk := newCupClock()
		c := New[string](Config{Policy: cupHome, Entries: capacity, Clock: clk.clock()})
		defer func() { c.Close(); c.Wait() }()
		m := &cupModel{pol: cupHome, cap: capacity, now: clk.Mono()}
		calls := &cupCalls{}
		outcomes := []cupOutcome{"ok:a", "ok:b", "fallback", "revoke", "gone", "error"}
		advances := []time.Duration{0, time.Second, 119 * time.Second, 120 * time.Second, 200 * time.Second, 25 * time.Hour}
		for i := 0; i+2 < len(data); i += 3 {
			op, k, o := data[i], data[i+1], data[i+2]
			switch op % 4 {
			case 0, 1: // advance, or go back
				if op%4 == 0 {
					clk.Advance(advances[int(k)%len(advances)])
				} else {
					clk.Set(clk.Mono() - advances[int(k)%len(advances)]/2)
				}
				m.now = clk.Mono()
			case 2: // cancelled caller: nothing happens
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				if _, err := c.Get(ctx, []Item[string]{cupLoader(calls, "k0", "ok:x")}, Forever); !errors.Is(err, context.Canceled) {
					t.Fatalf("cancelled Get: %v", err)
				}
			default: // read one key, or several when nothing can be evicted
				n := 1
				if capacity == 50 {
					n = 1 + int(k)%3
				}
				var items []Item[string]
				var keys []string
				var outs []cupOutcome
				for j := 0; j < n; j++ {
					key := fmt.Sprintf("k%d", (int(k)+j)%5)
					out := outcomes[(int(o)+j)%len(outcomes)]
					items, keys, outs = append(items, cupLoader(calls, key, out)), append(keys, key), append(outs, out)
				}
				got, err := c.Get(context.Background(), items, Forever)
				cupQuiesce(t, c, keys...)
				want := map[string]cupResult{}
				modelErr := false
				for j, key := range keys {
					r, e := m.get(key, outs[j])
					if r != nil {
						want[key] = *r
					}
					modelErr = modelErr || e
				}
				if (err != nil) != modelErr {
					t.Fatalf("op %d: error %v, model %v", i, err, modelErr)
				}
				if err == nil {
					for _, key := range keys {
						e, ok := got[key]
						w, wok := want[key]
						if cupAnswerText(e, ok) != cupAnswerText(Entry[string]{Value: w.val, Stale: w.stale}, wok) {
							t.Fatalf("op %d key %s: cache %s model %s", i, key, cupAnswerText(e, ok), cupAnswerText(Entry[string]{Value: w.val, Stale: w.stale}, wok))
						}
					}
				}
			}
			cupSameState(t, c, m, i)
		}
	})
}
