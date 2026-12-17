package views

import (
	"errors"
	"fmt"
	"time"

	"holyarrs-tv-proxy-go/internal/contract"
	"holyarrs-tv-proxy-go/internal/text"
)

// Errors a view returns instead of a response.
var (
	// ErrUnavailable: HolyArrs cannot answer (a needed part is missing or empty). Answered 503.
	ErrUnavailable = errors.New("views: unavailable")
	// ErrBadType: the home type is not all, movies or shows.
	ErrBadType = errors.New("views: bad type")
	// ErrBadPage: the page number is not 1 to LastPage.
	ErrBadPage = errors.New("views: bad page")
)

// Spec names one upstream part: its cache name, its upstream path and the parser
// that makes the value that is cached. Parse returns nil for an unusable body.
type Spec struct {
	Name, Path string
	Parse      func(raw any) any
}

// Part is a fetched, parsed part: when it was fetched (wall time), whether it is
// served stale, and the value Spec.Parse made (*Head, *Tail, *Strip or *Top).
type Part struct {
	Fetched time.Time
	Value   any
	Stale   bool
}

// Loader fetches parts together, by name. A part that could not be fetched or
// parsed is absent from the result. The caller owns the deadline and the cache.
type Loader func(specs []Spec) map[string]Part

// HeadSpec is the explore head of a home type.
func HeadSpec(kind string) Spec {
	return Spec{"explore head " + kind, fmt.Sprintf("/api/v1/explore/head?type=%s&region=%s", kind, Region),
		func(raw any) any { return nilless(ParseHead(raw)) }}
}

// TailSpec is explore tail page number.
func TailSpec(kind string, number int) Spec {
	return Spec{fmt.Sprintf("explore tail %s %d", kind, number),
		fmt.Sprintf("/api/v1/explore/tail?type=%s&region=%s&page=%d", kind, Region, number),
		func(raw any) any { return nilless(ParseTail(raw)) }}
}

// StripSpec is the explore strip of a home type.
func StripSpec(kind string) Spec {
	return Spec{"explore strip " + kind, "/api/v1/explore/strip?type=" + kind,
		func(raw any) any { return nilless(ParseStrip(kind, raw)) }}
}

// TopSpec is the service-top list of a home type.
func TopSpec(kind string) Spec {
	return Spec{"explore top " + kind, fmt.Sprintf("/api/v1/explore/service-top?type=%s&region=%s", kind, Region),
		func(raw any) any { return nilless(ParseTop(raw)) }}
}

// nilless is p as an any, or an untyped nil if p is a nil pointer.
func nilless[T any](p *T) any {
	if p == nil {
		return nil
	}
	return p
}

func validType(kind string) bool { return kind == "all" || kind == "movies" || kind == "shows" }

// HomeResponse is home.v2.
type HomeResponse struct {
	SchemaVersion int         `json:"schema_version"`
	GeneratedAt   string      `json:"generated_at"`
	Source        string      `json:"source"`
	Type          string      `json:"type"`
	Titles        Titles      `json:"titles"`
	Hero          []Ref       `json:"hero"`
	Strip         []StripTile `json:"strip"`
	Rows          []Row       `json:"rows"`
	More          bool        `json:"more"`
}

// PageResponse is one page of home.v2 rows.
type PageResponse struct {
	SchemaVersion int    `json:"schema_version"`
	GeneratedAt   string `json:"generated_at"`
	Source        string `json:"source"`
	Type          string `json:"type"`
	Page          int    `json:"page"`
	Titles        Titles `json:"titles"`
	Rows          []Row  `json:"rows"`
	More          bool   `json:"more"`
}

// Envelope is the stamp and source shared by the v2 answers: generated_at is the oldest
// part's wall time (UTC, whole seconds); the source is stale if any part is, else partial
// if partial, else live.
func Envelope(parts map[string]Part, partial bool) (generatedAt, source string) {
	stale, oldest := false, time.Time{}
	for _, p := range parts {
		stale = stale || p.Stale
		if oldest.IsZero() || p.Fetched.Before(oldest) {
			oldest = p.Fetched
		}
	}
	source = "live"
	if stale {
		source = "stale"
	} else if partial {
		source = "partial"
	}
	return oldest.UTC().Format("2006-01-02T15:04:05Z"), source
}

