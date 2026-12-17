package text

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// Lower is full Unicode lower-casing with context (final sigma), the closest match
// to Python str.lower() and the JS toLocaleLowerCase the contract names. The
// caller must not rely on case folding (casefold) semantics.
func Lower(s string) string { return cases.Lower(language.Und).String(s) }

// Slug is s in the characters of an id: lower case, other runs as one "-", no
// leading "_", ":" or "-", no trailing "-", at most 64.
func Slug(s string) string {
	lower := Lower(s)
	var b strings.Builder
	pending := false
	for i := 0; i < len(lower); i++ {
		c := lower[i]
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == ':' || c == '-' {
			if pending {
				b.WriteByte('-')
				pending = false
			}
			b.WriteByte(c)
		} else {
			pending = true
		}
	}
	if pending {
		b.WriteByte('-')
	}
	out := strings.TrimRight(strings.TrimLeft(b.String(), "_:-"), "-")
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

// RowID is an id matching ^[a-z0-9][a-z0-9_:-]{0,63}$ that depends on the upstream
// id alone. A usable upstream id is kept; a changed one gets a digest so that
// look-alikes stay distinct.
func RowID(upstream string) string {
	base := Slug(upstream)
	if base == upstream && base != "" {
		return base
	}
	sum := sha256.Sum256([]byte(upstream))
	digest := hex.EncodeToString(sum[:])[:10]
	if base == "" {
		base = "row"
	}
	if len(base) > 53 {
		base = base[:53]
	}
	return base + "-" + digest
}

// TileID is a strip tile id, numbered if another tile has it.
func TileID(wanted, kind string, taken map[string]bool) string {
	base := Slug(wanted)
	if base == "" {
		base = kind
	}
	id := base
	for number := 1; taken[id]; {
		number++
		suffix := fmt.Sprintf("-%d", number)
		cut := base
		if len(cut) > 64-len(suffix) {
			cut = cut[:64-len(suffix)]
		}
		id = cut + suffix
	}
	return id
}

// Adapted from search-browse.ts (TILE_HUES) of HolyArrs, as in the Python proxy.
var tileHues = [...]string{"#d0202a", "#b3123e", "#8e1f4f", "#6d2a8a", "#c2410c", "#9f1d35", "#3f6a8a",
	"#b91c1c", "#7a1d6b", "#2c7a7b", "#c0263f", "#a3402b"}

// TileHue is the tile's colour: FNV-1a over the lower-cased name, taking the
// first UTF-16 unit of each code point.
func TileHue(name string) string {
	h := uint32(2166136261)
	for _, r := range Lower(name) {
		code := uint32(r)
		if code > 0xFFFF {
			code = 0xD800 + (code-0x10000)>>10
		}
		h = (h ^ code) * 16777619
	}
	return tileHues[h%uint32(len(tileHues))]
}
