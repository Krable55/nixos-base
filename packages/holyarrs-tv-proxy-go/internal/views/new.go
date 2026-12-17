package views

import (
	"fmt"
	"regexp"
	"slices"

	"holyarrs-tv-proxy-go/internal/contract"
)

// Bounds of new.v2, as in the Python proxy: the contract's hard limits.
const (
	PopularFirstBytes = 256 * 1024
	PopularPageBytes  = 128 * 1024
	PopularFirstRows  = 5
	PopularPageRows   = 4
	PopularHeroCap    = 6
)

var popularRowID = regexp.MustCompile(`^np_[a-z0-9_]{1,40}\z`)

// popularRanked are the ranked rows and the one kind each lists.
var popularRanked = map[string]string{"np_top_shows": "show", "np_top_movies": "movie"}

var popularKinds = map[string][]string{"all": {"movie", "show"}, "movies": {"movie"}, "shows": {"show"}}

// PopularValue is a parsed explore/new page (what PopularSpec's Parse makes for a page that may be
// kept): the hero (page 0 only) and the rows.
type PopularValue struct {
	Building, More bool
	Hero           []Entry
	Rows           []ParsedRow
}

// PopularPending is a page that must not be kept: HolyArrs is still building it, or page 0 has
// rows but no hero. It is still answered (as partial), but no cache stores it and no older copy is
// served for it. Part.Fetched is when it was fetched; Part.Stale is ignored.
type PopularPending struct{ Value *PopularValue }

// Unkept marks a pending page as never cached.
func (*PopularPending) Unkept() {}

// PopularSpec is explore/new page number of a home type.
func PopularSpec(kind string, number int) Spec {
	return Spec{fmt.Sprintf("explore new %s %d", kind, number), fmt.Sprintf("/api/v1/explore/new?type=%s&page=%d", kind, number),
		func(raw any) any { return parsePopular(kind, number, raw) }}
}

// parsePopular is nil for an unusable body, *PopularPending for a page not to be kept, else a *PopularValue.
func parsePopular(kind string, number int, raw any) any {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	list, ok := obj["rows"].([]any)
	if !ok {
		return nil
	}
	wanted := popularKinds[kind]
	hero := []Entry{}
	if number == 0 {
		for _, item := range objects(obj["hero"]) {
			entry, ok := popularTitle(item)
			if !ok || !slices.Contains(wanted, entry.Title.Kind) ||
				slices.ContainsFunc(hero, func(h Entry) bool { return h.ID == entry.ID }) || len(hero) >= PopularHeroCap {
				continue
			}
			entry.Extra.Badge = popularBadge(item, entry)
			hero = append(hero, entry)
		}
	}
	rows, seen := []ParsedRow{}, map[string]bool{}
	for _, item := range objects(list) {
		ident, isString := item["id"].(string)
		heading := popularPlain(item["title"], 60)
		if !isString || !popularRowID.MatchString(ident) || seen[ident] || heading == "" {
			continue
		}
		only, ranked := popularRanked[ident]
		if ranked && !slices.Contains(wanted, only) {
			continue
		}
		limit := ItemCap
		if ranked {
			limit = RankedCap
		}
		var found []Entry
		have := map[string]bool{}
		for _, entry := range popularEntries(item["items"]) {
			if !slices.Contains(wanted, entry.Title.Kind) || ranked && entry.Title.Kind != only || have[entry.ID] {
				continue
			}
			have[entry.ID] = true
			found = append(found, entry)
		}
		if len(found) > limit {
			found = found[:limit]
		}
		if len(found) == 0 {
			continue
		}
		meta := RowMeta{Type: ident, Layout: "wide", Heading: heading, Subtitle: popularPlain(item["subtitle"], 80)}
		if ranked {
			meta.Layout = "ranked"
			for n := range found {
				found[n].Extra.Rank = n + 1
			}
		}
		seen[ident] = true
		rows = append(rows, ParsedRow{Upstream: ident, Meta: meta, Entries: found})
	}
	value := &PopularValue{Building: obj["building"] == true, More: obj["more"] == true, Hero: hero, Rows: rows}
	if value.Building || number == 0 && len(rows) > 0 && len(hero) == 0 {
		return &PopularPending{Value: value}
	}
	return value
}

// PopularResponse is new.v2, page 0.
type PopularResponse struct {
	SchemaVersion int    `json:"schema_version"`
	GeneratedAt   string `json:"generated_at"`
	Source        string `json:"source"`
	Type          string `json:"type"`
	Building      bool   `json:"building"`
	Titles        Titles `json:"titles"`
	Hero          []Ref  `json:"hero"`
	Rows          []Row  `json:"rows"`
	More          bool   `json:"more"`
}

// PopularPageResponse is one later page of new.v2 rows.
type PopularPageResponse struct {
	SchemaVersion int    `json:"schema_version"`
	GeneratedAt   string `json:"generated_at"`
	Source        string `json:"source"`
	Type          string `json:"type"`
	Building      bool   `json:"building"`
	Page          int    `json:"page"`
	Titles        Titles `json:"titles"`
	Rows          []Row  `json:"rows"`
	More          bool   `json:"more"`
}

// Kept says whether a client or proxy may cache the answer: not while building, and not rows with an empty hero.
func (r *PopularResponse) Kept() bool { return !r.Building && !(len(r.Hero) == 0 && len(r.Rows) > 0) }

// Kept says whether a client or proxy may cache the page: not while building.
func (r *PopularPageResponse) Kept() bool { return !r.Building }

// popularPage is a page value from a part, whether it is pending, and whether the part is usable.
func popularPage(p Part) (value *PopularValue, pending, ok bool) {
	switch v := p.Value.(type) {
	case *PopularValue:
		return v, false, v != nil
	case *PopularPending:
		return v.Value, true, v != nil && v.Value != nil
	}
	return nil, false, false
}

