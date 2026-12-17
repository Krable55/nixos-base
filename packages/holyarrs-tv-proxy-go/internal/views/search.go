package views

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"unicode"

	"holyarrs-tv-proxy-go/internal/contract"
	"holyarrs-tv-proxy-go/internal/text"
)

// ErrNoLabeler: the builder was given no part labeler. A labeler is how part names stay free of the
// search term, so there is no default.
var ErrNoLabeler = errors.New("views: no search labeler")

// SearchLabeler names a search part from its kind and the normalized term. The name is what a
// cache keeps and a log shows, so it must never contain the term.
type SearchLabeler func(kind, term string) string

// NewSearchLabeler is the Python proxy's label: "search <kind> <16 hex digits>", a keyed digest of
// the lower-cased term. A key is new at each start; nothing needs it to last.
func NewSearchLabeler(key []byte) SearchLabeler {
	key = append([]byte(nil), key...)
	return func(kind, term string) string {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(text.Lower(term)))
		return "search " + kind + " " + hex.EncodeToString(mac.Sum(nil))[:16]
	}
}

// searchGroup is one lookup of a search: the kind of its titles, the upstream path before the term,
// the answer key and row id, and the row heading.
type searchGroup struct{ kind, prefix, key, heading string }

var (
	searchMovies = searchGroup{"movie", "/api/v1/titles/lookup?term=", "movies", "Movies"}
	searchShows  = searchGroup{"show", "/api/v1/shows/lookup?term=", "shows", "TV Shows"}
)

// searchScopes are the groups a search type asks for, in order.
var searchScopes = map[string][]searchGroup{
	"all": {searchMovies, searchShows}, "movies": {searchMovies}, "shows": {searchShows},
}

// searchQuote is Python's quote(s, safe=""): every byte but a letter, digit or "_.-~" is %XX.
func searchQuote(s string) string {
	const hexDigits = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-' || c == '~' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hexDigits[c>>4])
		b.WriteByte(hexDigits[c&15])
	}
	return b.String()
}

// SearchSpecs is the normalized term and the upstream parts a search of kind (all, movies or shows)
// for raw q needs, in the order they are asked for. raw is the q of a target the route package has
// matched; a term the Python proxy refuses with 400 is text.ErrBadTerm.
func SearchSpecs(kind, raw string, label SearchLabeler) (string, []Spec, error) {
	groups, ok := searchScopes[kind]
	if !ok {
		return "", nil, ErrBadType
	}
	if label == nil {
		return "", nil, ErrNoLabeler
	}
	term, err := text.DecodeTerm(raw)
	if err != nil {
		return "", nil, err
	}
	specs := make([]Spec, 0, len(groups))
	for _, g := range groups {
		specs = append(specs, Spec{Name: label(g.kind, term), Path: g.prefix + searchQuote(term), Parse: g.parse})
	}
	return term, specs, nil
}

// SearchResult is a parsed lookup answer: its usable titles in upstream order, at most ItemCap, each
// id once. It may be empty. It is what a search Spec's Parse makes for a usable body.
type SearchResult struct{ Entries []Entry }

// parse is the group's parser: nil for a body that is not a lookup answer, else a *SearchResult.
func (g searchGroup) parse(raw any) any {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	listed, ok := obj[g.key]
	if !ok {
		return nil
	}
	if listed == nil { // an empty Go slice may be sent as null
		listed = []any{}
	}
	if _, ok := listed.([]any); !ok {
		return nil
	}
	var entries []Entry
	seen := map[string]bool{}
	for _, item := range objects(listed) {
		entry, ok := g.item(item)
		if ok && len(entries) < ItemCap && !seen[entry.ID] {
			seen[entry.ID] = true
			entries = append(entries, entry)
		}
	}
	return &SearchResult{Entries: entries}
}

// item is the title of a lookup item. Hidden items and items without a TMDB id are dropped. Only the
// named fields are handed on, so nothing else of an item can reach a title.
func (g searchGroup) item(raw map[string]any) (Entry, bool) {
	if raw["hidden"] == true {
		return Entry{}, false
	}
	var number any
	if ids, ok := raw["ids"].(map[string]any); ok {
		number = ids["tmdb"]
		if _, isInt := asInt(number); isInt {
			number = string(number.(json.Number))
		}
	}
	owned := false
	if id, ok := asInt(raw["title_id"]); ok {
		owned = id > 0
	} else if s, ok := raw["title_id"].(string); ok {
		owned = s != ""
	}
	view := map[string]any{"kind": g.kind, "tmdb_id": number, "in_library": owned}
	for _, field := range []string{"name", "overview", "year", "genres", "poster", "backdrop", "owned_on", "ask"} {
		view[field] = raw[field]
	}
	return ParseTitle(view)
}

// SearchTopCap is the most entries of the top-matches row.
const SearchTopCap = 6

