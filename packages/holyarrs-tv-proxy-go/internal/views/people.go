package views

import (
	"regexp"

	"holyarrs-tv-proxy-go/internal/contract"
	"holyarrs-tv-proxy-go/internal/text"
)

// Bounds of the people lists, as in the Python proxy. A whole answer at these caps is always below
// SearchBytes, so it is never trimmed.
const (
	PeopleCap     = 96 // HolyArrs sends at most 48 counted people, and the composers of the newest titles
	PersonNameCap = 60
	PersonDeptCap = 24
)

// Person is the public shape of one person: only allowlisted fields. The id is the key it is stored
// under, never a field.
type Person struct {
	Name       string `json:"name"`
	Department string `json:"department,omitempty"`
	Portrait   string `json:"portrait,omitempty"`
}

// PersonEntry is a parsed person: id ("person:" and the TMDB number), public fields and the Library
// count note ("3 titles"), if HolyArrs sent a well-formed one.
type PersonEntry struct {
	ID     string
	Person Person
	Note   string
}

// PeopleResult is a parsed people answer: its usable people in upstream order, at most PeopleCap, each
// id once. It may be empty.
type PeopleResult struct{ Entries []PersonEntry }

var (
	personID  = regexp.MustCompile(`^[1-9][0-9]{0,17}\z`)
	countNote = regexp.MustCompile(`^[1-9][0-9]{0,5} titles?\z`)
)

// portraitSize is TMDB's own profile size that fills a tile.
const portraitSize = "h632"

// PeopleSearchSpec is the normalized term and the upstream part of a people search for raw q. raw is the
// q of a target the route package has matched; a term the Python proxy refuses with 400 is
// text.ErrBadTerm.
func PeopleSearchSpec(raw string, label SearchLabeler) (string, Spec, error) {
	if label == nil {
		return "", Spec{}, ErrNoLabeler
	}
	term, err := text.DecodeTerm(raw)
	if err != nil {
		return "", Spec{}, err
	}
	return term, Spec{Name: label("people", term), Path: "/api/v1/people/search?q=" + searchQuote(term), Parse: parsePeople}, nil
}

// PeopleLibrarySpec is the people of the Library: the shelf, which takes no term.
func PeopleLibrarySpec() Spec {
	return Spec{Name: "search people library", Path: "/api/v1/people/shelves/library", Parse: parsePeople}
}

// parsePeople is nil for a body that is not a people answer, else a *PeopleResult. Only the name,
// department, portrait and Library count are copied: no biography, dates or credits.
func parsePeople(raw any) any {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	listed, ok := obj["people"]
	if !ok {
		return nil
	}
	if listed == nil { // an empty Go slice may be sent as null
		listed = []any{}
	}
	if _, ok := listed.([]any); !ok {
		return nil
	}
	var entries []PersonEntry
	seen := map[string]bool{}
	for _, item := range objects(listed) {
		number, isString := item["id"].(string)
		name := public(item["name"], PersonNameCap)
		if len(entries) == PeopleCap || name == "" || !isString || !personID.MatchString(number) {
			continue
		}
		id := "person:" + number
		if seen[id] {
			continue
		}
		seen[id] = true
		person := Person{Name: name, Department: public(item["department"], PersonDeptCap)}
		if path := artwork(item["profile"]); path != "" {
			person.Portrait = resize(path, portraitSize)
		}
		entry := PersonEntry{ID: id, Person: person}
		if note, ok := item["note"].(string); ok && countNote.MatchString(note) {
			entry.Note = note
		}
		entries = append(entries, entry)
	}
	return &PeopleResult{Entries: entries}
}

// PersonRef is a listing of a person by id, with the Library count note if there is one.
type PersonRef struct {
	ID   string `json:"id"`
	Note string `json:"note,omitempty"`
}

// PeopleRow is the one row of a people answer.
type PeopleRow struct {
	ID      string      `json:"id"`
	Type    string      `json:"type"`
	Layout  string      `json:"layout"`
	Heading string      `json:"heading"`
	Items   []PersonRef `json:"items"`
}

// PeopleResponse is search.v2 for type people: the people of a search (Q is the term) or of the
// Library (no Q). It is never trimmed: at the list caps it is far below SearchBytes. Its source is live or
// stale, never partial: there is one part.
type PeopleResponse struct {
	SchemaVersion int               `json:"schema_version"`
	GeneratedAt   string            `json:"generated_at"`
	Source        string            `json:"source"`
	Type          string            `json:"type"`
	Q             string            `json:"q,omitempty"`
	People        map[string]Person `json:"people"`
	Rows          []PeopleRow       `json:"rows"`
	More          bool              `json:"more"`
}

// NoStore is true: a people answer is never kept by the TV's HTTP cache or the proxy's, since it holds the
// term.
func (*PeopleResponse) NoStore() bool { return true }

// PeopleSearch is the answer for the people whose name matches raw q, and its encoding. ErrUnavailable if
// the part is missing or unusable: the caller answers 429 if the part was refused by its own limits, else
// 503. text.ErrBadTerm is a 400.
func PeopleSearch(raw string, label SearchLabeler, load Loader) (*PeopleResponse, []byte, error) {
	term, spec, err := PeopleSearchSpec(raw, label)
	if err != nil {
		return nil, nil, err
	}
	return peopleAnswer(spec, term, "people", "People", load)
}

// PeopleLibrary is the answer for the people of the Library, and its encoding. ErrUnavailable as for
// PeopleSearch.
func PeopleLibrary(load Loader) (*PeopleResponse, []byte, error) {
	return peopleAnswer(PeopleLibrarySpec(), "", "library", "From your Library", load)
}

func peopleAnswer(spec Spec, term, row, heading string, load Loader) (*PeopleResponse, []byte, error) {
	part, ok := load([]Spec{spec})[spec.Name]
	result, usable := part.Value.(*PeopleResult)
	if !ok || !usable || result == nil {
		return nil, nil, ErrUnavailable
	}
	people := map[string]Person{}
	rows := []PeopleRow{}
	if len(result.Entries) > 0 {
		items := make([]PersonRef, 0, len(result.Entries))
		for _, e := range result.Entries {
			if _, held := people[e.ID]; !held {
				people[e.ID] = e.Person
			}
			items = append(items, PersonRef{ID: e.ID, Note: e.Note})
		}
		rows = append(rows, PeopleRow{ID: text.RowID(row), Type: "search_" + row, Layout: "portrait", Heading: heading, Items: items})
	}
	stamp, source := Envelope(map[string]Part{spec.Name: part}, false)
	resp := &PeopleResponse{SchemaVersion: 2, GeneratedAt: stamp, Source: source, Type: "people", Q: term, People: people, Rows: rows}
	body, err := contract.Encode(resp)
	return resp, body, err
}
