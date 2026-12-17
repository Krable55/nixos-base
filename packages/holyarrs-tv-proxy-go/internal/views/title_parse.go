package views

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
)

// titleWhole is v if it is an integer from low to high: Python's `type(v) is int` and a range. Only
// an integer json.Number is one: never a bool, string, or a number with a fraction or exponent.
func titleWhole(v any, low, high int64) (int64, bool) {
	n, ok := asInt(v)
	if !ok || n < low || n > high {
		return 0, false
	}
	return n, true
}

// titleNumber is v to one decimal if it is a number above 0 and at most high, as Python's
// `round(v, 1)` gives it (the nearest, a tie to the even digit). A number that rounds to 0 is still
// returned: callers decide what a 0.0 means.
func titleNumber(v any, high float64) (float64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(string(n), 64)
	if (err != nil && !math.IsInf(f, 0)) || !(f > 0 && f <= high) {
		return 0, false
	}
	rounded, _ := strconv.ParseFloat(strconv.FormatFloat(f, 'f', 1, 64), 64)
	return rounded, true
}

// titleDay is the first ten characters of v if they are YYYY-MM-DD in ASCII digits (the date is
// not checked), else "".
func titleDay(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	runes := 0
	end := len(s)
	for i := range s {
		if runes == 10 {
			end = i
			break
		}
		runes++
	}
	head := s[:end]
	if len(head) != 10 { // fewer than ten characters, or a wide one among them
		return ""
	}
	for i := 0; i < 10; i++ {
		switch c := head[i]; {
		case i == 4 || i == 7:
			if c != '-' {
				return ""
			}
		case c < '0' || c > '9':
			return ""
		}
	}
	return head
}

// titleSameNumber is Python's `v == n` for an upstream value: 1.0 and true equal 1, false equals 0.
func titleSameNumber(v any, n int) bool {
	switch v := v.(type) {
	case bool:
		return v == (n == 1) && (n == 0 || n == 1)
	case json.Number:
		if i, ok := asInt(v); ok {
			return i == int64(n)
		}
		f, err := strconv.ParseFloat(string(v), 64)
		return err == nil && f == float64(n)
	}
	return false
}

// Bounds of the title answers, as in the Python proxy.
const (
	titleRowCap      = 18
	titleCastCap     = 20
	titleCrewCap     = 2
	titleTrailerCap  = 12
	titleBackdropCap = 4
	titleReviewCap   = 3
	titleAuthorCap   = 40
	titleSeasonCap   = 100
	titleEpisodeCap  = 200
	titleStudioCap   = 3
	titleCountryCap  = 4
)

// TitleTrailer is a trailer by name and kind only: the YouTube key never leaves the proxy, and
// there is no field for it.
type TitleTrailer struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Official bool   `json:"official"`
}

// TitleCredit is one person of the cast or crew. ID is "person:" and the TMDB number.
type TitleCredit struct {
	Name      string `json:"name"`
	Role      string `json:"role"`
	ID        string `json:"id,omitempty"`
	Character string `json:"character,omitempty"`
	Portrait  string `json:"portrait,omitempty"`
}

// TitleSeason is one season of a show's page: its number, episode count and year.
type TitleSeason struct {
	Number   int `json:"number"`
	Episodes int `json:"episodes"`
	Year     int `json:"year,omitempty"`
}

// TitleMembers is the members' score (out of 10, one decimal) and the number of votes.
type TitleMembers struct {
	Value float64 `json:"value"`
	Votes int64   `json:"votes"`
}

// TitleDetails is the part of a title answer that comes from its page: the title itself and only the
// allowlisted fields around it. A show always has Seasons (possibly empty); a movie never.
type TitleDetails struct {
	Title         Title          `json:"title"`
	Logo          string         `json:"logo,omitempty"`
	Tagline       string         `json:"tagline,omitempty"`
	Certification string         `json:"certification,omitempty"`
	Runtime       int            `json:"runtime,omitempty"`
	Status        string         `json:"status,omitempty"`
	Released      string         `json:"released,omitempty"`
	Ended         string         `json:"ended,omitempty"`
	Backdrops     []string       `json:"backdrops,omitempty"`
	Studios       []string       `json:"studios,omitempty"`
	Countries     []string       `json:"countries,omitempty"`
	Language      string         `json:"language,omitempty"`
	Trailers      []TitleTrailer `json:"trailers,omitempty"`
	Cast          []TitleCredit  `json:"cast,omitempty"`
	Crew          []TitleCredit  `json:"crew,omitempty"`
	Budget        int64          `json:"budget,omitempty"`
	Revenue       int64          `json:"revenue,omitempty"`
	Seasons       *[]TitleSeason `json:"seasons,omitempty"`
	Members       *TitleMembers  `json:"members,omitempty"`
}

// titleLead is the first actor with a TMDB id: the web's "More with" row.
type titleLead struct{ Number, Name, Character string }

// titleMain is the parsed page of a title (what TitleMainSpec's Parse makes).
type titleMain struct {
	answer  TitleDetails
	similar []Entry
	titleID int64
	quality string
	lead    *titleLead
}

var (
	titlePerson   = regexp.MustCompile(`^(?:tmdb:)?([1-9][0-9]{0,17})\z`)
	titleCountry  = regexp.MustCompile(`^[A-Z]{2}\z`)
	titleLanguage = regexp.MustCompile(`^[a-z]{2,3}\z`)
)

// titleCode is s if it is a string of the pattern, else "".
func titleCode(v any, pattern *regexp.Regexp) string {
	if s, ok := v.(string); ok && pattern.MatchString(s) {
		return s
	}
	return ""
}

// titleListed is the elements of raw[field] if it is a list, else none.
func titleListed(raw map[string]any, field string) []any {
	list, _ := raw[field].([]any)
	return list
}

