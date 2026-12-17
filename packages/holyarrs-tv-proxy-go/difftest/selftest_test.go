package difftest

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

// Deliberate self-tests: the verifier must reject empty, unknown, duplicate and mismatched inputs.

func committedInventory(t *testing.T) Inventory {
	t.Helper()
	b, err := os.ReadFile("divergences.json")
	if err != nil {
		t.Fatal(err)
	}
	inv, err := ParseInventory(b)
	if err != nil {
		t.Fatal(err)
	}
	return inv
}

func cloneInv(t *testing.T, inv Inventory) Inventory {
	t.Helper()
	b, _ := json.Marshal(inv)
	var out Inventory
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCommittedInventoryValid(t *testing.T) {
	if err := ValidateInventory(committedInventory(t), moduleRoot); err != nil {
		t.Fatal(err)
	}
}

func TestInventoryRejections(t *testing.T) {
	base := committedInventory(t)
	edit := func(f func(*Inventory)) Inventory { inv := cloneInv(t, base); f(&inv); return inv }
	cases := map[string]Inventory{
		"empty":      {},
		"renamed id": edit(func(i *Inventory) { i.Divergences[0].ID = "P13" }),
		"extra unknown id": edit(func(i *Inventory) {
			x := i.Divergences[0]
			x.ID = "P13"
			i.Divergences = append(i.Divergences, x)
		}),
		"duplicate":       edit(func(i *Inventory) { i.Divergences = append(i.Divergences, i.Divergences[0]) }),
		"missing entry":   edit(func(i *Inventory) { i.Divergences = i.Divergences[1:] }),
		"missing test":    edit(func(i *Inventory) { i.Divergences[0].GoTest = "internal/server:TestDoesNotExist" }),
		"missing subtest": edit(func(i *Inventory) { i.Divergences[0].GoTest = "internal/server:TestParserBoundary/no such row" }),
		"missing package": edit(func(i *Inventory) { i.Divergences[0].GoTest = "internal/nowhere:TestX" }),
		"bad test ref":    edit(func(i *Inventory) { i.Divergences[0].GoTest = "TestParserBoundary" }),
		"empty rationale": edit(func(i *Inventory) { i.Divergences[0].Rationale = "" }),
		"bad scope":       edit(func(i *Inventory) { i.Divergences[0].Scope = "sometimes" }),
		"bad corpus":      edit(func(i *Inventory) { i.Divergences[0].Corpus = "maybe" }),
		"unit no reason":  edit(func(i *Inventory) { i.Divergences[0].Corpus = "unit"; i.Divergences[0].Unit = "" }),
		"hit admits none": edit(func(i *Inventory) { i.Divergences[0].Allow = nil }),
		"unknown field":   edit(func(i *Inventory) { i.Divergences[0].Allow["cookies"] = Rule{".*", ".*"} }),
		"empty pattern":   edit(func(i *Inventory) { i.Divergences[0].Allow["status"] = Rule{"", "400"} }),
		"bad pattern":     edit(func(i *Inventory) { i.Divergences[0].Allow["status"] = Rule{"(", "400"} }),
		"bad requirement": edit(func(i *Inventory) { i.Divergences[0].Require = []string{"vibes"} }),
	}
	for name, inv := range cases {
		if err := ValidateInventory(inv, moduleRoot); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Strict decoding: unknown keys and trailing data.
	for name, raw := range map[string]string{
		"unknown key":   `{"divergences":[],"extra":1}`,
		"trailing data": `{"divergences":[]} {}`,
		"not json":      `nope`,
	} {
		if _, err := ParseInventory([]byte(raw)); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}

// pair is a canonical pair of a plain 200 health answer, equal on both sides but for P8.
func pair() (Canonical, Canonical) {
	mk := func(proto string) Canonical {
		return Canonical{Proto: proto, Status: 200, Headers: []string{"Content-Length: =body", "Content-Type: application/json; charset=utf-8"},
			Framing: "length", BodyKind: "json", Body: `{"ready":true,"status":"ok"}`, CompactLen: 28, GoCompact: true, RawLen: 28,
			Calls: []string{}, Logs: []string{}}
	}
	return mk("HTTP/1.0"), mk("HTTP/1.1")
}

func TestAdmissionRejections(t *testing.T) {
	inv := committedInventory(t)
	py, gx := pair()
	ok := Case{Scenario: "s", Name: "health", Py: py, Go: gx}
	// A corpus that reaches every "hit" entry is needed for a clean pass; here only the
	// per-case verdicts matter, so findings about unreached entries are filtered.
	verdict := func(cs ...Case) []Finding {
		r, _ := Admit(cs, inv)
		var out []Finding
		for _, f := range r.Findings {
			if f.Scenario != "" {
				out = append(out, f)
			}
		}
		return out
	}
	if f := verdict(ok); len(f) != 0 {
		t.Fatalf("a P8-only pair was refused: %+v", f)
	}
	if _, err := Admit(nil, inv); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "no case") {
		t.Errorf("empty case list: %v", err)
	}
	if _, err := Admit([]Case{ok}, Inventory{}); !errors.Is(err, ErrRefused) {
		t.Error("empty inventory accepted")
	}
	dupInv := cloneInv(t, inv)
	dupInv.Divergences = append(dupInv.Divergences, dupInv.Divergences[0])
	if _, err := Admit([]Case{ok}, dupInv); !errors.Is(err, ErrRefused) {
		t.Error("duplicate inventory entry accepted")
	}
	mut := func(f func(*Case)) Case {
		c := ok
		c.Py.Headers = append([]string{}, ok.Py.Headers...)
		f(&c)
		return c
	}
	refused := map[string][]Case{
		"duplicate case":       {ok, ok},
		"unnamed case":         {mut(func(c *Case) { c.Name = "" })},
		"different go status":  {mut(func(c *Case) { c.Go.Status = 503 })},
		"different go body":    {mut(func(c *Case) { c.Go.Body = `{"ready":false,"status":"ok"}` })},
		"different calls":      {mut(func(c *Case) { c.Go.Calls = []string{"UP GET /x"} })},
		"different logs":       {mut(func(c *Case) { c.Py.Logs = []string{"WARNING upstream x: timeout"} })},
		"different header":     {mut(func(c *Case) { c.Py.Headers = append(c.Py.Headers, "Vary: Origin") })},
		"different size":       {mut(func(c *Case) { c.Go.CompactLen = 29 })},
		"proto not P8 shape":   {mut(func(c *Case) { c.Go.Proto = "HTTP/2.0" })},
		"unknown expect":       {mut(func(c *Case) { c.Expect = "P99"; c.Go.Status = 400 })},
		"expect did not occur": {mut(func(c *Case) { c.Expect = "P5" })},
		"expect global entry":  {mut(func(c *Case) { c.Expect = "P8"; c.Go.Status = 400 })},
		"expect unit entry":    {mut(func(c *Case) { c.Expect = "C1"; c.Go.Status = 404 })},
		"outside the entry":    {mut(func(c *Case) { c.Expect = "P5"; c.Py.Status = 400; c.Go.Calls = []string{"UP GET /x"} })},
		"pattern mismatch":     {mut(func(c *Case) { c.Expect = "P5"; c.Py.Status = 403 })},
		"requirement broken": {mut(func(c *Case) {
			c.Expect = "P5"
			c.Py.Status = 400
			c.Py.Body = `{"error":{"code":"bad_request"}}`
			c.Py.Calls = []string{"UP"}
			c.Go.Calls = []string{"UP"}
		})},
		"echo":              {mut(func(c *Case) { c.GoEcho = true })},
		"go not compact":    {mut(func(c *Case) { c.Go.GoCompact = false })},
		"go over cap":       {mut(func(c *Case) { c.Kind = "downloads"; c.Go.RawLen = 30*1024 + 1 })},
		"unknown view kind": {mut(func(c *Case) { c.Kind = "nope" })},
	}
	for name, cs := range refused {
		if f := verdict(cs...); len(f) == 0 {
			t.Errorf("%s: admitted", name)
		}
	}
	// A real P5 shape is admitted.
	p5 := mut(func(c *Case) {
		c.Expect = "P5"
		c.Py.Status = 400
		c.Py.Body = `{"error":{"code":"bad_request","message":"The request is not allowed.","retryable":false},"schema_version":1}`
		c.Py.CompactLen = 103
	})
	if f := verdict(p5); len(f) != 0 {
		t.Errorf("P5 shape refused: %+v", f)
	}
	// Every "hit" entry the cases never reach is a finding of its own.
	r, err := Admit([]Case{ok}, inv)
	if !errors.Is(err, ErrRefused) {
		t.Fatal("unreached hit entries accepted")
	}
	unreached := 0
	for _, f := range r.Findings {
		if strings.Contains(f.Reason, "never reached") {
			unreached++
		}
	}
	if unreached == 0 {
		t.Error("no finding for unreached entries")
	}
}

func TestCanonFailsClosed(t *testing.T) {
	bad := map[string]Exchange{
		"length mismatch, no EOF": {Wire: []byte("HTTP/1.1 200 OK\r\nContent-Length: 10\r\n\r\nabc")},
		"no length, no EOF":       {Wire: []byte("HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\n\r\nabc")},
		"chunked answer":          {Wire: []byte("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n"), EOF: true},
		"two lengths":             {Wire: []byte("HTTP/1.1 200 OK\r\nContent-Length: 1\r\nContent-Length: 1\r\n\r\na")},
		"bad length":              {Wire: []byte("HTTP/1.1 200 OK\r\nContent-Length: x\r\n\r\n"), EOF: true},
		"bad status":              {Wire: []byte("HTTP/1.1 2x0 OK\r\n\r\n"), EOF: true},
		"bad header line":         {Wire: []byte("HTTP/1.1 200 OK\r\nnocolon\r\nContent-Length: 0\r\n\r\n")},
		"bad json":                {Wire: []byte("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 3\r\n\r\n{x}")},
		"json trailing data":      {Wire: []byte("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 5\r\n\r\n{} {}")},
		"body after HEAD":         {Wire: []byte("HTTP/1.1 200 OK\r\nContent-Length: 1\r\n\r\na"), Head: true},
		"over-long body":          {Wire: []byte("HTTP/1.1 200 OK\r\nContent-Length: 1\r\n\r\nab")},
	}
	for name, x := range bad {
		if _, err := Canon(x, NewTokens()); !errors.Is(err, ErrCanon) {
			t.Errorf("%s: normalised (%v)", name, err)
		}
	}
	// A short body with EOF is an abort, not an error; tokens and download ids normalise by
	// first appearance; header order does not matter.
	x := Exchange{Wire: []byte("HTTP/1.1 200 OK\r\nX-B: 1\r\nContent-Type: application/json\r\nContent-Length: 200\r\n\r\n{}"), EOF: true}
	c, err := Canon(x, NewTokens())
	if err != nil || c.Framing != "short" || c.Headers[0] != "Content-Length: =body" {
		t.Errorf("short body: %+v %v", c, err)
	}
	tok := NewTokens()
	body := `{"a":"/tv/v1/media/AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA1","b":"/tv/v1/hls/BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB2/m.m3u8","c":"dl-0123456789abcdef"}`
	raw := "HTTP/1.0 200 OK\r\nContent-Type: application/json\r\nContent-Length: " + itoa(len(body)) + "\r\n\r\n" + body
	c, err = Canon(Exchange{Wire: []byte(raw)}, tok)
	if err != nil || !strings.Contains(c.Body, "/tv/v1/media/T0") || !strings.Contains(c.Body, "/tv/v1/hls/T1/") ||
		!strings.Contains(c.Body, "dl-D00000000000000") || len(tok.Req) != 2 {
		t.Errorf("normalised body %q %v %v", c.Body, tok.Req, err)
	}
	// Normalisation keeps lengths, so compact sizes stay comparable.
	if c.CompactLen != len(body) {
		t.Errorf("compact length %d, want %d", c.CompactLen, len(body))
	}
	// Array order is kept.
	a, _ := Canon(Exchange{Wire: []byte("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 7\r\n\r\n[1,2,3]")}, NewTokens())
	b, _ := Canon(Exchange{Wire: []byte("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 7\r\n\r\n[3,2,1]")}, NewTokens())
	if len(Compare(a, b)) == 0 {
		t.Error("array order ignored")
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestCorpusRejections(t *testing.T) {
	c, err := Generate(CommittedSeed, moduleRoot)
	if err != nil {
		t.Fatal(err)
	}
	bad := map[string]func(*Corpus){
		"empty":              func(c *Corpus) { c.Scenarios = nil },
		"duplicate scenario": func(c *Corpus) { c.Scenarios = append(c.Scenarios, c.Scenarios[0]) },
		"duplicate ask": func(c *Corpus) {
			s := &c.Scenarios[0]
			for _, st := range s.Steps {
				if st.Op == "ask" {
					a := *st.Ask
					s.Steps = append(s.Steps, Step{Op: "ask", Ask: &a})
					return
				}
			}
		},
		"unknown op":      func(c *Corpus) { c.Scenarios[0].Steps = append(c.Scenarios[0].Steps, Step{Op: "sleep"}) },
		"backwards clock": func(c *Corpus) { c.Scenarios[0].Steps = append(c.Scenarios[0].Steps, Step{Op: "advance", Seconds: -1}) },
		"no asks": func(c *Corpus) {
			c.Scenarios = c.Scenarios[:1]
			c.Scenarios[0].Steps = []Step{{Op: "advance", Seconds: 1}}
		},
	}
	for name, f := range bad {
		b, _ := json.Marshal(c)
		var cc Corpus
		json.Unmarshal(b, &cc)
		f(&cc)
		if ValidateCorpus(cc) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := Generate(1, "/nonexistent"); err == nil {
		t.Error("missing fixtures accepted")
	}
}

// Generation is a pure function of the seed; different seeds give different corpora.
func TestGenerateDeterministic(t *testing.T) {
	enc := func(seed uint64) []byte {
		c, err := Generate(seed, moduleRoot)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(c)
		return b
	}
	a, b := enc(CommittedSeed), enc(CommittedSeed)
	if !bytes.Equal(a, b) {
		t.Fatal("same seed, different corpus")
	}
	if bytes.Equal(enc(CommittedSeed), enc(CommittedSeed+1)) {
		t.Fatal("different seeds, same corpus")
	}
}
