package text

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
	"unicode"
)

// isLetterRune lives here, not in private.go: the production scanner has no use for it and
// only this reference implementation needs it.
func isLetterRune(r rune) bool { return isTokenRune(r) && !(r >= '0' && r <= '9') }

// oldLongToken is the pre-T8b quadratic longToken, kept verbatim as the reference
// predicate. The linear longToken must agree with it on every input.
func oldLongToken(s string) bool {
	rs := []rune(s)
	for i := 0; i < len(rs); {
		if !isTokenRune(rs[i]) {
			i++
			continue
		}
		j := i
		for j < len(rs) && isTokenRune(rs[j]) {
			j++
		}
		for p := i; p+40 <= j; p++ {
			k := p
			for k < len(rs) && isLetterRune(rs[k]) {
				k++
			}
			if k < len(rs) && unicode.IsDigit(rs[k]) {
				return true
			}
		}
		i = j
	}
	return false
}

// Runes that sit on a boundary of the predicate: token letters, ASCII digits, C0 and
// C1 controls, non-ASCII Unicode digits (Nd) that end a run but satisfy the lookahead,
// digit-like runes that are not Nd, folding targets and an invalid byte.
var boundaryRunes = []string{
	"a", "Z", "_", "-", "0", "9",
	"\x00", "\t", "\n", "\x1f", " ", "\x7f",
	"\u0080", "\u0085", "\u009f", " ",
	"٣", "۳", "०", "０", "\U0001d7ce", "᠐", // Nd outside ASCII
	"²", "Ⅳ", "①", // No / Nl: not \d
	"İ", "ı", "ſ", "K", "é", "\xff",
}

func longTokenTable() []string {
	var cases []string
	for _, n := range []int{0, 1, 38, 39, 40, 41, 79, 80} {
		for _, b := range boundaryRunes {
			letters := strings.Repeat("a", n)
			cases = append(cases,
				letters+b, b+letters, letters+b+"1", "1"+b+letters,
				letters+b+strings.Repeat("b", 40-min(n, 40)),
				strings.Repeat("-", n)+b, b+strings.Repeat("_", n)+b,
				strings.Repeat("a", n/2)+"7"+strings.Repeat("b", n-n/2)+b,
			)
		}
	}
	// Long runs: no digit, an inner digit, a trailing ASCII, C0, C1 or Unicode digit.
	// 20k runs cost the quadratic reference about 60 ms each.
	r := strings.Repeat("x", 20000)
	cases = append(cases, r, r+"5", r+" ", r+"\x00", r+"\u0085", r+"٣", r+"０",
		r+"²", r[:10000]+"8"+r[10000:], "8"+r, r+"٣x", r+"\xff9")
	// 80k: the F-T8-02 run with no digit (about 3.6 s in the reference) and its digit edges.
	r = strings.Repeat("x", 80000)
	return append(cases, r, r+"٣", r+"\u0085")
}

func TestLongTokenMatchesOldReference(t *testing.T) {
	for _, s := range longTokenTable() {
		ins := []string{s}
		if f := asciiFold.Replace(s); f != s {
			ins = append(ins, f)
		}
		for _, in := range ins {
			if got, want := longToken(in), oldLongToken(in); got != want {
				t.Errorf("longToken(%.60q len %d) = %v, old reference %v", in, len(in), got, want)
			}
		}
	}
}

// pythonGolden is one case answered by the pinned Python oracle's PRIVATE pattern
// (explore.py). in is a list of [text, repeat] parts so long runs stay small on disk.
type pythonGolden struct {
	Parts   [][2]any `json:"parts"`
	Private bool     `json:"private"`
	Long    bool     `json:"long"`
}

func (g pythonGolden) text(t *testing.T) string {
	var b strings.Builder
	for _, p := range g.Parts {
		s, ok1 := p[0].(string)
		n, ok2 := p[1].(float64)
		if !ok1 || !ok2 {
			t.Fatalf("bad golden part %v", p)
		}
		b.WriteString(strings.Repeat(s, int(n)))
	}
	return b.String()
}

// The goldens are made by .swarm/evidence/T8b/tools/gen_goldens.py on Python 3.14.6:
// private is PRIVATE.search, long is its last alternative alone.
func TestLongTokenMatchesPythonGoldens(t *testing.T) {
	raw, err := os.ReadFile("testdata/longtoken_python.json")
	if err != nil {
		t.Fatal(err)
	}
	var goldens []pythonGolden
	if err := json.Unmarshal(raw, &goldens); err != nil {
		t.Fatal(err)
	}
	if len(goldens) < 100 {
		t.Fatalf("only %d goldens", len(goldens))
	}
	for _, g := range goldens {
		s := g.text(t)
		if got := longToken(asciiFold.Replace(s)); got != g.Long {
			t.Errorf("longToken(%.60q len %d) = %v, Python %v", s, len(s), got, g.Long)
		}
		if got := Private(s); got != g.Private {
			t.Errorf("Private(%.60q len %d) = %v, Python %v", s, len(s), got, g.Private)
		}
	}
}

func minDuration(n int, f func()) time.Duration {
	best := time.Duration(1<<63 - 1)
	for range n {
		t0 := time.Now()
		f()
		best = min(best, time.Since(t0))
	}
	return best
}

// F-T8-02: the old scan was quadratic (80k letters: 3.6 s). Bounds are loose enough for
// -race and a loaded machine, and far below any quadratic cost.
func TestLongTokenIsLinear(t *testing.T) {
	letters := strings.Repeat("a", 80000)
	if d := minDuration(1, func() { longToken(letters) }); d > 100*time.Millisecond {
		t.Fatalf("longToken on 80k letters took %v", d)
	}
	small, big := strings.Repeat("a", 1<<17), strings.Repeat("a", 1<<20)
	ts := minDuration(7, func() { longToken(small) })
	tb := minDuration(7, func() { longToken(big) })
	t.Logf("longToken: %d letters %v, %d letters %v, ratio %.1f (linear 8, quadratic 64)",
		len(small), ts, len(big), tb, float64(tb)/float64(max(ts, 1)))
	if tb > 24*max(ts, 50*time.Microsecond) {
		t.Fatalf("8x input cost %v vs %v: not linear", tb, ts)
	}
	// Public scans the whole untrusted string, up to the 2 MiB JSON cap. A ratio, not a
	// wall-clock bound: -race slows PlainText and the regexp about 30x, but linearly.
	quarter, huge := strings.Repeat("a", 256<<10), strings.Repeat("a", 2<<20)
	pq := minDuration(3, func() { Public(quarter, 400) })
	ph := minDuration(1, func() { Public(huge, 400) })
	t.Logf("Public: 256 KiB %v, 2 MiB %v, ratio %.1f", pq, ph, float64(ph)/float64(max(pq, 1)))
	if ph > 24*pq {
		t.Fatalf("Public 8x input cost %v vs %v: not linear", ph, pq)
	}
}
