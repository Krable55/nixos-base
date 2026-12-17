package views

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// bnewCanon is the sorted-key, ASCII-escaped compact form the generators hash (Python's
// json.dumps(sort_keys=True, ensure_ascii=True)).
func bnewCanon(b *strings.Builder, v any) {
	switch v := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(v))
	case json.Number:
		b.WriteString(string(v))
	case string:
		b.WriteByte('"')
		for _, r := range v {
			switch {
			case r == '"':
				b.WriteString(`\"`)
			case r == '\\':
				b.WriteString(`\\`)
			case r == '\n':
				b.WriteString(`\n`)
			case r == '\r':
				b.WriteString(`\r`)
			case r == '\t':
				b.WriteString(`\t`)
			case r == '\b':
				b.WriteString(`\b`)
			case r == '\f':
				b.WriteString(`\f`)
			case r < 0x20 || r > 0x7e:
				if r > 0xFFFF {
					r -= 0x10000
					fmt.Fprintf(b, `\u%04x\u%04x`, 0xD800+(r>>10), 0xDC00+(r&0x3FF))
				} else {
					fmt.Fprintf(b, `\u%04x`, r)
				}
			default:
				b.WriteRune(r)
			}
		}
		b.WriteByte('"')
	case []any:
		b.WriteByte('[')
		for i, e := range v {
			if i > 0 {
				b.WriteByte(',')
			}
			bnewCanon(b, e)
		}
		b.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			bnewCanon(b, k)
			b.WriteByte(':')
			bnewCanon(b, v[k])
		}
		b.WriteByte('}')
	default:
		panic(fmt.Sprintf("canon: %T", v))
	}
}

