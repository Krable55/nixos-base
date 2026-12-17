package views

import (
	"strings"

	"holyarrs-tv-proxy-go/internal/contract"
)

// TitleBytes is the size at which trailing row items are dropped: below the contract's hard 128 KiB.
const TitleBytes = 120 * 1024

// TitleResponse is title.v2 for a movie or a show: the page's own fields, the outside scores, the
// Library's words and counts, a few reviews, and rows of other titles.
type TitleResponse struct {
	SchemaVersion int    `json:"schema_version"`
	GeneratedAt   string `json:"generated_at"`
	Source        string `json:"source"`
	Type          string `json:"type"`
	ID            string `json:"id"`
	TitleDetails
	Scores  []TitleScore  `json:"scores,omitempty"`
	Library *TitleLibrary `json:"library,omitempty"`
	Reviews []TitleReview `json:"reviews,omitempty"`
	Titles  Titles        `json:"titles"`
	Rows    []Row         `json:"rows"`
}

// TitlePage is the title.v2 answer for a movie or show by TMDB id, and its encoding (within TitleBytes).
// It asks load for the page, the scores, more from the director or creator and the reviews together,
// then, once it has the page, for the lead actor's known titles and the Library title together. Only
// the page is required: ErrMissing if HolyArrs has no such title (the page is Absent, or hidden),
// ErrUnavailable if it has no usable page (the caller answers 429 if the page was refused by its own
// limits, else 503). Another part that is missing or not what its spec makes leaves the answer
// partial. ErrBadKind, ErrBadID and ErrNoLabeler are refused before load is asked.
func TitlePage(kind, ident string, label TitleLabeler, load Loader) (*TitleResponse, []byte, error) {
	return titleWithin(kind, ident, label, load, TitleBytes)
}

func titleWithin(kind, ident string, label TitleLabeler, load Loader, limit int) (*TitleResponse, []byte, error) {
	specs, err := TitleSpecs(kind, ident, label)
	if err != nil {
		return nil, nil, err
	}
	if load == nil {
		return nil, nil, ErrUnavailable
	}
	got := load(specs)
	mainPart, ok := got[specs[0].Name]
	if !ok {
		return nil, nil, ErrUnavailable
	}
	if _, gone := mainPart.Value.(Absent); gone {
		return nil, nil, ErrMissing
	}
	page, ok := mainPart.Value.(*titleMain)
	if !ok || page == nil {
		return nil, nil, ErrUnavailable
	}
	parts := map[string]Part{specs[0].Name: mainPart}
	var scores *titleScores
	var more *titleMoreFrom
	var reviews *titleReviews
	if p, ok := got[specs[1].Name]; ok {
		if v, ok := p.Value.(*titleScores); ok && v != nil {
			parts[specs[1].Name], scores = p, v
		}
	}
	if p, ok := got[specs[2].Name]; ok {
		if v, ok := p.Value.(*titleMoreFrom); ok && v != nil {
			parts[specs[2].Name], more = p, v
		}
	}
	if p, ok := got[specs[3].Name]; ok {
		if v, ok := p.Value.(*titleReviews); ok && v != nil {
			parts[specs[3].Name], reviews = p, v
		}
	}
	second := titleSecond(kind, ident, label, page)
	var known *titleKnown
	var library *TitleLibrary
	if len(second) > 0 {
		later := load(second)
		for _, spec := range second {
			p, ok := later[spec.Name]
			if !ok {
				continue
			}
			switch v := p.Value.(type) {
			case *titleKnown:
				if v != nil && strings.HasPrefix(spec.Path, "/api/v1/people/") {
					parts[spec.Name], known = p, v
				}
			case *TitleLibrary:
				if v != nil && strings.HasPrefix(spec.Path, "/api/v1/titles/") {
					parts[spec.Name], library = p, v
				}
			}
		}
	}
	listed := titleRows(page, more, known)
	titles := Titles{}
	rows := Assemble(listed, titles)
	stamp, source := Envelope(parts, len(parts) < len(specs)+len(second))
	resp := &TitleResponse{SchemaVersion: 2, GeneratedAt: stamp, Source: source, Type: kind, ID: kind + ":" + ident,
		TitleDetails: page.answer, Titles: titles, Rows: rows}
	if scores != nil {
		resp.Scores = scores.list
	}
	if page.titleID != 0 {
		lib := TitleLibrary{}
		if library != nil {
			lib = *library
		}
		if page.quality != "" {
			lib.Quality = page.quality
		}
		resp.Library = &lib
	}
	if reviews != nil {
		resp.Reviews = reviews.list
	}
	return titleFit(resp, limit)
}

// titleRows are the rows of other titles, in order, each only if it has titles: more like this, more
// from the director or creator, and more with the lead actor.
func titleRows(page *titleMain, more *titleMoreFrom, known *titleKnown) []ParsedRow {
	var rows []ParsedRow
	add := func(upstream string, meta RowMeta, entries []Entry) {
		if len(entries) > 0 {
			rows = append(rows, ParsedRow{Upstream: upstream, Meta: meta, Entries: entries})
		}
	}
	add("similar", RowMeta{Type: "similar", Layout: "wide", Heading: "More like this"}, page.similar)
	if more != nil && more.person != "" && more.role != "" {
		add("more_from", RowMeta{Type: "more_from", Layout: "wide", Heading: "More from " + more.person,
			Subtitle: strings.ToUpper(more.role[:1]) + more.role[1:]}, more.entries)
	}
	if lead := page.lead; lead != nil && known != nil {
		words := "Lead actor"
		if lead.Character != "" {
			words += " · plays " + lead.Character
		}
		add("more_with", RowMeta{Type: "more_with", Layout: "wide", Heading: "More with " + lead.Name, Subtitle: words}, known.entries)
	}
	return rows
}

// titleTrim keeps count items of each row. No row is dropped.
func titleTrim(r *TitleResponse, count int) *TitleResponse {
	out := *r
	out.Rows = trimRows(r.Rows, count)
	out.Titles = keepTitles(r.Titles, out.Rows, nil)
	out.Source = partialIfLive(r.Source)
	return &out
}

// titleFit keeps the most items per row, up to all of them, at which the answer encodes within limit.
func titleFit(r *TitleResponse, limit int) (*TitleResponse, []byte, error) {
	return contract.Fit(limit, r, ItemCap-1, func(count int) *TitleResponse { return titleTrim(r, count) })
}