// Assemble is the public rows of listed, with their titles recorded in first-seen order.
func Assemble(listed []ParsedRow, titles Titles) []Row {
	rows := make([]Row, 0, len(listed))
	for _, r := range listed {
		items := make([]Ref, 0, len(r.Entries))
		for _, e := range r.Entries {
			items = append(items, titles.Reference(e.ID, e.Title, e.Extra))
		}
		rows = append(rows, Row{ID: text.RowID(r.Upstream), RowMeta: r.Meta, Items: items})
	}
	return rows
}

// window is the rows up to at least end rows (the head's own, then each tail page's, each
// upstream id once), whether more follow, whether it is complete and the names of the tail
// parts read. parts holds the head and gains what is fetched; requested names what this
// request already asked for. Not complete: a needed tail page is missing, so rows stop
// before the hole.
func window(load Loader, kind string, parts map[string]Part, end int, requested []string) (rows []ParsedRow, more, complete bool, used []string) {
	first := parts[HeadSpec(kind).Name].Value.(*Head)
	asked := map[string]bool{}
	for _, name := range requested {
		asked[name] = true
	}
	seen := map[string]bool{}
	rows = Unique(first.Rows, seen)
	more = first.TailRows > 0
	pages := 0
	for len(rows) < end && pages < TailPages && (len(used) == 0 || more) {
		spec := TailSpec(kind, pages)
		if _, ok := parts[spec.Name]; !ok && !asked[spec.Name] {
			// Fetch together as many pages as full ones would need.
			count := min((end-len(rows)+PageRows-1)/PageRows, TailPages-pages)
			var wanted []Spec
			for n := pages; n < pages+count; n++ {
				if s := TailSpec(kind, n); !asked[s.Name] {
					wanted = append(wanted, s)
				}
			}
			for _, s := range wanted {
				asked[s.Name] = true
			}
			for name, p := range load(wanted) {
				parts[name] = p
			}
		}
		part, ok := parts[spec.Name]
		if !ok {
			return rows, true, false, used
		}
		tail := part.Value.(*Tail)
		rows = append(rows, Unique(tail.Rows, seen)...)
		more = tail.More
		used = append(used, spec.Name)
		pages++
	}
	if pages == TailPages {
		more = false
	}
	return rows, more, true, used
}

func clone(parts map[string]Part) map[string]Part {
	out := make(map[string]Part, len(parts))
	for name, p := range parts {
		out[name] = p
	}
	return out
}

// Home is the home.v2 answer for a home type, and its encoding (within HomeBytes). It
// asks load for the head, first tail page, strip and top list together, then for more
// tail pages if the head and first page hold fewer than HomeRows rows. ErrUnavailable if
// there is no head or no row to show.
func Home(kind string, load Loader) (*HomeResponse, []byte, error) {
	if !validType(kind) {
		return nil, nil, ErrBadType
	}
	headSpec, tailSpec, stripSpec, topSpec := HeadSpec(kind), TailSpec(kind, 0), StripSpec(kind), TopSpec(kind)
	parts := clone(load([]Spec{headSpec, tailSpec, stripSpec, topSpec}))
	headPart, ok := parts[headSpec.Name]
	if !ok {
		return nil, nil, ErrUnavailable
	}
	_, hasTail := parts[tailSpec.Name]
	_, hasStrip := parts[stripSpec.Name]
	failed := !hasTail || !hasStrip // the top list is extra: without it the row is dropped
	first := headPart.Value.(*Head)
	var band *Strip
	if p, ok := parts[stripSpec.Name]; ok {
		band = p.Value.(*Strip)
	}
	var ranked *RankedRow
	if p, ok := parts[topSpec.Name]; ok {
		ranked = p.Value.(*Top).Row
	}
	found := clone(parts)
	rows, more, complete, used := window(load, kind, found, HomeRows, []string{tailSpec.Name})
	for _, name := range used {
		parts[name] = found[name]
	}
	// A short home with a hole offers no pages: page 1 starts after a full home.
	more = complete && (len(rows) > HomeRows || more)
	listed := append([]ParsedRow(nil), rows[:min(HomeRows, len(rows))]...)
	// The streaming row is extra, so that page numbers do not depend on its list.
	for n, r := range first.Rows {
		if !r.Marker {
			continue
		}
		if ranked != nil {
			filled := ParsedRow{Upstream: r.Upstream, Meta: r.Meta.With(ranked.Meta), Entries: ranked.Entries}
			at := min(n, len(listed))
			listed = append(listed[:at], append([]ParsedRow{filled}, listed[at:]...)...)
		}
		break
	}
	if len(listed) == 0 {
		return nil, nil, ErrUnavailable
	}
	titles := Titles{}
	hero := make([]Ref, 0, len(first.Hero))
	for _, e := range first.Hero {
		hero = append(hero, titles.Reference(e.ID, e.Title, e.Extra))
	}
	out := Assemble(listed, titles)
	if len(hero) == 0 {
		hero = append(hero, fallbackHero(out, titles))
	}
	partial := failed || !complete || first.Building || band.Partial
	stamp, source := Envelope(parts, partial)
	stripTiles := []StripTile{}
	if band != nil {
		stripTiles = band.Tiles
	}
	return fitHome(&HomeResponse{SchemaVersion: 2, GeneratedAt: stamp, Source: source, Type: kind, Titles: titles, Hero: hero,
		Strip: stripTiles, Rows: out, More: more}, HomeBytes)
}

