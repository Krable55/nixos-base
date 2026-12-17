package text

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

func hostileSeeds(f *testing.F) {
	for _, s := range []string{
		"", "plain", "http://x", "ht\x00tp://x", "a​@​b", "\xed\xa0\x80", "\xff", "😀😀😀",
		"hak_ı", "key =", "٣.٢.١.٠", strings.Repeat("a", 39) + "٣",
		"é́́", "‮http", "bearer\x85x", "localhostx",
	} {
		f.Add(s, 7)
	}
}

func FuzzPlainTextAndPublic(f *testing.F) {
	hostileSeeds(f)
	f.Fuzz(func(t *testing.T, s string, limit int) {
		limit %= 300
		if limit < 0 {
			limit = -limit
		}
		plain := PlainText(s, limit)
		if !utf8.ValidString(plain) {
			t.Fatalf("PlainText(%q) invalid UTF-8", s)
		}
		if Units(plain) > limit {
			t.Fatalf("PlainText(%q, %d) has %d units", s, limit, Units(plain))
		}
		if plain != strings.TrimSpace(plain) {
			t.Fatalf("PlainText(%q) not trimmed: %q", s, plain)
		}
		for _, r := range plain {
			if unicode.Is(unicode.Cc, r) {
				t.Fatalf("PlainText(%q) kept control %U", s, r)
			}
		}
		// A string that is a prefix-cut of valid text never splits a pair: round trip is stable.
		if again := PlainText(plain, limit); again != plain {
			t.Fatalf("PlainText not idempotent: %q -> %q", plain, again)
		}
		public := Public(s, limit)
		if public != "" && (Private(public) || Private(PlainText(s, JSONUnits))) {
			t.Fatalf("Public(%q, %d) = %q is private", s, limit, public)
		}
		if public != "" && public != plain {
			t.Fatalf("Public must be PlainText or empty: %q vs %q", public, plain)
		}
	})
}

func FuzzDecodeTerm(f *testing.F) {
	for _, s := range []string{"ab", "%00%00", "caf%C3%A9", "cafe%CC%81", "%ED%A0%80ab", "a%2", "%E2%80%8Bab", "%F0%9F%98%80"} {
		f.Add(s, 0)
	}
	f.Fuzz(func(t *testing.T, raw string, _ int) {
		term, err := DecodeTerm(raw)
		if err != nil {
			if term != "" {
				t.Fatalf("error with term %q", term)
			}
			return
		}
		if !utf8.ValidString(term) || !norm.NFC.IsNormalString(term) {
			t.Fatalf("DecodeTerm(%q) = %q not valid NFC", raw, term)
		}
		if n := Units(term); n < MinTermUnits || n > MaxTermUnits {
			t.Fatalf("DecodeTerm(%q) = %q has %d units", raw, term, n)
		}
		if strings.Join(strings.Fields(term), " ") != term {
			t.Fatalf("DecodeTerm(%q) = %q not collapsed", raw, term)
		}
		for _, r := range term {
			if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) {
				t.Fatalf("DecodeTerm(%q) kept control or format %U", raw, r)
			}
		}
		if again, err := NormalizeTerm(term); err != nil || again != term {
			t.Fatalf("DecodeTerm(%q) = %q not idempotent: %q %v", raw, term, again, err)
		}
	})
}

func FuzzIDs(f *testing.F) {
	hostileSeeds(f)
	f.Fuzz(func(t *testing.T, s string, _ int) {
		id := RowID(s)
		if len(id) == 0 || len(id) > 64 || id[0] == '_' || id[0] == ':' || id[0] == '-' {
			t.Fatalf("RowID(%q) = %q", s, id)
		}
		for i := 0; i < len(id); i++ {
			c := id[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == ':' || c == '-') {
				t.Fatalf("RowID(%q) = %q has %q", s, id, c)
			}
		}
		if hue := TileHue(s); len(hue) != 7 || hue[0] != '#' {
			t.Fatalf("TileHue(%q) = %q", s, hue)
		}
		if got := TileID(s, "kind", map[string]bool{Slug(s): true}); len(got) > 64 {
			t.Fatalf("TileID too long: %q", got)
		}
	})
}

// FuzzLongTokenMatchesOld compares longToken with the old quadratic reference on raw
// strings, before and after the ASCII fold Private applies.
func FuzzLongTokenMatchesOld(f *testing.F) {
	hostileSeeds(f)
	f.Add(strings.Repeat("a", 40)+"٣", 0)
	f.Add(strings.Repeat("a", 40)+"\u0085", 0)
	f.Fuzz(func(t *testing.T, s string, _ int) {
		if len(s) > 1<<12 {
			return
		}
		for _, in := range []string{s, asciiFold.Replace(s)} {
			if got, want := longToken(in), oldLongToken(in); got != want {
				t.Fatalf("longToken(%q) = %v, old reference %v", in, got, want)
			}
		}
	})
}

// FuzzLongTokenRuns builds strings from runs of boundary runes, so token runs of 40 or
// more meet ASCII, C0, C1 and Unicode digit boundaries far more often than random text.
func FuzzLongTokenRuns(f *testing.F) {
	f.Add([]byte{0, 40, 4, 1})
	f.Add([]byte{0, 39, 16, 1})
	f.Add([]byte{2, 20, 4, 1, 1, 19})
	f.Fuzz(func(t *testing.T, data []byte) {
		var b strings.Builder
		for i := 0; i+1 < len(data) && b.Len() < 1<<12; i += 2 {
			b.WriteString(strings.Repeat(boundaryRunes[int(data[i])%len(boundaryRunes)], int(data[i+1])%90))
		}
		s := b.String()
		for _, in := range []string{s, asciiFold.Replace(s)} {
			if got, want := longToken(in), oldLongToken(in); got != want {
				t.Fatalf("longToken(%q) = %v, old reference %v", in, got, want)
			}
		}
	})
}
