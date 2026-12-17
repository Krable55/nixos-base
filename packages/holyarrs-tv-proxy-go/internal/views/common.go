// Package views turns decoded HolyArrs Explore JSON into the TV's public view
// values. It is pure: no network, cache, clock or environment. Callers decode
// upstream bodies with Decode, pass fetched times and stale flags in, and get
// typed values (or errors) back.
package views

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"regexp"
	"strings"
	"unicode"

	"holyarrs-tv-proxy-go/internal/text"
)

// Bounds shared by the views, as in the Python proxy.
const (
	HeroCap     = 6
	HomeRows    = 6
	PageRows    = 4
	TailPages   = 7 // tail pages that can lie within home and its five pages
	LastPage    = 5
	CreditCap   = 120
	ItemCap     = 20
	RankedCap   = 10
	StripCap    = 12
	SectionTile = 60
	HeadingCap  = 32
	NameCap     = 60
	SummaryCap  = 320

	HomeBytes = 240 * 1024
	PageBytes = 120 * 1024

	// Region is sent upstream on head, tail and top: the web falls back to US and the TV sends none.
	Region = "US"
)

// Decode is the one way to read an upstream body: json.Number keeps integers
// exact so that Python's int/float distinction can be reproduced, and anything
// after the first value is refused.
func Decode(body []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("views: data after the JSON value")
	}
	return v, nil
}

var intSyntax = regexp.MustCompile(`^-?(?:0|[1-9][0-9]*)$`)

// asInt is Python's `type(v) is int` for a decoded value: only an integer
// json.Number is one (never a bool, float64, string or a number with a fraction
// or exponent). A value past int64 saturates: its sign and order are all that
// callers compare.
func asInt(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok || !intSyntax.MatchString(string(n)) {
		return 0, false
	}
	if i, err := n.Int64(); err == nil {
		return i, true
	}
	if strings.HasPrefix(string(n), "-") {
		return math.MinInt64, true
	}
	return math.MaxInt64, true
}

// objects are the JSON objects of v, if it is an array.
func objects(v any) []map[string]any {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	var out []map[string]any
	for _, entry := range list {
		if obj, ok := entry.(map[string]any); ok {
			out = append(out, obj)
		}
	}
	return out
}

// str is the string in v, or "" if it is not one.
func str(v any) string {
	s, _ := v.(string)
	return s
}

// plain is text.PlainText of a decoded value: "" for a non-string.
func plain(v any, limit int) string { return text.PlainText(str(v), limit) }

// public is text.Public of a decoded value: "" for a non-string or private text.
func public(v any, limit int) string { return text.Public(str(v), limit) }

var tokenSyntax = regexp.MustCompile(`^[a-z_]{1,32}\z`)

func token(v any) string {
	s, ok := v.(string)
	if ok && tokenSyntax.MatchString(s) {
		return s
	}
	return ""
}

var askMarks = map[string]string{"asked": "requested", "approved": "requested", "turned_down": "declined",
	"available": "available"}

// mark is the title's library state: available, requested, declined or "".
func mark(raw map[string]any) string {
	if raw["in_library"] == true {
		return "available"
	}
	if owned, ok := raw["owned_on"].([]any); ok && len(owned) > 0 {
		return "available"
	}
	if ask, ok := raw["ask"].(map[string]any); ok {
		if state, ok := ask["state"].(string); ok {
			return askMarks[state]
		}
	}
	return ""
}

// Sizes and file names as HolyArrs' artwork routes accept them.
const (
	tmdbArt  = `(w92|w154|w185|w300|w342|w500|w780|w1280|h632|original)/([A-Za-z0-9_-]{1,75}\.(?:jpg|png|webp))`
	cacheArt = `([A-Za-z0-9_-]{1,100}(?:\.[A-Za-z0-9_-]{1,20}){0,3}\.(?:jpg|jpeg|png|webp))`
)

var upstreamArt = []struct {
	pattern *regexp.Regexp
	local   string
}{
	{regexp.MustCompile(`^https://image\.tmdb\.org/t/p/` + tmdbArt + `\z`), "/img/t/$1/$2"},
	{regexp.MustCompile(`^/api/v1/artwork/tmdb/` + tmdbArt + `\z`), "/img/t/$1/$2"},
	{regexp.MustCompile(`^/api/v1/artwork/` + cacheArt + `\z`), "/img/c/$1"},
}

// artwork is the proxy's local art path for an upstream address in the allowlist, else "".
func artwork(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	for _, a := range upstreamArt {
		if a.pattern.MatchString(s) {
			return a.pattern.ReplaceAllString(s, a.local)
		}
	}
	return ""
}

var tmdbSize = regexp.MustCompile(`/img/t/[a-z0-9]+/`)

// resize sends the one TMDB size the TV uses; cache art has no size.
func resize(path, size string) string {
	return tmdbSize.ReplaceAllLiteralString(path, "/img/t/"+size+"/")
}

// picture is a tile's art at w780, or "".
func picture(tile map[string]any) string {
	if path := artwork(tile["backdrop"]); path != "" {
		return resize(path, "w780")
	}
	return ""
}

var notKey = regexp.MustCompile(`[^a-z0-9_]+`)

// tileKey is the id part of a tile's name: lower case, other runs as "-", trimmed.
func tileKey(name string) string {
	return strings.Trim(notKey.ReplaceAllLiteralString(text.Lower(name), "-"), "-")
}

// Target is where a tile opens: a category or a genre of a home type.
type Target struct {
	Type  string `json:"type"`
	Cat   string `json:"cat,omitempty"`
	Genre int    `json:"genre,omitempty"`
}

var categorySyntax = regexp.MustCompile(`^[a-z0-9-]{1,40}\z`)

var kindTypes = map[string]string{"movie": "movies", "show": "shows"}

// tileTarget is the tile's browse target from the upstream fields, never from
// its id, or nil. The web opens a mood view the TV has none of.
func tileTarget(home string, tile map[string]any) *Target {
	if mood, ok := tile["mood"].(string); ok && mood != "" {
		return nil
	}
	if category, ok := tile["category"].(string); ok && categorySyntax.MatchString(category) {
		return &Target{Type: home, Cat: category}
	}
	genre, ok := asInt(tile["genre"])
	if !ok || genre < 1 || genre > 999999 {
		return nil
	}
	if home != "all" {
		return &Target{Type: home, Genre: int(genre)}
	}
	// Under all, as the web's browseHref: both kinds, else the tile's own.
	kind := ""
	if tile["both"] == true {
		kind = "all"
	} else if k, ok := tile["kind"].(string); ok {
		kind = kindTypes[k]
	}
	if kind == "" {
		return nil
	}
	return &Target{Type: kind, Genre: int(genre)}
}

// pySpace is Python's str.isspace for text with no controls left in it.
func pySpace(r rune) bool { return unicode.IsSpace(r) }

// summary is at most SummaryCap UTF-16 units, cut between words, with an ellipsis.
func summary(v any) string {
	full := plain(v, text.JSONUnits)
	if text.PlainText(full, SummaryCap) == full {
		return full
	}
	cut := text.PlainText(full, SummaryCap-1)
	if next := full[len(cut):]; next != "" {
		if r := []rune(next)[0]; !pySpace(r) {
			if i := strings.LastIndexFunc(cut, pySpace); i >= 0 {
				cut = cut[:i]
			}
		}
	}
	return strings.TrimRightFunc(cut, pySpace) + "…"
}
