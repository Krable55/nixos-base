package views

import (
	"encoding/json"
	"fmt"

	"holyarrs-tv-proxy-go/internal/text"
)

// titleScoreScales are the outside score sources and the scale each is given on, in the order they
// are listed.
var titleScoreScales = []struct {
	source string
	top    int
}{{"imdb", 10}, {"rt_critics", 100}, {"rt_audience", 100}, {"metacritic", 100}}

// TitleScore is one outside score on its own scale.
type TitleScore struct {
	Source string  `json:"source"`
	Value  float64 `json:"value"`
	Max    int     `json:"max"`
}

// titleScores is the parsed outside scores (what the extras Spec's Parse makes). It may be empty.
type titleScores struct{ list []TitleScore }

func titleParseExtras(raw any) any {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	found := map[string]TitleScore{}
	for _, score := range objects(obj["scores"]) {
		source, ok := score["source"].(string)
		if !ok {
			continue
		}
		for _, scale := range titleScoreScales {
			if scale.source != source || !titleSameNumber(score["max"], scale.top) {
				continue
			}
			if value, ok := titleNumber(score["value"], float64(scale.top)); ok && value != 0 {
				if _, held := found[source]; !held {
					found[source] = TitleScore{Source: source, Value: value, Max: scale.top}
				}
			}
		}
	}
	out := &titleScores{}
	for _, scale := range titleScoreScales {
		if s, ok := found[scale.source]; ok {
			out.list = append(out.list, s)
		}
	}
	return out
}

// titleMoreFrom is more of the director's or creator's titles: the person, their role (director,
// creator or ""), and the titles but the page's own.
type titleMoreFrom struct {
	person, role string
	entries      []Entry
}

func titleParseMoreFrom(kind, ident string) func(raw any) any {
	return func(raw any) any {
		obj, ok := raw.(map[string]any)
		if !ok {
			return nil
		}
		items, ok := obj["items"].([]any)
		if !ok {
			return nil
		}
		out := &titleMoreFrom{person: popularPlain(obj["person"], PersonNameCap)}
		if role, _ := obj["role"].(string); role == "director" || role == "creator" {
			out.role = role
		}
		out.entries = titleOthers(popularEntries(items), kind, ident)
		return out
	}
}

// titleOthers are at most titleRowCap of the entries, but the title itself.
func titleOthers(entries []Entry, kind, ident string) []Entry {
	var out []Entry
	for _, e := range entries {
		if e.ID != kind+":"+ident && len(out) < titleRowCap {
			out = append(out, e)
		}
	}
	return out
}

// titleKnown is the lead's best known movies: the entries of the "More with" row.
type titleKnown struct{ entries []Entry }

// titleTruthy is Python's truth of a decoded value.
func titleTruthy(v any) bool {
	switch v := v.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case json.Number:
		f, _ := v.Float64()
		return f != 0
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	}
	return true
}

func titleParseKnown(kind, ident string) func(raw any) any {
	return func(raw any) any {
		obj, ok := raw.(map[string]any)
		if !ok {
			return nil
		}
		listed := obj["known_for"]
		if !titleTruthy(listed) {
			listed = obj["movies"]
		}
		seen := map[string]bool{}
		var entries []Entry
		for _, movie := range objects(listed) {
			if e, ok := titleLookupItem(movie); ok && e.ID != kind+":"+ident && !seen[e.ID] {
				seen[e.ID] = true
				entries = append(entries, e)
			}
		}
		if len(entries) > titleRowCap {
			entries = entries[:titleRowCap]
		}
		return &titleKnown{entries: entries}
	}
}

// titleLookupItem is the movie of a person's known list, read as a search lookup item is: the same
// fields are handed on and ownership comes from title_id. Unlike the Python proxy, whose lookup
// parser keeps markup and private-looking text in a name, its text is read as every other title
// text of this view is: nothing private can reach a title.
func titleLookupItem(raw map[string]any) (Entry, bool) {
	if raw["hidden"] == true {
		return Entry{}, false
	}
	var number any
	if ids, ok := raw["ids"].(map[string]any); ok {
		number = ids["tmdb"]
		if _, isInt := asInt(number); isInt {
			number = string(number.(json.Number))
		}
	}
	owned := false
	if id, ok := asInt(raw["title_id"]); ok {
		owned = id > 0
	} else if s, ok := raw["title_id"].(string); ok {
		owned = s != ""
	}
	view := map[string]any{"kind": "movie", "tmdb_id": number, "in_library": owned}
	for _, field := range []string{"name", "overview", "year", "genres", "poster", "backdrop", "owned_on", "ask"} {
		view[field] = raw[field]
	}
	return popularTitle(view)
}

// TitleReview is one review: no spoilers, the text cut between words.
type TitleReview struct {
	Author string   `json:"author"`
	Text   string   `json:"text"`
	Rating *float64 `json:"rating,omitempty"`
	Date   string   `json:"date,omitempty"`
}

