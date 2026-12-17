package views

import (
	"encoding/json"
	"slices"
)

// Title is the public shape of one title: only allowlisted fields. The id is the
// key it is stored under, never a field. Summary is always sent, even empty;
// every other field is omitted unless present. ArtHasTitle is a pointer so that a
// false is sent whenever card_art is.
type Title struct {
	Title       string   `json:"title"`
	Kind        string   `json:"kind"`
	Summary     string   `json:"summary"`
	Year        int      `json:"year,omitempty"`
	Genres      []string `json:"genres,omitempty"`
	Poster      string   `json:"poster,omitempty"`
	Backdrop    string   `json:"backdrop,omitempty"`
	CardArt     string   `json:"card_art,omitempty"`
	CardLogo    string   `json:"card_logo,omitempty"`
	ArtHasTitle *bool    `json:"art_has_title,omitempty"`
	Mark        string   `json:"mark,omitempty"`
	Trailer     bool     `json:"trailer,omitempty"`
}

// Fresh is the freshness strip of the row that sent a title.
type Fresh struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// Extra holds the reference fields that depend on where a title is listed.
type Extra struct {
	Fresh *Fresh `json:"fresh,omitempty"`
	Badge string `json:"badge,omitempty"`
	Rank  int    `json:"rank,omitempty"`
}

// Ref is a listing of a title by id, with its Extra fields.
type Ref struct {
	ID string `json:"id"`
	Extra
}

// Entry is a parsed title: its id, public fields and listing extras.
type Entry struct {
	ID    string
	Title Title
	Extra Extra
}

// Titles records each title once, by id.
type Titles map[string]Title

// Reference records title under id, once: a later copy fills only what the first
// lacked (and an empty summary). It returns the Ref to list.
func (ts Titles) Reference(id string, title Title, extra Extra) Ref {
	held, ok := ts[id]
	if !ok {
		title.Genres = slices.Clone(title.Genres)
		ts[id] = title
		return Ref{ID: id, Extra: extra}
	}
	if held.Summary == "" {
		held.Summary = title.Summary
	}
	if held.Year == 0 {
		held.Year = title.Year
	}
	if held.Genres == nil {
		held.Genres = slices.Clone(title.Genres)
	}
	fill := func(dst *string, src string) {
		if *dst == "" {
			*dst = src
		}
	}
	fill(&held.Poster, title.Poster)
	fill(&held.Backdrop, title.Backdrop)
	fill(&held.CardArt, title.CardArt)
	fill(&held.CardLogo, title.CardLogo)
	fill(&held.Mark, title.Mark)
	if held.ArtHasTitle == nil {
		held.ArtHasTitle = title.ArtHasTitle
	}
	held.Trailer = held.Trailer || title.Trailer
	ts[id] = held
	return Ref{ID: id, Extra: extra}
}

// Service is the streaming service a ranked row belongs to. ID is the upstream
// integer, kept as written.
type Service struct {
	ID   json.Number `json:"id"`
	Name string      `json:"name"`
}

// RowMeta is a row without its id or items.
type RowMeta struct {
	Type        string   `json:"type,omitempty"`
	Layout      string   `json:"layout"`
	Heading     string   `json:"heading"`
	Subtitle    string   `json:"subtitle,omitempty"`
	Service     *Service `json:"service,omitempty"`
	Attribution string   `json:"attribution,omitempty"`
}

// With is m with the layout, subtitle, service and attribution of a top list: how a
// top_services marker is filled. The type and heading stay.
func (m RowMeta) With(top RowMeta) RowMeta {
	m.Layout, m.Subtitle, m.Service = top.Layout, top.Subtitle, top.Service
	if top.Attribution != "" {
		m.Attribution = top.Attribution
	}
	return m
}

// Row is a public row: items are references into the response's titles.
type Row struct {
	ID string `json:"id"`
	RowMeta
	Items []Ref `json:"items"`
}

// StripTile is one tile of the home strip. Art and To are omitted when absent.
type StripTile struct {
	ID     string  `json:"id"`
	Kicker string  `json:"kicker"`
	Label  string  `json:"label"`
	Art    string  `json:"art,omitempty"`
	To     *Target `json:"to,omitempty"`
}
