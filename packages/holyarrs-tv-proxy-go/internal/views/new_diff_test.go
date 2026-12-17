package views

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"holyarrs-tv-proxy-go/internal/text"
)

type bnewNewCase struct {
	Name    string                     `json:"name"`
	Kind    string                     `json:"kind"`
	Ops     []int                      `json:"ops"`
	Raw     map[string]json.RawMessage `json:"raw"`
	Fetched map[string]json.Number     `json:"fetched"`
	Stale   []string                   `json:"stale"`
	Now     json.Number                `json:"now"`
	Want    []struct {
		Result any        `json:"result"`
		Calls  [][]string `json:"calls"`
		Size   *int       `json:"size"`
		Limit  *int       `json:"limit"`
		Rows   *int       `json:"rows"`
		Source *string    `json:"source"`
		Kept   *bool      `json:"kept"`
	} `json:"want"`
}

func (c bnewNewCase) fake(t testing.TB) *bnewFake {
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
	f.now = bnewTime(c.Now)
	return f
}

func TestDifferentialAgainstPythonNewPopular(t *testing.T) {
	var g struct {
		Cases []bnewNewCase `json:"cases"`
	}
	bnewReadGz(t, "testdata/new/golden.json.gz", &g)
	var compared, answered, none, unkept, kept, trimmed, quirk, exactSizes int
	trims := map[string]bool{}
	for _, c := range g.Cases {
		f := c.fake(t)
		if len(c.Want) != len(c.Ops) {
			t.Fatalf("%s: %d ops, %d answers", c.Name, len(c.Ops), len(c.Want))
		}
		for i, op := range c.Ops {
			want := c.Want[i]
			before := len(f.calls)
			var body []byte
			var err error
			var rows int
			var keptNow bool
			if op == 0 {
				var resp *PopularResponse
				resp, body, err = NewPopular(c.Kind, f.load)
				if resp != nil {
					rows, keptNow = len(resp.Rows), resp.Kept()
				}
			} else {
				var resp *PopularPageResponse
				resp, body, err = NewPopularRows(c.Kind, op, f.load)
				if resp != nil {
					rows, keptNow = len(resp.Rows), resp.Kept()
				}
			}
			compared++
			switch w := want.Result.(type) {
			case nil:
				none++
				if !errors.Is(err, ErrUnavailable) {
					t.Errorf("%s op %d: python answered nothing, Go: %v %.300s", c.Name, op, err, body)
				}
			case string:
				if len(w) > 5 && w[:5] == "error" {
					t.Fatalf("%s op %d: the oracle raised %s: regenerate with inputs it can answer", c.Name, op, w)
				}
				answered++
				switch {
				case err != nil:
					t.Errorf("%s op %d: Go failed (%v), python answered", c.Name, op, err)
				case *want.Size > *want.Limit:
					// Python adds "partial" after its size check and may end up to three bytes over its
					// limit; Go checks the bytes it sends, so it drops one more row.
					quirk++
					if len(body) > *want.Limit || rows != *want.Rows-1 {
						t.Errorf("%s op %d: python overflows its limit (%d > %d); Go sent %d rows in %d bytes, python %d rows", c.Name, op, *want.Size, *want.Limit, rows, len(body), *want.Rows)
					}
				case bnewDigest(t, body) != w:
					t.Errorf("%s op %d: answers differ (python gen_golden.py --case N shows the input)\n  go: %.600s", c.Name, op, body)
				default:
					if got := bnewPySize(body); got != *want.Size {
						t.Errorf("%s op %d: encoded size %d, python %d", c.Name, op, got, *want.Size)
					} else {
						exactSizes++
					}
					if len(body) > *want.Limit {
						t.Errorf("%s op %d: %d bytes sent over the %d limit", c.Name, op, len(body), *want.Limit)
					}
					if keptNow != *want.Kept {
						t.Errorf("%s op %d: kept = %v, python %v", c.Name, op, keptNow, *want.Kept)
					}
					if keptNow {
						kept++
					} else {
						unkept++
					}
					if op > 0 && *want.Source == "partial" && rows < PopularPageRows && rows > 0 {
						trimmed++
						trims[*want.Source+string(rune('0'+rows))] = true
					}
				}
			}
			if calls := f.calls[before:]; !slices.EqualFunc(calls, want.Calls, slices.Equal) {
				t.Errorf("%s op %d: loader calls %v, python %v", c.Name, op, calls, want.Calls)
			}
		}
	}
	t.Logf("new differential: %d cases, %d ops compared (%d answered, %d refused by both), %d exact sizes, %d kept, %d unkept, %d trimmed pages %v, %d python limit overflows",
		len(g.Cases), compared, answered, none, exactSizes, kept, unkept, trimmed, trims, quirk)
	if len(g.Cases) < 900 || compared < 1800 || none < 400 || unkept < 150 || kept < 1000 || trimmed < 20 {
		t.Errorf("golden is too small: %d cases %d ops, %d refused, %d unkept, %d kept, %d trimmed", len(g.Cases), compared, none, unkept, kept, trimmed)
	}
}

func TestDifferentialAgainstPythonPopularPlainText(t *testing.T) {
	var g struct {
		Plain [][3]json.RawMessage `json:"plain"`
	}
	bnewReadGz(t, "testdata/new/golden.json.gz", &g)
	same, failClosed := 0, 0
	for _, row := range g.Plain {
		var input, want string
		var limit int
		if json.Unmarshal(row[0], &input) != nil || json.Unmarshal(row[1], &limit) != nil || json.Unmarshal(row[2], &want) != nil {
			t.Fatalf("bad row %s", row)
		}
		got := popularPlain(input, limit)
		switch {
		case got == want:
			same++
		case got == "" && text.Private(popularFold(input)):
			// text.Private is stricter than Python's PRIVATE where RE2's ASCII-only \b sees a word
			// edge that Python does not (".localß"); text.Public also refuses a clean text whose own
			// cut is private ("localhostx" cut to "localhost"). Both fail closed, as T1 documents.
			failClosed++
		case got == "" && text.Private(want):
			failClosed++
		default:
			t.Errorf("popularPlain(%q, %d) = %q, python %q", input, limit, got, want)
		}
	}
	t.Logf("plain differential: %d strings, %d identical, %d where Go fails closed on a cut", len(g.Plain), same, failClosed)
	if len(g.Plain) < 15000 || failClosed > 200 {
		t.Errorf("corpus has %d strings; %d fail-closed cuts is more than expected", len(g.Plain), failClosed)
	}
}
