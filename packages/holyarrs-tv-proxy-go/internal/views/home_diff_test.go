package views

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// canon is the sorted-key, ASCII-escaped compact form gen_golden.py hashes.
func canon(b *strings.Builder, v any) {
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
			case r < 0x20 || r > 0x7e && r != 0x7f:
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
			canon(b, e)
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
			canon(b, k)
			b.WriteByte(':')
			canon(b, v[k])
		}
		b.WriteByte('}')
	default:
		panic(fmt.Sprintf("canon: %T", v))
	}
}

func digestBody(t testing.TB, body []byte) string {
	t.Helper()
	v, err := Decode(body)
	if err != nil {
		t.Fatalf("encoded body does not decode: %v", err)
	}
	var b strings.Builder
	canon(&b, v)
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

type goldenCase struct {
	Name    string                     `json:"name"`
	Kind    string                     `json:"kind"`
	Raw     map[string]json.RawMessage `json:"raw"`
	Stale   []string                   `json:"stale"`
	Fetched map[string]int64           `json:"fetched"`
	Ops     []int                      `json:"ops"`
	Want    struct {
		Ops   []*string    `json:"ops"`
		Calls [][][]string `json:"calls"`
	} `json:"want"`
}

type goldenV1 struct {
	Name    string                     `json:"name"`
	Bodies  map[string]json.RawMessage `json:"bodies"`
	Stale   []string                   `json:"stale"`
	Fetched map[string]int64           `json:"fetched"`
	Want    *string                    `json:"want"`
}

type golden struct {
	Cases []goldenCase `json:"cases"`
	V1    []goldenV1   `json:"v1"`
}

func loadGoldenFile(t testing.TB) golden {
	t.Helper()
	file, err := os.Open("testdata/home/golden.json.gz")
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
	var g golden
	if err := json.Unmarshal(body, &g); err != nil {
		t.Fatal(err)
	}
	return g
}

func loadGolden(t testing.TB) []goldenCase { return loadGoldenFile(t).Cases }

func TestDifferentialAgainstPythonHomeV1(t *testing.T) {
	cases := loadGoldenFile(t).V1
	answered, refused := 0, 0
	for _, c := range cases {
		results := map[string]V1Result{}
		for row, raw := range c.Bodies {
			items, err := ParseV1Items(mustDecode(t, string(raw)))
			if err != nil {
				continue // the row could not be read: a hole
			}
			at := base
			if v, ok := c.Fetched[row]; ok {
				at = time.Unix(v, 0)
			}
			results[row] = V1Result{Fetched: at, Stale: slices.Contains(c.Stale, row), Items: items}
		}
		_, body, err := HomeV1(results)
		if c.Want == nil {
			refused++
			if err == nil {
				t.Errorf("%s: Go answered, Python did not: %s", c.Name, body)
			}
			continue
		}
		answered++
		if err != nil {
			t.Errorf("%s: Go failed (%v), Python answered", c.Name, err)
		} else if got := digestBody(t, body); got != *c.Want {
			t.Errorf("%s: answers differ\n  go: %s", c.Name, body)
		}
	}
	t.Logf("v1 differential: %d cases (%d answered by both, %d refused by both)", len(cases), answered, refused)
	if len(cases) < 150 || answered < 100 || refused < 5 {
		t.Errorf("v1 golden is too small: %d cases, %d answered, %d refused", len(cases), answered, refused)
	}
}

func (c goldenCase) fake(t testing.TB) *fake {
	f := &fake{raws: map[string]any{}, fetched: map[string]time.Time{}, stale: map[string]bool{}}
	for path, raw := range c.Raw {
		f.raws[path] = mustDecode(t, string(raw))
	}
	for path, at := range c.Fetched {
		f.fetched[path] = time.Unix(at, 0)
	}
	for _, path := range c.Stale {
		f.stale[path] = true
	}
	return f
}

func TestDifferentialAgainstPythonHomeV2(t *testing.T) {
	cases := loadGolden(t)
	var ok, none, compared, callsCompared int
	trimmed := map[string]bool{} // "op:items kept a row" for every trimmed answer
	for _, c := range cases {
		f := c.fake(t)
		for i, op := range c.Ops {
			want := c.Want.Ops[i]
			if want != nil && strings.HasPrefix(*want, "error") {
				t.Fatalf("%s: the oracle raised %s: regenerate with inputs it can answer", c.Name, *want)
			}
			before := len(f.calls)
			var body []byte
			var err error
			if op == 0 {
				_, body, err = Home(c.Kind, f.load)
			} else {
				_, body, err = Page(c.Kind, op, f.load)
			}
			if want == nil {
				none++
				if err == nil {
					t.Errorf("%s op %d: Go answered, Python did not: %s", c.Name, op, body)
				} else if err != ErrUnavailable {
					t.Errorf("%s op %d: err = %v", c.Name, op, err)
				}
			} else {
				ok++
				if err != nil {
					t.Errorf("%s op %d: Go failed (%v), Python answered", c.Name, op, err)
				} else if got := digestBody(t, body); got != *want {
					t.Errorf("%s op %d: answers differ (python --case N shows the input)\n  go: %s", c.Name, op, body)
				}
			}
			if err == nil {
				var resp struct {
					Rows []struct{ Items []json.RawMessage } `json:"rows"`
				}
				if json.Unmarshal(body, &resp) == nil && len(resp.Rows) > 0 && len(resp.Rows[0].Items) < ItemCap && len(resp.Rows[0].Items) > 0 {
					trimmed[fmt.Sprintf("%d:%d", op/1, len(resp.Rows[0].Items))] = true
				}
			}
			compared++
			var calls [][]string
			for _, call := range f.calls[before:] {
				calls = append(calls, call)
			}
			if !slices.EqualFunc(calls, c.Want.Calls[i], slices.Equal) {
				t.Errorf("%s op %d: loader calls %v, python %v", c.Name, op, calls, c.Want.Calls[i])
			}
			callsCompared++
		}
	}
	t.Logf("differential: %d cases, %d ops compared (%d answered by both, %d refused by both), %d call sequences compared", len(cases), compared, ok, none, callsCompared)
	var kept []string
	for k := range trimmed {
		kept = append(kept, k)
	}
	sort.Strings(kept)
	t.Logf("trim points reached (op:items a row): %v", kept)
	for _, want := range []string{"0:19", "0:18", "1:19", "1:18"} {
		if !trimmed[want] {
			t.Errorf("no case trims to %s: the size gate's boundary is not covered", want)
		}
	}
	if len(cases) < 650 || ok < 2000 || none < 1000 {
		t.Errorf("golden is too small: %d cases, %d answered, %d refused", len(cases), ok, none)
	}
}

func TestGoldenHasNoLoneSurrogates(t *testing.T) {
	// Go decodes a lone surrogate escape to U+FFFD where Python keeps the surrogate: such
	// inputs cannot be compared, so the generator must not make them.
	for _, c := range loadGolden(t) {
		for path, raw := range c.Raw {
			v := mustDecode(t, string(raw))
			again, _ := json.Marshal(v)
			if !utf8.Valid(raw) || bytes.Contains(again, []byte("\ufffd")) || bytes.Contains(again, []byte("\xef\xbf\xbd")) || strings.ContainsRune(string(again), '\ufffd') {
				t.Errorf("%s %s holds a lone surrogate", c.Name, path)
			}
		}
	}
}