// titleReviews is the parsed reviews (what the reviews Spec's Parse makes). It may be empty.
type titleReviews struct{ list []TitleReview }

func titleParseReviews(raw any) any {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	reviews := obj["reviews"]
	if _, isList := reviews.([]any); !isList && reviews != nil {
		return nil
	}
	out := &titleReviews{}
	for _, review := range objects(reviews) {
		author := popularPlain(review["author"], titleAuthorCap)
		body := summary(popularPlain(review["text"], text.JSONUnits))
		if review["spoiler"] == true || author == "" || body == "" || len(out.list) == titleReviewCap {
			continue
		}
		r := TitleReview{Author: author, Text: body, Date: titleDay(review["date"])}
		if rating, ok := titleNumber(review["rating"], 10); ok {
			r.Rating = &rating
		}
		out.list = append(out.list, r)
	}
	return out
}

// TitleLibrarySeason is how much of one season the Library holds.
type TitleLibrarySeason struct {
	Number    int `json:"number"`
	Episodes  int `json:"episodes"`
	InLibrary int `json:"in_library"`
}

// TitleLibrary is what the Library holds of a title and how it is kept, in words and counts: no
// path, file, tag or person. KeepUpToDate is sent whenever the Library answered; a title the page
// says is in the Library but the Library did not answer for has an empty library.
type TitleLibrary struct {
	SizeBytes    int64                 `json:"size_bytes,omitempty"`
	Rules        string                `json:"rules,omitempty"`
	KeepUpToDate *bool                 `json:"keep_up_to_date,omitempty"`
	Network      string                `json:"network,omitempty"`
	Status       string                `json:"status,omitempty"`
	SeasonChoice string                `json:"season_choice,omitempty"`
	NewSeasons   string                `json:"new_seasons,omitempty"`
	EpisodeOrder string                `json:"episode_order,omitempty"`
	Episodes     *int                  `json:"episodes,omitempty"`
	InLibrary    *int                  `json:"in_library,omitempty"`
	Missing      *int                  `json:"missing,omitempty"`
	Downloading  *int                  `json:"downloading,omitempty"`
	Seasons      *[]TitleLibrarySeason `json:"seasons,omitempty"`
	Quality      string                `json:"quality,omitempty"`
}

func titleParseLibrary(kind string) func(raw any) any {
	return func(raw any) any {
		obj, ok := raw.(map[string]any)
		if !ok || obj["kind"] != kind {
			return nil
		}
		keep := obj["keep_up_to_date"] == true
		out := &TitleLibrary{Rules: popularPlain(obj["pick_rules_name"], 40), KeepUpToDate: &keep}
		if n, ok := titleWhole(obj["size_bytes"], 1, 1e16); ok {
			out.SizeBytes = n
		}
		show, isShow := obj["show"].(map[string]any)
		if kind != "show" || !isShow {
			return out
		}
		out.Network, out.Status = popularPlain(show["network"], 40), popularPlain(show["status"], 32)
		out.SeasonChoice, out.NewSeasons, out.EpisodeOrder = token(show["season_choice"]), token(show["new_seasons"]), token(show["episode_order"])
		for field, dst := range map[string]**int{"episodes": &out.Episodes, "in_library": &out.InLibrary, "missing": &out.Missing, "downloading": &out.Downloading} {
			if n, ok := titleWhole(show[field], 0, 99999); ok {
				v := int(n)
				*dst = &v
			}
		}
		counts := []TitleLibrarySeason{}
		for _, season := range objects(show["seasons"]) {
			number, ok1 := titleWhole(season["number"], 0, 999)
			held, ok2 := titleWhole(season["in_library"], 0, 9999)
			total, ok3 := titleWhole(season["episodes"], 0, 9999)
			if ok1 && ok2 && ok3 && len(counts) < titleSeasonCap {
				counts = append(counts, TitleLibrarySeason{Number: int(number), Episodes: int(total), InLibrary: int(held)})
			}
		}
		out.Seasons = &counts
		return out
	}
}

// titleSecond are the parts a title page asks for once it has its page, together: the lead actor's
// people page, if the page has a lead, and the Library title, if the page has an id for it.
func titleSecond(kind, ident string, label TitleLabeler, page *titleMain) []Spec {
	var specs []Spec
	if page.lead != nil {
		specs = append(specs, Spec{Name: label("people", kind, ident),
			Path:  "/api/v1/people/" + page.lead.Number + "?role=actor&sort=popular&page_size=24&page=1",
			Parse: titleParseKnown(kind, ident)})
	}
	if page.titleID != 0 {
		specs = append(specs, Spec{Name: label("library", kind, ident), Path: fmt.Sprintf("/api/v1/titles/%d", page.titleID),
			Parse: titleParseLibrary(kind)})
	}
	return specs
}