// fallbackHero is the first listed title with a backdrop, else the first listed.
func fallbackHero(rows []Row, titles Titles) Ref {
	var shown []string
	for _, r := range rows {
		for _, it := range r.Items {
			shown = append(shown, it.ID)
		}
	}
	for _, id := range shown {
		if titles[id].Backdrop != "" {
			return Ref{ID: id}
		}
	}
	return Ref{ID: shown[0]}
}

// Page is rows HomeRows+PageRows*(number-1) onwards, PageRows of them, as home.v2 rows page
// number (1 to LastPage), and its encoding (within PageBytes). It asks load for the head,
// then the tail pages those rows need together. ErrUnavailable if there is no head or a
// needed tail page is missing.
func Page(kind string, number int, load Loader) (*PageResponse, []byte, error) {
	if !validType(kind) {
		return nil, nil, ErrBadType
	}
	if number < 1 || number > LastPage {
		return nil, nil, ErrBadPage
	}
	start := HomeRows + PageRows*(number-1)
	headSpec := HeadSpec(kind)
	parts := clone(load([]Spec{headSpec}))
	headPart, ok := parts[headSpec.Name]
	if !ok {
		return nil, nil, ErrUnavailable
	}
	found := clone(parts)
	rows, more, complete, used := window(load, kind, found, start+PageRows, nil)
	if !complete {
		return nil, nil, ErrUnavailable
	}
	for _, name := range used {
		parts[name] = found[name]
	}
	titles := Titles{}
	var listed []ParsedRow
	if start < len(rows) {
		listed = rows[start:min(start+PageRows, len(rows))]
	}
	out := Assemble(listed, titles)
	more = number < LastPage && (len(rows) > start+PageRows || more)
	stamp, source := Envelope(parts, headPart.Value.(*Head).Building)
	return fitPage(&PageResponse{SchemaVersion: 2, GeneratedAt: stamp, Source: source, Type: kind, Page: number, Titles: titles,
		Rows: out, More: more}, PageBytes)
}

// trimRows keeps count items of each row. No row is dropped: pages are counted in rows,
// so a dropped row could never be asked for again.
func trimRows(rows []Row, count int) []Row {
	out := make([]Row, len(rows))
	for i, r := range rows {
		r.Items = r.Items[:min(count, len(r.Items))]
		out[i] = r
	}
	return out
}

// keepTitles are the titles of ids.
func keepTitles(titles Titles, rows []Row, hero []Ref) Titles {
	out := Titles{}
	for _, h := range hero {
		out[h.ID] = titles[h.ID]
	}
	for _, r := range rows {
		for _, it := range r.Items {
			out[it.ID] = titles[it.ID]
		}
	}
	return out
}

// partialIfLive: a trimmed live answer is partial.
func partialIfLive(source string) string {
	if source == "live" {
		return "partial"
	}
	return source
}

func trimHome(h *HomeResponse, count int) *HomeResponse {
	out := *h
	out.Rows = trimRows(h.Rows, count)
	out.Titles = keepTitles(h.Titles, out.Rows, h.Hero)
	out.Source = partialIfLive(h.Source)
	return &out
}

// fitHome keeps the most items per row, up to all of them, at which h encodes within limit.
func fitHome(h *HomeResponse, limit int) (*HomeResponse, []byte, error) {
	return contract.Fit(limit, h, ItemCap-1, func(count int) *HomeResponse { return trimHome(h, count) })
}

func trimPage(p *PageResponse, count int) *PageResponse {
	out := *p
	out.Rows = trimRows(p.Rows, count)
	out.Titles = keepTitles(p.Titles, out.Rows, nil)
	out.Source = partialIfLive(p.Source)
	return &out
}

func fitPage(p *PageResponse, limit int) (*PageResponse, []byte, error) {
	return contract.Fit(limit, p, ItemCap-1, func(count int) *PageResponse { return trimPage(p, count) })
}
