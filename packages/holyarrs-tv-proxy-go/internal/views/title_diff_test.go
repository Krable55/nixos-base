package views

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"math/big"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ttldCanon is the sorted-key, ASCII-escaped compact form the generator hashes (Python's json.dumps with
// sort_keys and ensure_ascii), with every integral number written as an integer: Python writes a float 7.0
// where Go writes 7.
func ttldCanon(b *strings.Builder, v any) {
	switch v := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(v))
	case json.Number:
		b.WriteString(ttldNumber(v))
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
					b.WriteString(`\u` + ttldHex(0xD800+(r>>10)) + `\u` + ttldHex(0xDC00+(r&0x3FF)))
				} else {
					b.WriteString(`\u` + ttldHex(r))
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
			ttldCanon(b, e)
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
			ttldCanon(b, k)
			b.WriteByte(':')
			ttldCanon(b, v[k])
		}
		b.WriteByte('}')
	default:
		panic("canon: unexpected type")
	}
}

func ttldHex(r rune) string {
	s := strconv.FormatInt(int64(r), 16)
	return strings.Repeat("0", 4-len(s)) + s
}

// ttldNumber is n as an integer if it is integral, else the shortest decimal.
func ttldNumber(n json.Number) string {
	if i, ok := asInt(n); ok && !strings.ContainsAny(string(n), ".eE") {
		_ = i
		if string(n) == "-0" {
			return "0"
		}
		return string(n)
	}
	r, ok := new(big.Rat).SetString(string(n))
	if !ok {
		panic("number " + string(n))
	}
	if r.IsInt() {
		return r.Num().String()
	}
	f, _ := r.Float64()
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func ttldDigest(t testing.TB, body []byte) string {
	t.Helper()
	v, err := Decode(body)
	if err != nil {
		t.Fatalf("encoded body does not decode: %v", err)
	}
	var b strings.Builder
	ttldCanon(&b, v)
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// ttldPySize is len(body) as Python's explore.encode counts it: Go writes U+2028 and U+2029 as six-byte
// escapes where Python keeps their three UTF-8 bytes, and writes an integral float without Python's ".0".
func ttldPySize(body []byte, integralFloats int) int {
	return len(body) - 3*(bytes.Count(body, []byte(` `))+bytes.Count(body, []byte(` `))) + 2*integralFloats
}

type ttldWant struct {
	Result string     `json:"result"`
	Size   *int       `json:"size"`
	Flo    int        `json:"flo"`
	Source *string    `json:"source"`
	Calls  [][]string `json:"calls"`
	Paths  [][]string `json:"paths"`
}

type ttldCase struct {
	Name    string                 `json:"name"`
	Op      string                 `json:"op"`
	Kind    string                 `json:"kind"`
	Ident   string                 `json:"ident"`
	Season  *string                `json:"season"`
	Raw     map[string]int         `json:"raw"`
	Status  map[string]int         `json:"status"`
	Fetched map[string]json.Number `json:"fetched"`
	Stale   []string               `json:"stale"`
	Bytes   *int                   `json:"bytes"`
	Want    ttldWant               `json:"want"`
}

type ttldRoute struct {
	Op     string `json:"op"`
	Kind   string `json:"kind"`
	Ident  string `json:"ident"`
	Season string `json:"season"`
	OK     bool   `json:"ok"`
}

type ttldPrim struct {
	Raw        string          `json:"raw"`
	Whole110   json.RawMessage `json:"whole110"`
	Whole09999 json.RawMessage `json:"whole09999"`
	Whole1e15  json.RawMessage `json:"whole1e15"`
	Number10   json.RawMessage `json:"number10"`
	Number100  json.RawMessage `json:"number100"`
	Day        json.RawMessage `json:"day"`
}

type ttldGolden struct {
	Cases  []ttldCase        `json:"cases"`
	Bodies []json.RawMessage `json:"bodies"`
	Routes []ttldRoute       `json:"routes"`
	Labels []struct {
		Stage, Kind, Ident, Label string
	} `json:"labels"`
	Primitives []ttldPrim `json:"primitives"`
}

func ttldRead(t testing.TB) *ttldGolden {
	t.Helper()
	file, err := os.Open("testdata/title/golden.json.gz")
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
	var g ttldGolden
	if err := json.Unmarshal(body, &g); err != nil {
		t.Fatal(err)
	}
	return &g
}

// ttldTime is a Python epoch (a whole number or a float) as a time.
func ttldTime(v json.Number) time.Time {
	f, _ := v.Float64()
	sec := math.Floor(f)
	return time.Unix(int64(sec), int64((f-sec)*1e9))
}

// ttldFake is the Loader of a case: the bodies, the statuses, fetched times and stale paths of the oracle's catalog.
type ttldFake struct {
	c      ttldCase
	bodies map[string]any
	calls  [][]string
	paths  [][]string
}

func (f *ttldFake) load(specs []Spec) map[string]Part {
	var names, paths []string
	out := map[string]Part{}
	for _, s := range specs {
		names, paths = append(names, s.Name), append(paths, s.Path)
	}
	f.calls, f.paths = append(f.calls, names), append(f.paths, paths)
	for _, s := range specs {
		if status := f.c.Status[s.Path]; status != 0 {
			if (status == 404 || status == 400) && TitleFinal(s.Path) {
				out[s.Name] = Part{Fetched: ttldBase, Value: Absent{}}
			}
			continue
		}
		raw, ok := f.bodies[s.Path]
		if !ok {
			continue
		}
		value := s.Parse(raw)
		if value == nil {
			continue
		}
		fetched := ttldBase
		if at, ok := f.c.Fetched[s.Path]; ok {
			fetched = ttldTime(at)
		}
		out[s.Name] = Part{Fetched: fetched, Value: value, Stale: slices.Contains(f.c.Stale, s.Path)}
	}
	return out
}

var ttldBase = time.Unix(1768478400, 0)

// limit is the Go size limit that is the case's Python limit: Python counts two bytes more for each integral float.
func (c ttldCase) limit() int {
	limit := TitleBytes
	if c.Op == "season" {
		limit = SeasonBytes
	}
	if c.Bytes != nil {
		limit = *c.Bytes
	}
	return limit - 2*c.Want.Flo
}

func (c ttldCase) run(t testing.TB, g *ttldGolden, decoded map[int]any) (fake *ttldFake, resp any, body []byte, err error) {
	fake = &ttldFake{c: c, bodies: map[string]any{}}
	for path, idx := range c.Raw {
		v, ok := decoded[idx]
		if !ok {
			var derr error
			v, derr = Decode(g.Bodies[idx])
			if derr != nil {
				t.Fatalf("%s: body %d: %v", c.Name, idx, derr)
			}
			decoded[idx] = v
		}
		fake.bodies[path] = v
	}
	limit := c.limit()
	switch c.Op {
	case "title":
		resp, body, err = titleWithinAny(c.Kind, c.Ident, fake.load, limit)
	case "season":
		resp, body, err = seasonWithinAny(c.Ident, *c.Season, fake.load, limit)
	default:
		t.Fatalf("%s: op %q", c.Name, c.Op)
	}
	return
}

func titleWithinAny(kind, ident string, load Loader, limit int) (any, []byte, error) {
	r, b, err := titleWithin(kind, ident, ttlLabel(), load, limit)
	return r, b, err
}

func seasonWithinAny(ident, season string, load Loader, limit int) (any, []byte, error) {
	r, b, err := seasonWithin(ident, season, ttlLabel(), load, limit)
	return r, b, err
}

func TestDifferentialAgainstPythonTitleAndSeason(t *testing.T) {
	g := ttldRead(t)
	decoded := map[int]any{}
	type tally struct{ answered, missing, rejected int }
	counts := map[string]*tally{"title": {}, "season": {}}
	sizes, sources := 0, map[string]map[string]int{"title": {}, "season": {}}
	titleTrims, seasonTrims := map[int]bool{}, map[int]bool{}
	trimmedCases, atLimit := 0, 0
	for n, c := range g.Cases {
		fake, resp, body, err := c.run(t, g, decoded)
		tl := counts[c.Op]
		switch {
		case c.Want.Result == "missing":
			tl.missing++
			if !errors.Is(err, ErrMissing) {
				t.Errorf("case %d %s (%s %s:%s): python raised Missing, Go: %v", n, c.Name, c.Op, c.Kind, c.Ident, err)
			}
		case strings.HasPrefix(c.Want.Result, "rejected:"):
			tl.rejected++
			if !errors.Is(err, ErrUnavailable) {
				t.Errorf("case %d %s (%s %s:%s): python rejected (%s), Go: %v", n, c.Name, c.Op, c.Kind, c.Ident, c.Want.Result, err)
			}
		case strings.HasPrefix(c.Want.Result, "error"):
			t.Fatalf("case %d: the oracle raised %s: regenerate with inputs it can answer", n, c.Want.Result)
		default:
			tl.answered++
			if err != nil {
				t.Errorf("case %d %s (%s %s:%s): Go failed (%v), python answered", n, c.Name, c.Op, c.Kind, c.Ident, err)
			} else if got := ttldDigest(t, body); got != c.Want.Result {
				t.Errorf("case %d %s (%s %s:%s): answers differ (python gen_golden.py --case %d shows the input)\n  go: %.700s", n, c.Name, c.Op, c.Kind, c.Ident, n, body)
			} else if got, want := ttldPySize(body, c.Want.Flo), *c.Want.Size; got != want {
				t.Errorf("case %d %s (%s): encoded size %d, python %d", n, c.Name, c.Op, got, want)
			} else {
				sizes++
				var wire struct {
					Source string                  `json:"source"`
					Count  *int                    `json:"count"`
					Eps    []any                   `json:"episodes"`
					Rows   []struct{ Items []any } `json:"rows"`
				}
				_ = json.Unmarshal(body, &wire)
				sources[c.Op][wire.Source]++
				if c.Bytes != nil {
					trimmedCases++
					switch r := resp.(type) {
					case *TitleResponse:
						for _, row := range r.Rows {
							if len(row.Items) < ItemCap-2 {
								titleTrims[len(row.Items)] = true
							}
						}
					case *SeasonResponse:
						if len(r.Episodes) < r.Count {
							seasonTrims[len(r.Episodes)] = true
						}
					}
					if len(body) == c.limit() || ttldPySize(body, c.Want.Flo) == *c.Bytes {
						atLimit++
					}
				}
			}
		}
		if !slices.EqualFunc(fake.calls, c.Want.Calls, slices.Equal) {
			t.Errorf("case %d %s (%s): loader names %v, python %v", n, c.Name, c.Op, fake.calls, c.Want.Calls)
		}
		if !slices.EqualFunc(fake.paths, c.Want.Paths, slices.Equal) {
			t.Errorf("case %d %s (%s): loader paths %v, python %v", n, c.Name, c.Op, fake.paths, c.Want.Paths)
		}
	}
	t.Logf("title/season differential: %d cases; title %+v, season %+v; %d exact sizes compared; sources %v; %d size-gate cases, %d exactly at their limit; title trim levels %d, season ladder steps %d",
		len(g.Cases), *counts["title"], *counts["season"], sizes, sources, trimmedCases, atLimit, len(titleTrims), len(seasonTrims))
	for _, op := range []string{"title", "season"} {
		if c := counts[op]; c.answered < 1000 || c.missing < 50 || c.rejected < 100 {
			t.Errorf("%s corpus is too small: %+v", op, *c)
		}
		for _, s := range []string{"live", "partial", "stale"} {
			if sources[op][s] < 100 {
				t.Errorf("%s: only %d cases answer with source %q", op, sources[op][s], s)
			}
		}
	}
	if len(g.Cases) < 5000 || len(titleTrims) < 8 || len(seasonTrims) < 6 || trimmedCases < 800 || atLimit < 100 {
		t.Errorf("golden is too small or misses the size gate: %d cases, %d title trim levels, %d season steps, %d gate cases, %d at the limit",
			len(g.Cases), len(titleTrims), len(seasonTrims), trimmedCases, atLimit)
	}
}

func TestDifferentialAgainstPythonTitleRoutes(t *testing.T) {
	g := ttldRead(t)
	hole := func([]Spec) map[string]Part { return nil }
	accepted, refused := map[string]int{}, map[string]int{}
	for _, r := range g.Routes {
		var err error
		switch r.Op {
		case "title":
			_, _, err = TitlePage(r.Kind, r.Ident, ttlLabel(), hole)
		case "season":
			_, _, err = SeasonPage(r.Ident, r.Season, ttlLabel(), hole)
		}
		input := errors.Is(err, ErrBadKind) || errors.Is(err, ErrBadID) || errors.Is(err, ErrBadSeason)
		if r.OK {
			accepted[r.Op]++
			if input || !errors.Is(err, ErrUnavailable) {
				t.Errorf("python accepts %+v, Go: %v", r, err)
			}
		} else {
			refused[r.Op]++
			if !input {
				t.Errorf("python refuses %+v, Go: %v", r, err)
			}
		}
	}
	t.Logf("route differential: accepted %v, refused %v by both", accepted, refused)
	for _, op := range []string{"title", "season"} {
		if accepted[op] < 40 || refused[op] < 1000 {
			t.Errorf("%s route corpus is too small: %d accepted, %d refused", op, accepted[op], refused[op])
		}
	}
}

func TestDifferentialAgainstPythonTitleLabels(t *testing.T) {
	g := ttldRead(t)
	label := ttlLabel()
	for _, l := range g.Labels {
		if got := label(l.Stage, l.Kind, l.Ident); got != l.Label {
			t.Errorf("label(%q,%q,%q) = %q, python %q", l.Stage, l.Kind, l.Ident, got, l.Label)
		}
	}
	if len(g.Labels) < 2000 {
		t.Errorf("only %d labels", len(g.Labels))
	}
}

func TestDifferentialAgainstPythonTitlePrimitives(t *testing.T) {
	g := ttldRead(t)
	same := func(got *float64, want json.RawMessage) bool {
		if string(want) == "null" {
			return got == nil
		}
		var f float64
		if err := json.Unmarshal(want, &f); err != nil || got == nil {
			return false
		}
		return *got == f
	}
	whole := func(v any, low, high int64) *float64 {
		if n, ok := titleWhole(v, low, high); ok {
			f := float64(n)
			return &f
		}
		return nil
	}
	exact := func(v any, low, high int64, want json.RawMessage) bool {
		n, ok := titleWhole(v, low, high)
		if string(want) == "null" {
			return !ok
		}
		return ok && string(want) == strconv.FormatInt(n, 10)
	}
	for _, p := range g.Primitives {
		v, err := Decode([]byte(p.Raw))
		if err != nil {
			t.Fatalf("%q: %v", p.Raw, err)
		}
		_ = whole
		if !exact(v, 1, 10, p.Whole110) || !exact(v, 0, 9999, p.Whole09999) || !exact(v, 1, 1e15, p.Whole1e15) {
			t.Errorf("whole of %s differs: python %s %s %s", p.Raw, p.Whole110, p.Whole09999, p.Whole1e15)
		}
		for _, c := range []struct {
			high float64
			want json.RawMessage
		}{{10, p.Number10}, {100, p.Number100}} {
			var got *float64
			if f, ok := titleNumber(v, c.high); ok {
				got = &f
			}
			if !same(got, c.want) {
				t.Errorf("number(%s, %v) = %v, python %s", p.Raw, c.high, got, c.want)
			}
		}
		if got, want := titleDay(v), string(p.Day); (want == "null" && got != "") || (want != "null" && strconv.Quote(got) != ttldJSONQuote(want)) {
			t.Errorf("day(%s) = %q, python %s", p.Raw, got, want)
		}
	}
	if len(g.Primitives) < 1000 {
		t.Errorf("only %d primitives", len(g.Primitives))
	}
}

// ttldJSONQuote is a JSON string literal as a Go one, if it has no characters Go quotes differently.
func ttldJSONQuote(raw string) string {
	var s string
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return raw
	}
	return strconv.Quote(s)
}