// titlePicture is the local art path of an upstream address at one TMDB size, or "".
func titlePicture(v any, size string) string {
	if path := artwork(v); path != "" {
		return resize(path, size)
	}
	return ""
}

// titleDetails parses a title page. It is nil for a body that is not that title's page or has no
// usable name, and Absent for a title the key's owner hid: home and search drop it too.
func titleDetails(kind, ident string) func(raw any) any {
	return func(raw any) any {
		obj, ok := raw.(map[string]any)
		if !ok || obj["kind"] != kind || obj["tmdb_id"] != ident {
			return nil
		}
		if obj["hidden"] == true {
			return Absent{}
		}
		entry, ok := popularTitle(obj)
		if !ok {
			return nil
		}
		dates, _ := obj["dates"].(map[string]any)
		a := TitleDetails{Title: entry.Title,
			Logo:          titlePicture(obj["logo"], "w500"),
			Tagline:       popularPlain(obj["tagline"], 160),
			Certification: popularPlain(obj["rating"], 12),
			Status:        popularPlain(obj["status"], 32),
			Language:      titleCode(obj["original_language"], titleLanguage)}
		if n, ok := titleWhole(obj["runtime_minutes"], 1, 2000); ok {
			a.Runtime = int(n)
		} else if n, ok := titleWhole(obj["episode_runtime"], 1, 2000); ok {
			a.Runtime = int(n)
		}
		if a.Released = titleDay(dates["theaters"]); a.Released == "" {
			if a.Released = titleDay(dates["first_air"]); a.Released == "" {
				a.Released = titleDay(dates["digital"])
			}
		}
		if kind == "show" {
			a.Ended = titleDay(dates["last_air"])
		}
		for _, b := range titleListed(obj, "backdrops") {
			if p := titlePicture(b, "w780"); p != "" && len(a.Backdrops) < titleBackdropCap {
				a.Backdrops = append(a.Backdrops, p)
			}
		}
		for _, s := range titleListed(obj, "studios") {
			if p := popularPlain(s, 60); p != "" && len(a.Studios) < titleStudioCap {
				a.Studios = append(a.Studios, p)
			}
		}
		for _, c := range titleListed(obj, "origin_country") {
			if code := titleCode(c, titleCountry); code != "" && len(a.Countries) < titleCountryCap {
				a.Countries = append(a.Countries, code)
			}
		}
		a.Trailers = titleTrailers(obj)
		a.Cast = titleCredits(obj, "actor", titleCastCap)
		a.Crew = append(titleCredits(obj, "director", titleCrewCap), titleCredits(obj, "creator", titleCrewCap)...)
		if kind == "movie" {
			if n, ok := titleWhole(obj["budget"], 1, 1e12); ok {
				a.Budget = n
			}
			if n, ok := titleWhole(obj["revenue"], 1, 1e13); ok {
				a.Revenue = n
			}
		} else {
			seasons := titleSeasons(obj)
			a.Seasons = &seasons
		}
		if score, ok := titleNumber(obj["score"], 10); ok && score != 0 {
			if votes, ok := titleWhole(obj["votes"], 1, 1e9); ok {
				a.Members = &TitleMembers{Value: score, Votes: votes}
			}
		}
		page := &titleMain{answer: a}
		for _, e := range popularEntries(obj["similar"]) {
			if e.ID != kind+":"+ident && len(page.similar) < titleRowCap {
				page.similar = append(page.similar, e)
			}
		}
		page.titleID, _ = titleWhole(obj["title_id"], 1, 1e15)
		if q, _ := obj["quality"].(string); q == "HD" || q == "4K" {
			page.quality = q
		}
		for _, p := range a.Cast {
			if p.ID != "" {
				page.lead = &titleLead{Number: p.ID[len("person:"):], Name: p.Name, Character: p.Character}
				break
			}
		}
		return page
	}
}

// titleTrailers are names and kinds only; the key is never read.
func titleTrailers(raw map[string]any) []TitleTrailer {
	var out []TitleTrailer
	for _, video := range objects(raw["videos"]) {
		name, kind := popularPlain(video["name"], 80), popularPlain(video["type"], 24)
		if name != "" && kind != "" && len(out) < titleTrailerCap {
			out = append(out, TitleTrailer{Name: name, Type: kind, Official: video["official"] == true})
		}
	}
	return out
}

// titleCredits are at most cap of the named people of a role, in upstream order.
func titleCredits(raw map[string]any, role string, limit int) []TitleCredit {
	var out []TitleCredit
	for _, person := range objects(raw["people"]) {
		name := popularPlain(person["name"], PersonNameCap)
		if person["role"] != role || name == "" || len(out) == limit {
			continue
		}
		credit := TitleCredit{Name: name, Role: role, Character: popularPlain(person["character"], 80),
			Portrait: titlePicture(person["profile"], "h632")}
		if id, ok := person["id"].(string); ok {
			if m := titlePerson.FindStringSubmatch(id); m != nil {
				credit.ID = "person:" + m[1]
			}
		}
		out = append(out, credit)
	}
	return out
}

// titleSeasons are the seasons of a show's page, at most titleSeasonCap.
func titleSeasons(raw map[string]any) []TitleSeason {
	out := []TitleSeason{}
	for _, season := range objects(raw["seasons"]) {
		number, ok1 := titleWhole(season["number"], 0, 999)
		count, ok2 := titleWhole(season["episode_count"], 0, 9999)
		if ok1 && ok2 && len(out) < titleSeasonCap {
			s := TitleSeason{Number: int(number), Episodes: int(count)}
			if year, ok := titleWhole(season["year"], 1870, 2100); ok {
				s.Year = int(year)
			}
			out = append(out, s)
		}
	}
	return out
}
