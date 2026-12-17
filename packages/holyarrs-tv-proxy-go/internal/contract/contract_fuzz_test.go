package contract

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func FuzzEncodeAndFit(f *testing.F) {
	for _, s := range []string{"", "plain", "<&>", "  ", "😀", "\xff\xfe", "a\x00b", strings.Repeat("é", 50)} {
		f.Add(s, 120, 7)
	}
	f.Fuzz(func(t *testing.T, s string, limit, count int) {
		count = count%40 + 40 // 1..79 after the shift below
		if count < 1 {
			count = 1
		}
		v := map[string]any{"s": s, "list": []string{s, s}}
		body, err := Encode(v)
		if err != nil {
			t.Fatalf("Encode(%q): %v", s, err)
		}
		if !utf8.Valid(body) || !json.Valid(body) || strings.HasSuffix(string(body), "\n") {
			t.Fatalf("Encode(%q) = %q is not compact valid JSON", s, body)
		}
		var back map[string]any
		if json.Unmarshal(body, &back) != nil || (utf8.ValidString(s) && back["s"] != s) {
			t.Fatalf("Encode(%q) does not round trip: %q", s, body)
		}
		if n, _ := Size(v); n != len(body) {
			t.Fatalf("Size %d != %d", n, len(body))
		}
		trim := func(n int) []string {
			out := make([]string, n)
			for i := range out {
				out[i] = s
			}
			return out
		}
		got, enc, err := Fit(limit, trim(count), count-1, trim)
		if err != nil || len(got) < 1 {
			t.Fatalf("Fit returned %d items, %v", len(got), err)
		}
		if size, _ := Size(got); size != len(enc) {
			t.Fatalf("Fit body size %d != %d", len(enc), size)
		}
		if len(enc) > limit && len(got) != 1 {
			t.Fatalf("Fit kept %d items over limit %d (%d bytes)", len(got), limit, len(enc))
		}
		if len(got) < count {
			if bigger, _ := Size(trim(len(got) + 1)); bigger <= limit {
				t.Fatalf("Fit stopped at %d but %d fits", len(got), len(got)+1)
			}
		}
	})
}