// searchTop is at most SearchTopCap of the movies and shows, as HolyArrs' rankTop orders them: the first
// exact name of each group, then what remains of the groups in turn.
func searchTop(term string, movies, shows []Entry) []Entry {
	wanted := text.Lower(strings.TrimFunc(term, searchSpace)) // lower case, not case folding: JS toLocaleLowerCase
	groups := [][]Entry{movies, shows}
	picked := []Entry{}
	taken := map[string]bool{}
	for _, group := range groups {
		for _, e := range group {
			if text.Lower(strings.TrimFunc(e.Title.Title, searchSpace)) == wanted {
				picked = append(picked, e)
				taken[e.ID] = true
				break
			}
		}
	}
	rest := make([][]Entry, len(groups))
	longest := 0
	for i, group := range groups {
		for _, e := range group {
			if !taken[e.ID] {
				rest[i] = append(rest[i], e)
			}
		}
		longest = max(longest, len(rest[i]))
	}
	for rank := 0; rank < longest; rank++ {
		for _, group := range rest {
			if rank < len(group) && len(picked) < SearchTopCap {
				picked = append(picked, group[rank])
			}
		}
	}
	return picked[:min(len(picked), SearchTopCap)]
}

// searchSpace is Python's str.isspace, which also counts the four separator controls.
func searchSpace(r rune) bool { return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f }

// SearchResponse is search.v2 for all, movies or shows.
type SearchResponse struct {
	SchemaVersion int    `json:"schema_version"`
	GeneratedAt   string `json:"generated_at"`
	Source        string `json:"source"`
	Type          string `json:"type"`
	Q             string `json:"q"`
	Titles        Titles `json:"titles"`
	Rows          []Row  `json:"rows"`
	More          bool   `json:"more"`
}

// NoStore is true: a search answer is never kept by the TV's HTTP cache or the proxy's, since it holds the
// term.
func (*SearchResponse) NoStore() bool { return true }

// Search is the search.v2 answer for a type (all, movies or shows) and raw q, and its encoding (within
// SearchBytes). load is
// asked once for every part of the search together. ErrUnavailable if it returns no usable part: the
// caller answers 429 if one of the parts was refused by its own limits (SearchSpecs names them), else
// 503. text.ErrBadTerm is a 400.
func Search(kind, raw string, label SearchLabeler, load Loader) (*SearchResponse, []byte, error) {
	return searchWithin(kind, raw, label, load, SearchBytes)
}

// SearchBytes is the size at which trailing items are dropped: below the contract's hard 96 KiB.
const SearchBytes = 90 * 1024

func searchWithin(kind, raw string, label SearchLabeler, load Loader, limit int) (*SearchResponse, []byte, error) {
	term, specs, err := SearchSpecs(kind, raw, label)
	if err != nil {
		return nil, nil, err
	}
	got := load(specs)
	parts := make(map[string]Part, len(specs))
	found := map[string][]Entry{}
	for i, spec := range specs {
		part, ok := got[spec.Name]
		if result, usable := part.Value.(*SearchResult); ok && usable && result != nil {
			parts[spec.Name] = part
			found[searchScopes[kind][i].kind] = result.Entries
		}
	}
	if len(parts) == 0 {
		return nil, nil, ErrUnavailable
	}
	var listed []ParsedRow
	if kind == "all" && len(found["movie"]) > 0 && len(found["show"]) > 0 {
		listed = append(listed, ParsedRow{Upstream: "top", Meta: RowMeta{Type: "search_top", Layout: "poster", Heading: "Top matches"},
			Entries: searchTop(term, found["movie"], found["show"])})
	}
	for _, g := range searchScopes[kind] {
		if len(found[g.kind]) > 0 {
			listed = append(listed, ParsedRow{Upstream: g.key, Meta: RowMeta{Type: "search_" + g.key, Layout: "poster", Heading: g.heading},
				Entries: found[g.kind]})
		}
	}
	titles := Titles{}
	rows := Assemble(listed, titles)
	stamp, source := Envelope(parts, len(parts) < len(specs))
	return searchFit(&SearchResponse{SchemaVersion: 2, GeneratedAt: stamp, Source: source, Type: kind, Q: term, Titles: titles,
		Rows: rows}, limit)
}

func searchTrim(r *SearchResponse, count int) *SearchResponse {
	out := *r
	out.Rows = trimRows(r.Rows, count)
	out.Titles = keepTitles(r.Titles, out.Rows, nil)
	out.Source = partialIfLive(r.Source)
	return &out
}

// searchFit keeps the most items per row, up to all of them, at which the answer encodes within limit.
// No row is dropped. A trimmed live answer is partial. The limit holds for the bytes returned.
func searchFit(r *SearchResponse, limit int) (*SearchResponse, []byte, error) {
	return contract.Fit(limit, r, ItemCap-1, func(count int) *SearchResponse { return searchTrim(r, count) })
}
