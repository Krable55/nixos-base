package views

import (
	"encoding/json"
	"strings"
	"testing"
)

// Deliberate divergence from title.py: Python reads a person's known_for through the search lookup
// parser, which keeps markup, URLs and credential-like text in a name. The Go view reads it as every
// other title text of the view, so none of it can reach the public JSON. The parity corpus cleans
// known_for text on both sides (clean_known); this test pins the Go side of the difference.
func TestTitleKnownForTextIsStrictWherePythonKeepsIt(t *testing.T) {
	parse := titleParseKnown("movie", "501")
	raw := map[string]any{"known_for": []any{
		map[string]any{"name": "<b>Bold</b> Film", "ids": map[string]any{"tmdb": json.Number("11")}, "overview": "see https://example.test/x?token=abc123"},
		map[string]any{"name": "https://example.test/secret", "ids": map[string]any{"tmdb": json.Number("12")}},
	}}
	known, ok := parse(raw).(*titleKnown)
	if !ok {
		t.Fatalf("parse = %T", parse(raw))
	}
	for _, e := range known.entries {
		for _, s := range []string{e.Title.Title, e.Title.Summary} {
			if strings.ContainsAny(s, "<>") || strings.Contains(s, "http") || strings.Contains(s, "token=") {
				t.Errorf("entry %q leaks text %q", e.ID, s)
			}
		}
	}
	if len(known.entries) != 1 || known.entries[0].Title.Title != "Bold Film" {
		t.Errorf("entries = %+v, want only the markup-free %q", known.entries, "Bold Film")
	}
}

// Python's `known_for or movies`: an empty object, like an empty list, is false and falls to movies.
func TestTitleKnownForEmptyObjectFallsBackToMovies(t *testing.T) {
	movie := map[string]any{"name": "Fallback Film", "ids": map[string]any{"tmdb": json.Number("21")}}
	for _, empty := range []any{map[string]any{}, []any{}, "", json.Number("0"), false, nil} {
		raw := map[string]any{"known_for": empty, "movies": []any{movie}}
		known, ok := titleParseKnown("movie", "501")(raw).(*titleKnown)
		if !ok || len(known.entries) != 1 {
			t.Errorf("known_for %#v: entries %+v, want the movies list", empty, known)
		}
	}
}
