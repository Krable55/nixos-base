package views

import (
	"errors"
	"fmt"

	"holyarrs-tv-proxy-go/internal/text"
)

// ErrBadSection: the section is not one of the Browse sections (Kickers).
var ErrBadSection = errors.New("views: bad section")

// GridTile is a usable Browse tile before its id: the id base ("section:key"), label, colour,
// art path and target.
type GridTile struct {
	Base, Label, Hue, Art string
	To                    *Target
}

// SectionHeading is one entry of the Browse section list.
type SectionHeading struct {
	ID      string `json:"id"`
	Heading string `json:"heading"`
}

// Index is the parsed Browse index (what IndexSpec's Parse makes): the section list, whether
// HolyArrs flagged it partial and the quick genre tiles.
type Index struct {
	Sections []SectionHeading
	Partial  bool
	Tiles    []GridTile
}

// Grid is the parsed tiles of one Browse section (what SectionSpec's Parse makes, unless the
// section is still being built: then a *Building).
type Grid struct{ Tiles []GridTile }

// IndexSpec is the Browse index part of a home type.
func IndexSpec(kind string) Spec {
	return Spec{"browse index " + kind, "/api/v1/explore/browse?type=" + kind,
		func(raw any) any { return nilless(parseIndex(kind, raw)) }}
}

// SectionSpec is one Browse section's tiles for a home type.
func SectionSpec(kind, section string) Spec {
	return Spec{fmt.Sprintf("browse section %s %s", kind, section),
		fmt.Sprintf("/api/v1/explore/browse/section?type=%s&section=%s", kind, section),
		func(raw any) any { return parseGrid(kind, section, raw) }}
}

func parseIndex(kind string, raw any) *Index {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	if _, ok := obj["tiles"].([]any); !ok {
		return nil
	}
	sections, seen := []SectionHeading{}, map[string]bool{}
	for _, entry := range objects(obj["sections"]) {
		id, isString := entry["id"].(string)
		heading := plain(entry["title"], HeadingCap)
		if _, known := Kickers[id]; isString && known && !seen[id] && heading != "" {
			seen[id] = true
			sections = append(sections, SectionHeading{ID: id, Heading: heading})
		}
	}
	strict := map[string]string{"movies": "movie", "shows": "show"}[kind]
	var tiles []map[string]any
	for _, tile := range objects(obj["tiles"]) {
		if strict == "" || tile["kind"] == strict {
			tiles = append(tiles, tile)
		}
	}
	return &Index{Sections: sections, Partial: obj["partial"] == true, Tiles: gridTiles(kind, "genres", tiles)}
}

// parseGrid is nil for an unusable body, *Building for one still being built, else a *Grid.
func parseGrid(kind, section string, raw any) any {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	list, ok := obj["tiles"].([]any)
	if !ok {
		return nil
	}
	if obj["building"] == true {
		return &Building{}
	}
	return &Grid{Tiles: gridTiles(kind, section, objects(list))}
}

// gridTiles are the usable tiles, in upstream order: those with a label, art and a target.
func gridTiles(home, section string, tiles []map[string]any) []GridTile {
	var out []GridTile
	for _, raw := range tiles {
		label, art, to := plain(raw["name"], HeadingCap), picture(raw), tileTarget(home, raw)
		if label == "" || art == "" || to == nil {
			continue
		}
		key := plain(raw["category"], 64)
		if key == "" {
			key = label
		}
		base := section
		if key = tileKey(key); key != "" {
			base += ":" + key
		}
		out = append(out, GridTile{Base: base, Label: label, Hue: text.TileHue(label), Art: art, To: to})
	}
	return out
}

// SectionEntry is one tile of a Browse section answer.
type SectionEntry struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Hue   string `json:"hue"`
	Art   string `json:"art"`
	To    Target `json:"to"`
}

// SectionResponse is the browse.v2 section answer.
type SectionResponse struct {
	SchemaVersion int              `json:"schema_version"`
	GeneratedAt   string           `json:"generated_at"`
	Source        string           `json:"source"`
	Type          string           `json:"type"`
	Section       string           `json:"section"`
	Building      bool             `json:"building"`
	Sections      []SectionHeading `json:"sections"`
	Tiles         []SectionEntry   `json:"tiles"`
}

// Section is the browse.v2 section answer for a home type, and its encoding. It asks load for
// the index, then for the section's tiles. Genres also lists the index's quick genre tiles
// first, and answers without the section's own tiles (partial). A section still being built
// answers with building set and no tiles of its own. ErrUnavailable if the index is missing,
// or another section's tiles are; ErrMissing if HolyArrs has no such section.
func Section(kind, section string, load Loader) (*SectionResponse, []byte, error) {
	if !validType(kind) {
		return nil, nil, ErrBadType
	}
	if _, ok := Kickers[section]; !ok {
		return nil, nil, ErrBadSection
	}
	indexSpec := IndexSpec(kind)
	indexPart, ok := load([]Spec{indexSpec})[indexSpec.Name]
	if !ok {
		return nil, nil, ErrUnavailable
	}
	fast, ok := indexPart.Value.(*Index)
	if !ok || fast == nil {
		return nil, nil, ErrUnavailable
	}
	spec := SectionSpec(kind, section)
	part, have := load([]Spec{spec})[spec.Name]
	building := false
	var grid *Grid
	if have {
		switch v := part.Value.(type) {
		case Absent:
			return nil, nil, ErrMissing
		case *Building:
			building, have = true, false
		case *Grid:
			grid, have = v, v != nil
		default:
			have = false
		}
	}
	if !have && !building && section != "genres" {
		return nil, nil, ErrUnavailable
	}
	var tiles []GridTile
	if section == "genres" {
		tiles = append(tiles, fast.Tiles...)
	}
	parts := map[string]Part{indexSpec.Name: indexPart}
	if have {
		tiles = append(tiles, grid.Tiles...)
		parts[spec.Name] = part
	}
	taken, out := map[string]bool{}, []SectionEntry{}
	for _, tile := range tiles {
		if len(out) == SectionTile {
			break
		}
		id := text.TileID(tile.Base, "browse", taken)
		taken[id] = true
		out = append(out, SectionEntry{ID: id, Label: tile.Label, Hue: tile.Hue, Art: tile.Art, To: *tile.To})
	}
	stamp, source := Envelope(parts, fast.Partial || (!have && !building))
	resp := &SectionResponse{SchemaVersion: 2, GeneratedAt: stamp, Source: source, Type: kind, Section: section,
		Building: building, Sections: append([]SectionHeading{}, fast.Sections...), Tiles: out}
	body, err := encodeBody(resp)
	if err != nil {
		return nil, nil, err
	}
	return resp, body, nil
}
