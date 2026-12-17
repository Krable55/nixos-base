package views

import (
	"encoding/json"
	"testing"
)

func ttlNum(s string) any { return json.Number(s) }

func TestTitleWholeIsPythonsTypeIsIntInRange(t *testing.T) {
	for _, c := range []struct {
		v        any
		low, hi  int64
		want     int64
		wantOK   bool
		describe string
	}{
		{ttlNum("5"), 1, 10, 5, true, "inside"}, {ttlNum("1"), 1, 10, 1, true, "low edge"}, {ttlNum("10"), 1, 10, 10, true, "high edge"},
		{ttlNum("0"), 1, 10, 0, false, "below"}, {ttlNum("11"), 1, 10, 0, false, "above"}, {ttlNum("-3"), 0, 10, 0, false, "negative"},
		{ttlNum("0"), 0, 9999, 0, true, "zero where zero is allowed"}, {ttlNum("5.0"), 1, 10, 0, false, "a float is not an int"},
		{ttlNum("5e0"), 1, 10, 0, false, "an exponent is a float"}, {true, 0, 10, 0, false, "a bool is not an int"},
		{false, 0, 10, 0, false, "false is not an int"}, {"5", 1, 10, 0, false, "a string"}, {nil, 1, 10, 0, false, "null"},
		{ttlNum("99999999999999999999"), 1, 1 << 53, 0, false, "past int64 is above"},
		{ttlNum("-99999999999999999999"), -(1 << 62), 10, 0, false, "past int64 below is below"},
		{float64(5), 1, 10, 0, false, "a Go float is not a decoded int"}, {[]any{}, 1, 10, 0, false, "a list"},
		{ttlNum("9007199254740993"), 1, 1 << 60, 9007199254740993, true, "exact above 2^53"},
	} {
		got, ok := titleWhole(c.v, c.low, c.hi)
		if ok != c.wantOK || (ok && got != c.want) {
			t.Errorf("%s: titleWhole(%v,%d,%d) = %d,%v want %d,%v", c.describe, c.v, c.low, c.hi, got, ok, c.want, c.wantOK)
		}
	}
}

func TestTitleNumberIsOneDecimalAboveZeroAtMostHigh(t *testing.T) {
	for _, c := range []struct {
		v    any
		high float64
		want float64
		ok   bool
	}{
		{ttlNum("7.25"), 10, 7.2, true}, {ttlNum("7.35"), 10, 7.3, true}, {ttlNum("0.05"), 10, 0.1, true}, {ttlNum("0.25"), 10, 0.2, true},
		{ttlNum("0.35"), 10, 0.3, true}, {ttlNum("9.96"), 10, 10, true}, {ttlNum("10.0"), 10, 10, true}, {ttlNum("10"), 10, 10, true},
		{ttlNum("0.04"), 10, 0, true}, {ttlNum("4.45"), 10, 4.5, true}, {ttlNum("99.95"), 100, 100, true}, {ttlNum("0.15"), 10, 0.1, true},
		{ttlNum("0.45"), 10, 0.5, true}, {ttlNum("8.85"), 10, 8.8, true}, {ttlNum("7"), 10, 7, true}, {ttlNum("2.5"), 10, 2.5, true},
		{ttlNum("10.04"), 10, 0, false}, {ttlNum("10.01"), 10, 0, false}, {ttlNum("11"), 10, 0, false}, {ttlNum("0"), 10, 0, false},
		{ttlNum("0.0"), 10, 0, false}, {ttlNum("-1"), 10, 0, false}, {ttlNum("-0.0"), 10, 0, false}, {ttlNum("1e400"), 10, 0, false},
		{ttlNum("-1e400"), 10, 0, false}, {ttlNum("1e-400"), 10, 0, false}, {ttlNum("1e1"), 10, 10, true}, {ttlNum("5E-1"), 10, 0.5, true},
		{ttlNum("99999999999999999999999"), 10, 0, false}, {true, 10, 0, false}, {false, 10, 0, false}, {"7", 10, 0, false}, {nil, 10, 0, false},
		{[]any{ttlNum("7")}, 10, 0, false}, {map[string]any{}, 10, 0, false},
	} {
		got, ok := titleNumber(c.v, c.high)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("titleNumber(%v,%v) = %v,%v want %v,%v", c.v, c.high, got, ok, c.want, c.ok)
		}
	}
}

func TestTitleDayIsTheFirstTenCharactersIfTheyAreADate(t *testing.T) {
	for _, c := range []struct {
		v    any
		want string
	}{
		{"2026-11-24", "2026-11-24"}, {"2026-11-24T10:00:00Z", "2026-11-24"}, {"2026-11-24 and more", "2026-11-24"},
		{"2026-13-45", "2026-13-45"}, {"0000-00-00", "0000-00-00"}, {"2026-11-2", ""}, {"2026-1-24x", ""}, {"", ""}, {" 2026-11-24", ""},
		{"2026/11/24", ""}, {"２０２６-11-24", ""}, {"٢٠٢٦-11-24", ""}, {"2026-11-24\n", "2026-11-24"}, {"abcd-ef-gh", ""},
		{"2026-11-2é", ""}, {"2026-11-24é", "2026-11-24"}, {"é026-11-24", ""}, {"\U0001F600026-11-24", ""}, {nil, ""}, {20261124, ""},
		{ttlNum("20261124"), ""}, {true, ""}, {[]any{"2026-11-24"}, ""},
	} {
		if got := titleDay(c.v); got != c.want {
			t.Errorf("titleDay(%#v) = %q, want %q", c.v, got, c.want)
		}
	}
}

// Python compares an upstream value with ==: 1.0 and True equal 1, and False equals 0.
func TestTitleSameNumberIsPythonEquality(t *testing.T) {
	for _, c := range []struct {
		v    any
		n    int
		want bool
	}{
		{ttlNum("1"), 1, true}, {ttlNum("1.0"), 1, true}, {ttlNum("1e0"), 1, true}, {ttlNum("1.00"), 1, true}, {ttlNum("10E-1"), 1, true},
		{ttlNum("2"), 1, false}, {ttlNum("1.5"), 1, false}, {ttlNum("1.0000000000000001"), 1, true}, {ttlNum("0"), 0, true}, {ttlNum("-0"), 0, true},
		{ttlNum("-0.0"), 0, true}, {ttlNum("0.0"), 0, true}, {ttlNum("0"), 1, false}, {true, 1, true}, {true, 0, false}, {false, 0, true},
		{false, 1, false}, {true, 2, false}, {"1", 1, false}, {nil, 0, false}, {nil, 1, false}, {[]any{}, 0, false}, {map[string]any{}, 0, false},
		{ttlNum("99999999999999999999"), 1, false}, {ttlNum("1e400"), 1, false}, {ttlNum("100"), 100, true}, {ttlNum("100.0"), 100, true},
		{ttlNum("999"), 999, true}, {ttlNum("1000"), 999, false},
	} {
		if got := titleSameNumber(c.v, c.n); got != c.want {
			t.Errorf("titleSameNumber(%#v,%d) = %v, want %v", c.v, c.n, got, c.want)
		}
	}
}
