package views

import (
	"errors"
	"fmt"
	"regexp"

	"holyarrs-tv-proxy-go/internal/contract"
	"holyarrs-tv-proxy-go/internal/text"
)

// Bounds of browse.v2, as in the Python proxy.
const (
	BrowseItems = 40 // a category: two rows of ItemCap
	GenreRows   = 6
	BrowseBytes = 120 * 1024 // below the contract's hard 128 KiB
)

// Errors for input the Python route refuses before it asks HolyArrs anything.
var (
	// ErrBadCategory: the category is not 1 to 40 of a-z, 0-9 and "-".
	ErrBadCategory = errors.New("views: bad category")
	// ErrBadGenre: the genre is not a 1 to 6 digit number without a leading zero.
	ErrBadGenre = errors.New("views: bad genre")
	// ErrBadSelector: not exactly one of category and genre was given.
	ErrBadSelector = errors.New("views: need exactly one of category and genre")
)

var genreSyntax = regexp.MustCompile(`^[1-9][0-9]{0,5}\z`)

// BrowseValue is the parsed answer for a category or a genre (a *BrowseValue is what the
// category and genre Specs' Parse make).
type BrowseValue struct {
	Name    string
	Rows    []ParsedRow
	Partial bool
}

// CategorySpec is the browse category part for a home type and a category id.
func CategorySpec(kind, cat string) Spec {
	return Spec{fmt.Sprintf("browse cat %s %s", kind, cat),
		fmt.Sprintf("/api/v1/explore/browse/category?type=%s&id=%s", kind, cat),
		func(raw any) any { return nilless(parseCategory(raw)) }}
}

// GenreSpec is the browse genre part for a home type and a genre number.
func GenreSpec(kind, genre string) Spec {
	return Spec{fmt.Sprintf("browse genre %s %s", kind, genre),
		fmt.Sprintf("/api/v1/explore/genre?type=%s&genre=%s", kind, genre),
		func(raw any) any { return nilless(parseGenre(raw)) }}
}

func parseCategory(raw any) *BrowseValue {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	items, ok := obj["items"].([]any)
	if !ok {
		return nil
	}
	name := plain(obj["name"], NameCap)
	if name == "" {
		return nil
	}
	entries := firstCopies(ParseEntries(items), BrowseItems)
	var rows []ParsedRow
	if len(entries) > 0 {
		rows = append(rows, ParsedRow{Upstream: "browse-1", Meta: RowMeta{Type: "browse", Layout: "wide", Heading: name},
			Entries: entries[:min(ItemCap, len(entries))]})
	}
	if len(entries) > ItemCap {
		more := text.PlainText("More in "+name, NameCap)
		rows = append(rows, ParsedRow{Upstream: "browse-2", Meta: RowMeta{Type: "browse", Layout: "wide", Heading: more},
			Entries: entries[ItemCap:]})
	}
	return &BrowseValue{Name: name, Rows: rows}
}

func parseGenre(raw any) *BrowseValue {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	rows, ok := obj["rows"].([]any)
	genre, isGenre := obj["genre"].(map[string]any)
	if !ok || !isGenre {
		return nil
	}
	name := plain(genre["name"], NameCap)
	if name == "" {
		return nil
	}
	listed := Unique(ParseRows(rows), map[string]bool{})
	return &BrowseValue{Name: name, Rows: listed[:min(GenreRows, len(listed))], Partial: obj["partial"] == true}
}

// BrowseResponse is browse.v2.
type BrowseResponse struct {
	SchemaVersion int    `json:"schema_version"`
	GeneratedAt   string `json:"generated_at"`
	Source        string `json:"source"`
	Type          string `json:"type"`
	Name          string `json:"name"`
	Titles        Titles `json:"titles"`
	Rows          []Row  `json:"rows"`
	More          bool   `json:"more"`
}

// Browse is the browse.v2 answer for a category (cat) or a genre of a home type, and its
// encoding (within BrowseBytes). Exactly one of cat and genre is given. It asks load for the
// one part. ErrUnavailable if the part is missing or unusable; ErrMissing if HolyArrs has no
// such category or genre (the part is Absent).
func Browse(kind, cat, genre string, load Loader) (*BrowseResponse, []byte, error) {
	if !validType(kind) {
		return nil, nil, ErrBadType
	}
	var spec Spec
	switch {
	case cat != "" && genre != "", cat == "" && genre == "":
		return nil, nil, ErrBadSelector
	case cat != "":
		if !categorySyntax.MatchString(cat) {
			return nil, nil, ErrBadCategory
		}
		spec = CategorySpec(kind, cat)
	default:
		if !genreSyntax.MatchString(genre) {
			return nil, nil, ErrBadGenre
		}
		spec = GenreSpec(kind, genre)
	}
	part, ok := load([]Spec{spec})[spec.Name]
	if !ok {
		return nil, nil, ErrUnavailable
	}
	if _, gone := part.Value.(Absent); gone {
		return nil, nil, ErrMissing
	}
	value, ok := part.Value.(*BrowseValue)
	if !ok || value == nil {
		return nil, nil, ErrUnavailable
	}
	titles := Titles{}
	rows := Assemble(value.Rows, titles)
	stamp, source := Envelope(map[string]Part{spec.Name: part}, value.Partial)
	return fitBrowse(&BrowseResponse{SchemaVersion: 2, GeneratedAt: stamp, Source: source, Type: kind, Name: value.Name,
		Titles: titles, Rows: rows}, BrowseBytes)
}

// trimBrowse keeps count items of each row; no row is dropped, as a row's id is its place.
func trimBrowse(b *BrowseResponse, count int) *BrowseResponse {
	out := *b
	out.Rows = trimRows(b.Rows, count)
	out.Titles = keepTitles(b.Titles, out.Rows, nil)
	out.Source = partialIfLive(b.Source)
	return &out
}

// fitBrowse keeps the most items per row at which b encodes within limit.
func fitBrowse(b *BrowseResponse, limit int) (*BrowseResponse, []byte, error) {
	return contract.Fit(limit, b, ItemCap-1, func(count int) *BrowseResponse { return trimBrowse(b, count) })
}

// encodeBody is the compact JSON of an answer that has no size gate.
func encodeBody(v any) ([]byte, error) { return contract.Encode(v) }
