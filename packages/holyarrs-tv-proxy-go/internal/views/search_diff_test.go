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

	"holyarrs-tv-proxy-go/internal/text"
)

// srchCanon is the sorted-key, ASCII-escaped compact form the generator hashes (Python's
// json.dumps(sort_keys=True, ensure_ascii=True)).
func srchCanon(b *strings.Builder, v any) {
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
			srchCanon(b, e)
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
			srchCanon(b, k)
			b.WriteByte(':')
			srchCanon(b, v[k])
		}
		b.WriteByte('}')
	default:
		panic(fmt.Sprintf("canon: %T", v))
	}
}

func srchDigest(t testing.TB, body []byte) string {
	t.Helper()
	v, err := Decode(body)
	if err != nil {
		t.Fatalf("encoded body does not decode: %v", err)
	}
	var b strings.Builder
	srchCanon(&b, v)
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// srchPySize is len(body) as Python's explore.encode counts it: Go writes U+2028 and U+2029 as six-byte escapes
// where Python keeps their three UTF-8 bytes.
func srchPySize(body []byte) int {
	return len(body) - 3*(bytes.Count(body, []byte(` `))+bytes.Count(body, []byte(` `)))
}

func srchReadGz(t testing.TB, into any) {
	t.Helper()
	file, err := os.Open("testdata/search/golden.json.gz")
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

// srchTime is a Python epoch (a whole number or a float) as a time.
func srchTime(v json.Number) time.Time {
	f, _ := v.Float64()
	sec := math.Floor(f)
	return time.Unix(int64(sec), int64((f-sec)*1e9))
}

type srchCase struct {
	Name    string                     `json:"name"`
	Kind    string                     `json:"kind"`
	Q       *string                    `json:"q"`
	Raw     map[string]json.RawMessage `json:"raw"`
	Fetched map[string]json.Number     `json:"fetched"`
	Stale   []string                   `json:"stale"`
	Limit   *int                       `json:"limit"`
	Pub     [][3]json.RawMessage       `json:"pub"`
	Want    struct {
		Result string     `json:"result"`
		Size   int        `json:"size"`
		Rows   int        `json:"rows"`
		Source string     `json:"source"`
		Limit  int        `json:"limit"`
		Calls  [][]string `json:"calls"`
	} `json:"want"`
}

func (c srchCase) fake(t testing.TB) *srchFake {
	bodies := map[string]string{}
	for path, raw := range c.Raw {
		bodies[path] = string(raw)
	}
	f := srchNewFake(t, bodies)
	for path, at := range c.Fetched {
		f.fetched[path] = srchTime(at)
	}
	for _, path := range c.Stale {
		f.stale[path] = true
	}
	return f
}

// srchAnswer asks the Go builder what the oracle was asked: its body, rows, source and error.
func srchAnswer(c srchCase, f *srchFake) (body []byte, rows int, source string, err error) {
	limit := SearchBytes
	if c.Limit != nil {
		limit = *c.Limit
	}
	label := srchLabel()
	switch {
	case c.Kind == "people" && c.Q == nil:
		var r *PeopleResponse
		r, body, err = PeopleLibrary(f.load)
		if r != nil {
			rows, source = len(r.Rows), r.Source
		}
	case c.Kind == "people":
		var r *PeopleResponse
		r, body, err = PeopleSearch(*c.Q, label, f.load)
		if r != nil {
			rows, source = len(r.Rows), r.Source
		}
	default:
		var r *SearchResponse
		r, body, err = searchWithin(c.Kind, *c.Q, label, f.load, limit)
		if r != nil {
			rows, source = len(r.Rows), r.Source
		}
	}
	return
}

func TestDifferentialAgainstPythonSearch(t *testing.T) {
	var g struct {
		Cases []srchCase `json:"cases"`
	}
	srchReadGz(t, &g)
	var answered, rejected400, refused503, trimmed, exact, failClosed, people, library, stale, partial int
	for _, c := range g.Cases {
		f := c.fake(t)
		body, rows, source, err := srchAnswer(c, f)
		switch {
		case strings.HasPrefix(c.Want.Result, "error"):
			t.Fatalf("%s: the oracle raised %s: regenerate with inputs it can answer", c.Name, c.Want.Result)
		case c.Want.Result == "rejected:400":
			rejected400++
			if !errors.Is(err, text.ErrBadTerm) || body != nil {
				t.Errorf("%s: python 400, Go %v", c.Name, err)
			}
		case c.Want.Result == "rejected:503":
			refused503++
			if !errors.Is(err, ErrUnavailable) || body != nil {
				t.Errorf("%s: python 503, Go %v %.200s", c.Name, err, body)
			}
		default:
			answered++
			// A name or department that Go's stricter privacy check drops whole (text.Public) changes the answer by
			// design; the case is then held to "no leak" only, and counted.
			strict := false
			for _, p := range c.Pub {
				var in, want string
				var cap int
				if json.Unmarshal(p[0], &in) != nil || json.Unmarshal(p[1], &cap) != nil || json.Unmarshal(p[2], &want) != nil {
					t.Fatalf("%s: bad pub row", c.Name)
				}
				if got := public(in, cap); got != want {
					if got != "" {
						t.Errorf("%s: public(%q, %d) = %q, python %q", c.Name, in, cap, got, want)
					}
					strict = true
				}
			}
			if err != nil {
				t.Errorf("%s: Go failed (%v), python answered %s", c.Name, err, c.Want.Result[:12])
				break
			}
			if c.Kind == "people" {
				people++
				if c.Q == nil {
					library++
				}
			}
			if strict {
				failClosed++
				break
			}
			switch source {
			case "stale":
				stale++
			case "partial":
				partial++
			}
			if got := srchDigest(t, body); got != c.Want.Result {
				t.Errorf("%s: answers differ (python gen_golden.py --case N shows the input)\n  go: %.700s", c.Name, body)
				break
			}
			if got := srchPySize(body); got != c.Want.Size {
				t.Errorf("%s: encoded size %d, python %d", c.Name, got, c.Want.Size)
			} else {
				exact++
			}
			limit := SearchBytes
			if c.Limit != nil {
				limit = *c.Limit
			}
			if c.Want.Limit != limit {
				t.Errorf("%s: limit %d, python %d", c.Name, limit, c.Want.Limit)
			}
			if rows != c.Want.Rows || source != c.Want.Source {
				t.Errorf("%s: %d rows %q, python %d %q", c.Name, rows, source, c.Want.Rows, c.Want.Source)
			}
			if c.Limit != nil && source == "partial" && c.Kind != "people" {
				trimmed++
			}
		}
		if !slices.EqualFunc(f.paths, c.Want.Calls, slices.Equal) {
			t.Errorf("%s: loader calls %v, python %v", c.Name, f.paths, c.Want.Calls)
		}
	}
	t.Logf("search differential: %d cases (%d answered, %d refused 400, %d refused 503), %d exact sizes, %d trimmed/partial at a patched limit, %d stale, %d partial, %d people (%d library), %d held to no-leak where Go's privacy check is stricter",
		len(g.Cases), answered, rejected400, refused503, exact, trimmed, stale, partial, people, library, failClosed)
	if len(g.Cases) < 1400 || answered < 900 || rejected400 < 100 || refused503 < 200 || trimmed < 100 || stale < 100 || partial < 100 || library < 10 || failClosed > 120 {
		t.Errorf("golden is too small or too lenient: %d cases, %d answered, %d/%d refused, %d trimmed, %d stale, %d partial, %d library, %d fail-closed", len(g.Cases), answered,
			rejected400, refused503, trimmed, stale, partial, library, failClosed)
	}
}

func TestDifferentialAgainstPythonDecodeTerm(t *testing.T) {
	var g struct {
		Terms [][2]string `json:"terms"`
	}
	srchReadGz(t, &g)
	var ok, refused int
	for _, row := range g.Terms {
		got, err := text.DecodeTerm(row[0])
		switch {
		case row[1] == "rejected:400":
			refused++
			if !errors.Is(err, text.ErrBadTerm) {
				t.Errorf("DecodeTerm(%q) = %q, python 400", row[0], got)
			}
		case err != nil || got != row[1]:
			t.Errorf("DecodeTerm(%q) = %q (%v), python %q", row[0], got, err, row[1])
		default:
			ok++
		}
	}
	t.Logf("term differential: %d raw terms, %d identical, %d refused by both", len(g.Terms), ok, refused)
	if len(g.Terms) < 8000 || ok < 3000 || refused < 1000 {
		t.Errorf("corpus too small: %d terms %d ok %d refused", len(g.Terms), ok, refused)
	}
}

func TestDifferentialAgainstPythonPublicText(t *testing.T) {
	var g struct {
		Pub [][3]json.RawMessage `json:"pub"`
	}
	srchReadGz(t, &g)
	same, strict := 0, 0
	for _, row := range g.Pub {
		var in, want string
		var cap int
		if json.Unmarshal(row[0], &in) != nil || json.Unmarshal(row[1], &cap) != nil || json.Unmarshal(row[2], &want) != nil {
			t.Fatalf("bad row %s", row)
		}
		switch got := public(in, cap); {
		case got == want:
			same++
		case got == "":
			// text.Public checks the cut again and RE2's \b is ASCII-only: both fail closed, as T1 documents.
			strict++
		default:
			t.Errorf("public(%q, %d) = %q, python %q", in, cap, got, want)
		}
	}
	t.Logf("public text differential: %d strings, %d identical, %d where Go fails closed", len(g.Pub), same, strict)
	if len(g.Pub) < 8000 || strict > 400 {
		t.Errorf("corpus has %d strings; %d fail-closed is more than expected", len(g.Pub), strict)
	}
}

func TestDifferentialAgainstPythonTopMatches(t *testing.T) {
	var g struct {
		Top []struct {
			Term   string      `json:"term"`
			Movies [][2]string `json:"movies"`
			Shows  [][2]string `json:"shows"`
			Want   []string    `json:"want"`
		} `json:"top"`
	}
	srchReadGz(t, &g)
	full := 0
	for i, c := range g.Top {
		entries := func(rows [][2]string) []Entry {
			var out []Entry
			for _, r := range rows {
				out = append(out, Entry{ID: r[0], Title: Title{Title: r[1]}})
			}
			return out
		}
		got := srchEntryIDs(searchTop(c.Term, entries(c.Movies), entries(c.Shows)))
		if !slices.Equal(got, c.Want) {
			t.Errorf("top %d (%q): %v, python %v", i, c.Term, got, c.Want)
		}
		if len(c.Want) == SearchTopCap {
			full++
		}
	}
	t.Logf("top-matches differential: %d cases, %d at the cap of %d", len(g.Top), full, SearchTopCap)
	if len(g.Top) < 1500 || full < 300 {
		t.Errorf("corpus too small: %d cases, %d at the cap", len(g.Top), full)
	}
}
