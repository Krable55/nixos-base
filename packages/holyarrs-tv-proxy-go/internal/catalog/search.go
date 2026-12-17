package catalog

import (
	"holyarrs-tv-proxy-go/internal/views"
)

// search is Python Search.answer: lookups and people searches through the search partition with a
// slot, the Library shelf through its own partition without one; both pay the search bucket.
// It returns the body, the names whose refusal makes ErrUnavailable a 429, and the view's error.
func (q *request) search(kind, raw string) ([]byte, []string, error) {
	c := q.c
	slotted := limit{lim: c.searchLim, slot: true}
	switch {
	case kind == "people" && raw == "":
		_, body, err := views.PeopleLibrary(q.limited(partShelf, plain, limit{lim: c.searchLim}))
		return body, []string{views.PeopleLibrarySpec().Name}, err
	case kind == "people":
		_, spec, err := views.PeopleSearchSpec(raw, c.cfg.SearchLabel)
		if err != nil {
			return nil, nil, err
		}
		_, body, err := views.PeopleSearch(raw, c.cfg.SearchLabel, q.limited(partSearch, plain, slotted))
		return body, []string{spec.Name}, err
	}
	_, specs, err := views.SearchSpecs(kind, raw, c.cfg.SearchLabel)
	if err != nil {
		return nil, nil, err
	}
	names := make([]string, len(specs))
	for i, s := range specs {
		names[i] = s.Name
	}
	_, body, err := views.Search(kind, raw, c.cfg.SearchLabel, q.limited(partSearch, plain, slotted))
	return body, names, err
}
