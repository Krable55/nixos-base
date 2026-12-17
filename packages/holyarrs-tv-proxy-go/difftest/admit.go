package difftest

// Admission: the only place a Python-vs-Go difference can be accepted. It takes canonical pairs
// (never raw bytes) and the divergence inventory, and fails closed: an empty corpus, a duplicate
// case, an unknown or unexpected difference, an expected divergence that did not occur, an entry
// whose cited Go regression test does not exist, or a "hit" entry the corpus never reached is an
// error.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Rule says which values one differing field may take on each side (anchored regexps).
type Rule struct {
	Python string `json:"python"`
	Go     string `json:"go"`
}

// Divergence is one documented, admitted Python-vs-Go difference.
type Divergence struct {
	ID        string          `json:"id"`
	Class     string          `json:"class"` // parser | runtime | relay | log
	Input     string          `json:"input"`
	Python    string          `json:"python"`
	Go        string          `json:"go"`
	Rationale string          `json:"rationale"`
	GoTest    string          `json:"go_test"` // "<package dir>:<TestName>[/<subtest text>]"
	Scope     string          `json:"scope"`   // "case": named by a request's Expect; "global": every request
	Corpus    string          `json:"corpus"`  // "hit": the corpus must reach it; "unit": pinned by the Go test only
	Unit      string          `json:"unit_reason,omitempty"`
	Allow     map[string]Rule `json:"allow"`
	Require   []string        `json:"require,omitempty"`
}

// Inventory is divergences.json.
type Inventory struct {
	Divergences []Divergence `json:"divergences"`
}

// DocumentedIDs is the closed set of differences documented by the T6p plan and the T6a2 report.
var DocumentedIDs = []string{"P1", "P2", "P3", "P4", "P5", "P6", "P7", "P8", "P9", "P10", "P11", "P12", "C1", "L1", "L2", "L3"}

var (
	fieldNames   = map[string]bool{"proto": true, "status": true, "headers": true, "framing": true, "body_kind": true, "body": true, "compact_len": true, "calls": true, "logs": true}
	requirements = map[string]bool{"go-refused": true, "py-refused": true, "no-upstream": true, "same-status": true}
	goTestRe     = regexp.MustCompile(`^([a-z0-9_/]+):(Test[A-Za-z0-9_]+)(/.+)?$`)
)

// ParseInventory decodes divergences.json strictly: unknown fields and trailing data are errors.
func ParseInventory(b []byte) (Inventory, error) {
	var inv Inventory
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&inv); err != nil {
		return Inventory{}, fmt.Errorf("divergences: %w", err)
	}
	if dec.More() {
		return Inventory{}, errors.New("divergences: trailing data")
	}
	return inv, nil
}

// ValidateInventory checks the inventory against the documented set and, when root is not "",
// that every cited Go regression test exists in the module at root.
func ValidateInventory(inv Inventory, root string) error {
	if len(inv.Divergences) == 0 {
		return errors.New("divergences: empty inventory")
	}
	documented := map[string]bool{}
	for _, id := range DocumentedIDs {
		documented[id] = true
	}
	seen := map[string]bool{}
	for _, d := range inv.Divergences {
		if !documented[d.ID] {
			return fmt.Errorf("divergences: %q is not a documented difference", d.ID)
		}
		if seen[d.ID] {
			return fmt.Errorf("divergences: duplicate %q", d.ID)
		}
		seen[d.ID] = true
		if d.Class == "" || d.Input == "" || d.Python == "" || d.Go == "" || d.Rationale == "" {
			return fmt.Errorf("divergences: %s: empty description field", d.ID)
		}
		if d.Scope != "case" && d.Scope != "global" {
			return fmt.Errorf("divergences: %s: scope %q", d.ID, d.Scope)
		}
		if d.Corpus != "hit" && d.Corpus != "unit" {
			return fmt.Errorf("divergences: %s: corpus %q", d.ID, d.Corpus)
		}
		if d.Corpus == "unit" && d.Unit == "" {
			return fmt.Errorf("divergences: %s: unit-only entry without a reason", d.ID)
		}
		if d.Corpus == "hit" && len(d.Allow) == 0 {
			return fmt.Errorf("divergences: %s: admits nothing", d.ID)
		}
		for f, r := range d.Allow {
			if !fieldNames[f] {
				return fmt.Errorf("divergences: %s: unknown field %q", d.ID, f)
			}
			for _, p := range []string{r.Python, r.Go} {
				if p == "" {
					return fmt.Errorf("divergences: %s: %s: empty pattern", d.ID, f)
				}
				if _, err := regexp.Compile(anchor(p)); err != nil {
					return fmt.Errorf("divergences: %s: %s: %v", d.ID, f, err)
				}
			}
		}
		for _, q := range d.Require {
			if !requirements[q] {
				return fmt.Errorf("divergences: %s: unknown requirement %q", d.ID, q)
			}
		}
		if err := checkGoTest(d.GoTest, root); err != nil {
			return fmt.Errorf("divergences: %s: %w", d.ID, err)
		}
	}
	for _, id := range DocumentedIDs {
		if !seen[id] {
			return fmt.Errorf("divergences: documented difference %s has no entry", id)
		}
	}
	return nil
}

