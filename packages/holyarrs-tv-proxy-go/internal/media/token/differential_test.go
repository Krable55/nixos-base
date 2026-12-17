package token

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The corpus is produced by .swarm/evidence/T5a/oracle.py from the unchanged Python media.Tokens.
type corpus struct {
	BaseWall  float64 `json:"base_wall"`
	BaseMono  float64 `json:"base_mono"`
	Sequences []struct {
		Seed    int               `json:"seed"`
		Ops     []map[string]any  `json:"ops"`
		Results []json.RawMessage `json:"results"`
	} `json:"sequences"`
}

func secs(f float64) time.Duration { return time.Duration(f * float64(time.Second)) }

type replay struct {
	t       *testing.T
	clk     *fakeClock
	tb      *Table
	names   []string // ordinal -> token, in issuance order
	entries []Entry
	allocs  map[*Allowance]int
}

func (r *replay) ordinal(tok string) int {
	for i, n := range r.names {
		if n == tok {
			return i
		}
	}
	r.names = append(r.names, tok)
	return len(r.names) - 1
}

func (r *replay) alloc(a *Allowance) int {
	if id, ok := r.allocs[a]; ok {
		return id
	}
	r.allocs[a] = len(r.allocs)
	return r.allocs[a]
}

func (r *replay) summary(e Entry) any {
	if e.open == nil {
		return nil
	}
	var url, hls any
	if e.URL() != "" {
		url = e.URL()
	}
	if e.HLS() != nil {
		hls = e.HLS()
	}
	return []any{r.ordinal(e.Token()), e.Title(), url, e.Audio(), e.Deadline().Seconds(), e.Ticket(), hls,
		r.alloc(e.Allowance()), e.Allowance().Left()}
}

func (r *replay) state() any {
	r.tb.mu.Lock()
	defer r.tb.mu.Unlock()
	if !r.tb.have {
		return nil
	}
	return r.summary(r.tb.cur)
}

func num(v any) float64 { return v.(float64) }

func (r *replay) apply(op map[string]any) any {
	switch op["op"] {
	case "ticket":
		return float64(r.tb.Ticket())
	case "hold":
		src := Source{Audio: op["audio"].(bool), Expires: r.clk.Wall().Add(secs(num(op["off"])))}
		if u, ok := op["url"].(string); ok {
			src.URL = u
		}
		if h, ok := op["hls"].(string); ok {
			src.HLS = h
		}
		e, left, err := r.tb.Hold(uint64(num(op["tk"])), op["title"].(string), src)
		if err != nil {
			return []any{"err", float64(status(err))}
		}
		r.entries = append(r.entries, e)
		return []any{"ok", r.summary(e), float64(left)}
	case "get":
		var tok string
		switch ref := int(num(op["ref"])); ref {
		case -1:
			tok = strings.Repeat("A", 32)
		case -2:
			tok = strings.Repeat("é", 32)
		case -3:
			tok = ""
		default:
			tok = r.names[ref]
		}
		e, ok := r.tb.Get(tok)
		if !ok {
			return nil
		}
		return r.summary(e)
	case "adv":
		wall := num(op["mono"])
		if w, ok := op["wall"].(float64); ok {
			wall = w
		}
		r.clk.mu.Lock()
		r.clk.mono += secs(num(op["mono"]))
		r.clk.wall = r.clk.wall.Add(secs(wall))
		r.clk.mu.Unlock()
		return nil
	case "check":
		if err := r.tb.Check(r.clk.Wall().Add(secs(num(op["off"])))); err != nil {
			return []any{"err", float64(status(err))}
		}
		return "ok"
	case "reusable":
		e, ok := r.tb.Reusable(op["title"].(string))
		if !ok {
			return nil
		}
		return r.summary(e)
	case "take":
		return float64(r.entries[int(num(op["e"]))].Allowance().Take(int64(num(op["n"]))))
	case "refund":
		r.entries[int(num(op["e"]))].Allowance().Refund(int64(num(op["n"])))
		return nil
	}
	panic(fmt.Sprintf("unknown op %v", op["op"]))
}

// normalize round-trips through JSON so ints, floats and nils compare like the Python output.
func normalize(t *testing.T, v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestMatchesProtectedPythonTokensStateMachine(t *testing.T) {
	raw, err := os.ReadFile("testdata/corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	var c corpus
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	if len(c.Sequences) < 400 {
		t.Fatalf("corpus has %d sequences", len(c.Sequences))
	}
	ops := 0
	for _, seq := range c.Sequences {
		clk := newClock()
		if clk.mono.Seconds() != c.BaseMono || float64(clk.wall.Unix()) != c.BaseWall {
			t.Fatalf("clock base %v/%v differs from corpus %v/%v", clk.mono, clk.wall.Unix(), c.BaseMono, c.BaseWall)
		}
		r := &replay{t: t, clk: clk, tb: newTable(t, clk), allocs: map[*Allowance]int{}}
		for i, op := range seq.Ops {
			ops++
			got := normalize(t, []any{r.apply(op), r.state()})
			var want any
			if err := json.Unmarshal(seq.Results[i], &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("seed %d op %d %v:\n go     %v\n python %v", seq.Seed, i, op, got, want)
			}
		}
	}
	t.Logf("matched %d sequences, %d operations against protected Python", len(c.Sequences), ops)
}
