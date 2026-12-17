package views

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"holyarrs-tv-proxy-go/internal/text"
)

// srchLeaks are values the oracle's hostile bodies put into fields that are not allowlisted. None may reach an answer.
var srchLeaks = []string{"hak_topsecret", "10.0.0.5", "8989", "/data/media/x", "Born at", "YTKEY", "nm0000158", "tt1", "api_key", "trailer_key",
	"biography", "popularity", "imdb", "card_art", "art_has_title", "streaming", "\"fresh\"", "\"trailer\"", "\"url\"", "\"path\""}

var (
	srchTitleID  = regexp.MustCompile(`^(movie|show):[1-9][0-9]{0,17}$`)
	srchPersonID = regexp.MustCompile(`^person:[1-9][0-9]{0,17}$`)
	srchLocalArt = regexp.MustCompile(`^/img/(t/(w92|w154|w185|w300|w342|w500|w780|w1280|h632|original)/[A-Za-z0-9_-]{1,75}\.(jpg|png|webp)|c/[A-Za-z0-9_.-]{1,130}\.(jpg|jpeg|png|webp))$`)
)

// TestSearchCorpusAnswersCarryNothingPrivate asserts, over every answered case of the Python corpus, that no value of a
// field outside the allowlist, no upstream address and no credential-like value is in the answer, that ids and art
// paths have only their public shapes, and that every reference points at something the answer holds.
func TestSearchCorpusAnswersCarryNothingPrivate(t *testing.T) {
	var g struct {
		Cases []srchCase `json:"cases"`
	}
	srchReadGz(t, &g)
	checked := 0
	for _, c := range g.Cases {
		if !strings.HasPrefix(c.Want.Result, "rejected") && !strings.HasPrefix(c.Want.Result, "error") {
			f := c.fake(t)
			body, _, _, err := srchAnswer(c, f)
			if err != nil {
				t.Fatalf("%s: %v", c.Name, err)
			}
			checked++
			for _, leak := range srchLeaks {
				if strings.Contains(string(body), leak) {
					t.Errorf("%s: answer holds %q: %.300s", c.Name, leak, body)
				}
			}
			srchCheckAnswer(t, c.Name, c.Kind, body)
			// The term reaches the answer's q alone: no part name carries it.
			if c.Q != nil {
				for _, names := range f.calls {
					for _, name := range names {
						if term, err := text.DecodeTerm(*c.Q); err == nil && len(term) >= 3 && strings.Contains(strings.ToLower(name), strings.ToLower(term)) {
							t.Errorf("%s: part name %q carries the term", c.Name, name)
						}
					}
				}
			}
		}
	}
	if checked < 1000 {
		t.Errorf("only %d answers checked", checked)
	}
}

func srchCheckAnswer(t *testing.T, name, kind string, body []byte) {
	t.Helper()
	var shape struct {
		Titles map[string]map[string]any `json:"titles"`
		People map[string]Person         `json:"people"`
		Rows   []struct {
			Type  string `json:"type"`
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(body, &shape); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	allowed := map[string]bool{"title": true, "kind": true, "summary": true, "year": true, "genres": true, "poster": true, "backdrop": true, "mark": true}
	for id, title := range shape.Titles {
		if !srchTitleID.MatchString(id) {
			t.Errorf("%s: title id %q", name, id)
		}
		for field, v := range title {
			if !allowed[field] {
				t.Errorf("%s: title %s has field %q", name, id, field)
			}
			if s, ok := v.(string); ok && (field == "poster" || field == "backdrop") && !srchLocalArt.MatchString(s) {
				t.Errorf("%s: %s %s = %q is not a local art path", name, id, field, s)
			}
		}
	}
	for id, p := range shape.People {
		if !srchPersonID.MatchString(id) {
			t.Errorf("%s: person id %q", name, id)
		}
		if text.Private(p.Name) || text.Private(p.Department) || p.Name == "" {
			t.Errorf("%s: person %s = %+v is private or nameless", name, id, p)
		}
		if p.Portrait != "" && !srchLocalArt.MatchString(p.Portrait) {
			t.Errorf("%s: portrait %q", name, p.Portrait)
		}
	}
	for _, row := range shape.Rows {
		if len(row.Items) == 0 || len(row.Items) > ItemCap && kind != "people" || len(row.Items) > PeopleCap {
			t.Errorf("%s: row %s has %d items", name, row.Type, len(row.Items))
		}
		for _, it := range row.Items {
			if _, ok := shape.Titles[it.ID]; !ok {
				if _, ok := shape.People[it.ID]; !ok {
					t.Errorf("%s: row %s lists %q, which the answer does not hold", name, row.Type, it.ID)
				}
			}
		}
	}
	if len(shape.Rows) > 3 {
		t.Errorf("%s: %d rows", name, len(shape.Rows))
	}
}