func anchor(p string) string { return `^(?s:` + p + `)$` }

// checkGoTest resolves "<dir>:<TestName>[/<subtest>]" in the module at root: the function must be
// declared in a _test.go file of that directory, and the subtest text must occur in one of them.
func checkGoTest(ref, root string) error {
	m := goTestRe.FindStringSubmatch(ref)
	if m == nil {
		return fmt.Errorf("go_test %q is not <dir>:<TestName>[/<subtest>]", ref)
	}
	if root == "" {
		return nil
	}
	dir := filepath.Join(root, filepath.FromSlash(m[1]))
	files, _ := filepath.Glob(filepath.Join(dir, "*_test.go"))
	if len(files) == 0 {
		return fmt.Errorf("go_test %q: no test files in %s", ref, m[1])
	}
	found, sub := false, strings.TrimPrefix(m[3], "/")
	subFound := sub == ""
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), f, src, parser.SkipObjectResolution)
		if err != nil {
			return fmt.Errorf("go_test %q: %v", ref, err)
		}
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == m[2] {
				found = true
			}
		}
		if sub != "" && bytes.Contains(src, []byte(sub)) {
			subFound = true
		}
	}
	if !found {
		return fmt.Errorf("go_test %q: %s is not declared", ref, m[2])
	}
	if !subFound {
		return fmt.Errorf("go_test %q: subtest text not found", ref)
	}
	return nil
}

// Case is one request's canonical pair, as the harness produced it.
type Case struct {
	Scenario string    `json:"scenario"`
	Name     string    `json:"name"`
	Expect   string    `json:"expect,omitempty"`
	Kind     string    `json:"kind,omitempty"`
	Py       Canonical `json:"python"`
	Go       Canonical `json:"go"`
	PyEcho   bool      `json:"python_echo,omitempty"`
	GoEcho   bool      `json:"go_echo,omitempty"`
}

// Finding is one case admission refused.
type Finding struct {
	Scenario string `json:"scenario"`
	Name     string `json:"name"`
	Reason   string `json:"reason"`
	Diffs    []Diff `json:"diffs,omitempty"`
}

// Report is the outcome of one admission.
type Report struct {
	Cases      int            `json:"cases"`
	Equal      int            `json:"equal"`    // no difference at all, not even a global one
	Admitted   int            `json:"admitted"` // differences, every one admitted
	Hits       map[string]int `json:"hits"`
	Unhit      []string       `json:"unhit"` // unit-only entries (by design) the corpus did not reach
	Findings   []Finding      `json:"findings"`
	Statuses   map[string]int `json:"statuses"`
	CloseToCap int            `json:"close_to_cap"` // Go view answers above 75 % of their cap
}

// ErrRefused is returned when admission refuses at least one case or the inputs themselves.
var ErrRefused = errors.New("admission refused")