// stamped is the part as the stamp reads it: a pending page is dated when it was fetched, never stale.
func stamped(p Part, pending bool) Part {
	if pending {
		return Part{Fetched: p.Fetched}
	}
	return p
}

// NewPopular is the new.v2 answer for a home type (page 0), and its encoding (within PopularFirstBytes).
// ErrUnavailable if page 0 cannot be had.
func NewPopular(kind string, load Loader) (*PopularResponse, []byte, error) {
	if !validType(kind) {
		return nil, nil, ErrBadType
	}
	spec := PopularSpec(kind, 0)
	part, ok := load([]Spec{spec})[spec.Name]
	if !ok {
		return nil, nil, ErrUnavailable
	}
	value, pending, ok := popularPage(part)
	if !ok {
		return nil, nil, ErrUnavailable
	}
	stamp, source := popularEnvelope(map[string]Part{spec.Name: stamped(part, pending)},
		pending || value.Building || len(value.Hero) == 0 && len(value.Rows) > 0, value)
	titles := Titles{}
	rows := Assemble(value.Rows[:min(PopularFirstRows, len(value.Rows))], titles)
	hero := make([]Ref, 0, len(value.Hero))
	for _, e := range value.Hero {
		hero = append(hero, titles.Reference(e.ID, e.Title, e.Extra))
	}
	return fitPopular(&PopularResponse{SchemaVersion: 2, GeneratedAt: stamp, Source: source, Type: kind, Building: value.Building,
		Titles: titles, Hero: hero, Rows: rows, More: value.More}, PopularFirstBytes)
}

// popularEnvelope is Envelope, with source partial for a building page whatever its freshness.
func popularEnvelope(parts map[string]Part, partial bool, value *PopularValue) (stamp, source string) {
	stamp, source = Envelope(parts, partial)
	if value.Building {
		source = "partial"
	}
	return stamp, source
}

// NewPopularRows is later page number (1 to LastPage) of new.v2, and its encoding (within
// PopularPageBytes). Page 0 is asked for first, so that HolyArrs removes its duplicates from
// the later page; if it is still building nothing is asked for after it and the answer is an
// empty building page. ErrUnavailable if page 0 or page number cannot be had.
func NewPopularRows(kind string, number int, load Loader) (*PopularPageResponse, []byte, error) {
	if !validType(kind) {
		return nil, nil, ErrBadType
	}
	if number < 1 || number > LastPage {
		return nil, nil, ErrBadPage
	}
	zero, spec := PopularSpec(kind, 0), PopularSpec(kind, number)
	zeroPart, ok := load([]Spec{zero})[zero.Name]
	if !ok {
		return nil, nil, ErrUnavailable
	}
	zeroValue, zeroPending, ok := popularPage(zeroPart)
	if !ok {
		return nil, nil, ErrUnavailable
	}
	var value *PopularValue
	var pending bool
	parts := map[string]Part{}
	if zeroPending && zeroValue.Building {
		// Nothing to place a later page after yet.
		value, pending = &PopularValue{Building: true}, true
		parts[spec.Name] = Part{Fetched: zeroPart.Fetched}
	} else {
		part, ok := load([]Spec{spec})[spec.Name]
		if !ok {
			return nil, nil, ErrUnavailable
		}
		if value, pending, ok = popularPage(part); !ok {
			return nil, nil, ErrUnavailable
		}
		parts[spec.Name] = stamped(part, pending)
		if !zeroPending {
			parts[zero.Name] = zeroPart
		}
	}
	stamp, source := popularEnvelope(parts, pending || value.Building, value)
	titles := Titles{}
	rows := Assemble(value.Rows[:min(PopularPageRows, len(value.Rows))], titles)
	return fitPopularPage(&PopularPageResponse{SchemaVersion: 2, GeneratedAt: stamp, Source: source, Type: kind, Building: value.Building,
		Page: number, Titles: titles, Rows: rows, More: value.More && number < LastPage}, PopularPageBytes)
}

// fitPopular drops rows from the end, then the titles nothing refers to, until the answer encodes
// within limit; the hero is never cut. A trimmed live answer is partial. The limit holds for the
// bytes returned, source included.
func fitPopular(r *PopularResponse, limit int) (*PopularResponse, []byte, error) {
	return fitRows(r, limit, func(r *PopularResponse, rows []Row, source string) *PopularResponse {
		out := *r
		out.Rows, out.Source = rows, source
		out.Titles = keepTitles(r.Titles, rows, r.Hero)
		return &out
	}, func(r *PopularResponse) ([]Row, string) { return r.Rows, r.Source })
}

func fitPopularPage(r *PopularPageResponse, limit int) (*PopularPageResponse, []byte, error) {
	return fitRows(r, limit, func(r *PopularPageResponse, rows []Row, source string) *PopularPageResponse {
		out := *r
		out.Rows, out.Source = rows, source
		out.Titles = keepTitles(r.Titles, rows, nil)
		return &out
	}, func(r *PopularPageResponse) ([]Row, string) { return r.Rows, r.Source })
}

func fitRows[T any](full *T, limit int, with func(*T, []Row, string) *T, parts func(*T) ([]Row, string)) (*T, []byte, error) {
	rows, source := parts(full)
	out := with(full, rows, source)
	body, err := contract.Encode(out)
	if err != nil || len(body) <= limit {
		return out, body, err
	}
	kept := len(rows)
	for kept > 0 {
		kept--
		trimmed := source
		if trimmed == "live" {
			trimmed = "partial"
		}
		out = with(full, rows[:kept], trimmed)
		if body, err = contract.Encode(out); err != nil || len(body) <= limit {
			return out, body, err
		}
	}
	return out, body, nil
}