func bnewDigest(t testing.TB, body []byte) string {
	t.Helper()
	v, err := Decode(body)
	if err != nil {
		t.Fatalf("encoded body does not decode: %v", err)
	}
	var b strings.Builder
	bnewCanon(&b, v)
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// bnewPySize is len(body) as Python's explore.encode counts it: Go writes U+2028 and U+2029 as
// six-byte escapes where Python keeps their three UTF-8 bytes.
func bnewPySize(body []byte) int {
	return len(body) - 3*(bytes.Count(body, []byte{'\\', 'u', '2', '0', '2', '8'})+bytes.Count(body, []byte{'\\', 'u', '2', '0', '2', '9'}))
}

func bnewReadGz(t testing.TB, path string, into any) {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	zr, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(body, into); err != nil {
		t.Fatal(err)
	}
}

// bnewTime is a Python epoch (a whole number or a float) as a time.
func bnewTime(v json.Number) time.Time {
	f, _ := v.Float64()
	sec := math.Floor(f)
	return time.Unix(int64(sec), int64((f-sec)*1e9))
}

type bnewWant struct {
	Result any        `json:"result"`
	Calls  [][]string `json:"calls"`
	Size   *int       `json:"size"`
	Source *string    `json:"source"`
	Kept   *bool      `json:"kept"`
}

type bnewBrowseCase struct {
	Name    string                     `json:"name"`
	Op      string                     `json:"op"`
	Kind    string                     `json:"kind"`
	Arg     string                     `json:"arg"`
	Raw     map[string]json.RawMessage `json:"raw"`
	Missing []string                   `json:"missing"`
	Fetched map[string]json.Number     `json:"fetched"`
	Stale   []string                   `json:"stale"`
	Want    bnewWant                   `json:"want"`
}

type bnewRoute struct {
	Op      string `json:"op"`
	Kind    string `json:"kind"`
	Cat     string `json:"cat"`
	Genre   string `json:"genre"`
	Section string `json:"section"`
	OK      bool   `json:"ok"`
}

func (c bnewBrowseCase) fake(t testing.TB) *bnewFake {
	f := bnewNewFake(map[string]any{})
	for path, raw := range c.Raw {
		f.raws[path] = bnewDecode(t, string(raw))
	}
	for path, at := range c.Fetched {
		f.fetched[path] = bnewTime(at)
	}
	for _, path := range c.Stale {
		f.stale[path] = true
	}
	for _, path := range c.Missing {
		f.missing[path] = true
	}
	return f
}

func TestDifferentialAgainstPythonBrowseAndSections(t *testing.T) {
	var g struct {
		Cases  []bnewBrowseCase `json:"cases"`
		Routes []bnewRoute      `json:"routes"`
	}
	bnewReadGz(t, "testdata/browse/golden.json.gz", &g)
	type tally struct{ ok, none, missing int }
	counts := map[string]*tally{"cat": {}, "genre": {}, "section": {}}
	trims, sizes, sources := map[int]bool{}, 0, map[string]bool{}
	for _, c := range g.Cases {
		f := c.fake(t)
		var body []byte
		var err error
		var rows []Row
		switch c.Op {
		case "cat":
			var resp *BrowseResponse
			resp, body, err = Browse(c.Kind, c.Arg, "", f.load)
			if resp != nil {
				rows = resp.Rows
			}
		case "genre":
			var resp *BrowseResponse
			resp, body, err = Browse(c.Kind, "", c.Arg, f.load)
			if resp != nil {
				rows = resp.Rows
			}
		case "section":
			_, body, err = Section(c.Kind, c.Arg, f.load)
		default:
			t.Fatalf("%s: op %q", c.Name, c.Op)
		}
		tl := counts[c.Op]
		switch want := c.Want.Result.(type) {
		case nil:
			tl.none++
			if !errors.Is(err, ErrUnavailable) {
				t.Errorf("%s (%s): python answered nothing, Go: %v %s", c.Name, c.Op, err, body)
			}
		case string:
			switch {
			case want == "missing":
				tl.missing++
				if !errors.Is(err, ErrMissing) {
					t.Errorf("%s (%s): python raised Missing, Go: %v %s", c.Name, c.Op, err, body)
				}
			case strings.HasPrefix(want, "error"):
				t.Fatalf("%s: the oracle raised %s: regenerate with inputs it can answer", c.Name, want)
			default:
				tl.ok++
				if err != nil {
					t.Errorf("%s (%s): Go failed (%v), python answered", c.Name, c.Op, err)
				} else if got := bnewDigest(t, body); got != want {
					t.Errorf("%s (%s): answers differ (python gen_golden.py --case N shows the input)\n  go: %.600s", c.Name, c.Op, body)
				} else if got, want := bnewPySize(body), *c.Want.Size; got != want {
					t.Errorf("%s (%s): encoded size %d, python %d", c.Name, c.Op, got, want)
				} else {
					sizes++
				}
			}
		}
		if err == nil {
			var wire struct {
				Source string `json:"source"`
			}
			_ = json.Unmarshal(body, &wire)
			sources[wire.Source] = true
			if c.Op == "genre" && len(rows) == GenreRows && len(rows[0].Items) < ItemCap {
				trims[len(rows[0].Items)] = true
			}
		}
		if !slices.EqualFunc(f.calls, c.Want.Calls, slices.Equal) {
			t.Errorf("%s (%s): loader calls %v, python %v", c.Name, c.Op, f.calls, c.Want.Calls)
		}
	}
	var levels []int
	for n := range trims {
		levels = append(levels, n)
	}
	sort.Ints(levels)
	t.Logf("browse differential: %d cases %v, %d exact sizes compared, sources %v, trim levels reached %v", len(g.Cases), *counts["cat"], sizes, sources, levels)
	for _, op := range []string{"cat", "genre", "section"} {
		if c := counts[op]; c.ok < 100 || c.none < 10 || c.missing < 10 {
			t.Errorf("%s corpus is too small: %+v", op, *c)
		}
	}
	if len(g.Cases) < 1000 || len(levels) < 8 || !trims[19] || !trims[11] {
		t.Errorf("golden is too small or misses the size gate: %d cases, trim levels %v", len(g.Cases), levels)
	}
	for _, s := range []string{"live", "partial", "stale"} {
		if !sources[s] {
			t.Errorf("no case answers with source %q", s)
		}
	}
}

func TestDifferentialAgainstPythonBrowseRoutes(t *testing.T) {
	var g struct {
		Routes []bnewRoute `json:"routes"`
	}
	bnewReadGz(t, "testdata/browse/golden.json.gz", &g)
	hole := func([]Spec) map[string]Part { return nil }
	accepted, refused := 0, 0
	for _, r := range g.Routes {
		var err error
		switch r.Op {
		case "browse":
			_, _, err = Browse(r.Kind, r.Cat, r.Genre, hole)
		case "section":
			_, _, err = Section(r.Kind, r.Section, hole)
		}
		input := errors.Is(err, ErrBadType) || errors.Is(err, ErrBadCategory) || errors.Is(err, ErrBadGenre) ||
			errors.Is(err, ErrBadSelector) || errors.Is(err, ErrBadSection)
		if r.OK {
			accepted++
			if input || !errors.Is(err, ErrUnavailable) {
				t.Errorf("python accepts %+v, Go: %v", r, err)
			}
		} else {
			refused++
			if !input {
				t.Errorf("python refuses %+v, Go: %v", r, err)
			}
		}
	}
	t.Logf("route differential: %d accepted, %d refused by both", accepted, refused)
	if accepted < 40 || refused < 500 {
		t.Errorf("route corpus is too small: %d accepted, %d refused", accepted, refused)
	}
}