// Admit decides every case. It returns the report and ErrRefused (wrapped) if anything failed.
func Admit(cases []Case, inv Inventory) (Report, error) {
	r := Report{Hits: map[string]int{}, Statuses: map[string]int{}}
	if len(cases) == 0 {
		return r, fmt.Errorf("%w: no case", ErrRefused)
	}
	if len(inv.Divergences) == 0 {
		return r, fmt.Errorf("%w: empty inventory", ErrRefused)
	}
	byID := map[string]Divergence{}
	var globals []Divergence
	for _, d := range inv.Divergences {
		if _, dup := byID[d.ID]; dup {
			return r, fmt.Errorf("%w: duplicate divergence %s", ErrRefused, d.ID)
		}
		byID[d.ID] = d
		if d.Scope == "global" {
			globals = append(globals, d)
		}
	}
	seen := map[string]bool{}
	for _, c := range cases {
		r.Cases++
		key := c.Scenario + "\x00" + c.Name
		fail := func(reason string, diffs []Diff) {
			r.Findings = append(r.Findings, Finding{c.Scenario, c.Name, reason, diffs})
		}
		if c.Scenario == "" || c.Name == "" {
			fail("unnamed case", nil)
			continue
		}
		if seen[key] {
			fail("duplicate case", nil)
			continue
		}
		seen[key] = true
		r.Statuses[fmt.Sprintf("%d/%d", c.Py.Status, c.Go.Status)]++
		if c.PyEcho || c.GoEcho {
			fail("the answer echoes request bytes", nil)
			continue
		}
		if msg := GoSizeCheck(c.Kind, c.Go); msg != "" {
			fail(msg, nil)
			continue
		}
		if limit, ok := viewCaps[c.Kind]; ok && c.Go.Status == 200 && c.Go.RawLen*4 > limit*3 {
			r.CloseToCap++
		}
		diffs := Compare(c.Py, c.Go)
		if len(diffs) == 0 {
			if c.Expect != "" {
				fail("expected divergence "+c.Expect+" did not occur", nil)
				continue
			}
			r.Equal++
			continue
		}
		// Global entries remove the differences they admit, wherever they occur.
		var rest []Diff
		globalHit := map[string]bool{}
		for _, df := range diffs {
			admitted := false
			for _, g := range globals {
				if rule, ok := g.Allow[df.Field]; ok && match(rule.Python, df.Python) && match(rule.Go, df.Go) {
					admitted, globalHit[g.ID] = true, true
					break
				}
			}
			if !admitted {
				rest = append(rest, df)
			}
		}
		if c.Expect == "" {
			if len(rest) > 0 {
				fail("unknown difference", rest)
				continue
			}
			for id := range globalHit {
				r.Hits[id]++
			}
			r.Admitted++
			continue
		}
		d, ok := byID[c.Expect]
		if !ok {
			fail("expects unknown divergence "+c.Expect, rest)
			continue
		}
		if d.Scope != "case" || d.Corpus != "hit" {
			fail("expects divergence "+c.Expect+" that no request may name", rest)
			continue
		}
		if len(rest) == 0 {
			fail("expected divergence "+c.Expect+" did not occur", nil)
			continue
		}
		var bad []Diff
		for _, df := range rest {
			rule, ok := d.Allow[df.Field]
			if !ok || !match(rule.Python, df.Python) || !match(rule.Go, df.Go) {
				bad = append(bad, df)
			}
		}
		if len(bad) > 0 {
			fail("difference outside divergence "+c.Expect, bad)
			continue
		}
		if msg := requireAll(d.Require, c); msg != "" {
			fail("divergence "+c.Expect+": "+msg, rest)
			continue
		}
		for id := range globalHit {
			r.Hits[id]++
		}
		r.Hits[c.Expect]++
		r.Admitted++
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		d := byID[id]
		switch {
		case d.Corpus == "hit" && r.Hits[id] == 0:
			r.Findings = append(r.Findings, Finding{Reason: "divergence " + id + " is marked hit but the corpus never reached it"})
		case d.Corpus == "unit":
			r.Unhit = append(r.Unhit, id)
		}
	}
	if len(r.Findings) > 0 {
		return r, fmt.Errorf("%w: %d finding(s)", ErrRefused, len(r.Findings))
	}
	return r, nil
}

func match(pattern, v string) bool {
	re, err := regexp.Compile(anchor(pattern))
	return err == nil && re.MatchString(v)
}

func requireAll(reqs []string, c Case) string {
	for _, q := range reqs {
		switch q {
		case "go-refused":
			if c.Go.Status < 400 {
				return "go did not refuse"
			}
		case "py-refused":
			if c.Py.Status < 400 && !(c.Py.Framing == "raw" && strings.Contains(c.Py.Body, `"error"`)) {
				return "python did not refuse"
			}
		case "no-upstream":
			if len(c.Py.Calls) > 0 || len(c.Go.Calls) > 0 {
				return "an upstream call was made"
			}
		case "same-status":
			if c.Py.Status != c.Go.Status {
				return "statuses differ"
			}
		default:
			return "unknown requirement " + q
		}
	}
	return ""
}
