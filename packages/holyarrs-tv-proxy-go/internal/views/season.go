package views

import (
	"fmt"
	"strconv"

	"holyarrs-tv-proxy-go/internal/contract"
	"holyarrs-tv-proxy-go/internal/text"
)

// SeasonBytes is the size at which trailing episodes are dropped: below the contract's hard 128 KiB.
const SeasonBytes = 120 * 1024

// SeasonEpisode is one episode of a season: only allowlisted fields. State, SizeBytes, Resolution and
// Origin are the Library's, and only for a show it holds.
type SeasonEpisode struct {
	Number     int    `json:"number"`
	Title      string `json:"title,omitempty"`
	Runtime    int    `json:"runtime,omitempty"`
	Aired      string `json:"aired,omitempty"`
	Still      string `json:"still,omitempty"`
	Summary    string `json:"summary,omitempty"`
	State      string `json:"state,omitempty"`
	SizeBytes  int64  `json:"size_bytes,omitempty"`
	Resolution int    `json:"resolution,omitempty"`
	Origin     string `json:"origin,omitempty"`
}

// seasonEpisodes is the parsed season (what the season Spec's Parse makes): its episodes in upstream
// order, each number once, at most titleEpisodeCap. It may be empty.
type seasonEpisodes struct{ list []SeasonEpisode }

// seasonFile is what the Library says of one episode: its state and, if it has a file, the file's
// size and quality in numbers and words (no name, path or group).
type seasonFile struct {
	State      string
	SizeBytes  int64
	Resolution int
	Origin     string
}

// seasonFiles is the parsed Library episodes of a season, by TMDB episode number (what the files
// Spec's Parse makes). It may be empty.
type seasonFiles struct{ byNumber map[int]seasonFile }

// seasonStates is the Library's state of a slot in the words the TV shows.
var seasonStates = map[string]string{"in_library": "available", "better_wanted": "available", "chosen": "downloading",
	"downloading": "downloading", "stalled": "downloading", "importing": "downloading", "wanted": "missing",
	"searching": "missing", "held": "missing", "rejected": "missing", "failed": "attention",
	"needs_a_decision": "attention", "not_out_yet": "upcoming"}

// seasonSpec is the season part of a show: its episodes. A 404 or 400 for it is final (TitleFinal).
func seasonSpec(ident string, wanted int, label TitleLabeler) Spec {
	return Spec{Name: label("season "+strconv.Itoa(wanted), "show", ident),
		Path:  fmt.Sprintf("/api/v1/metadata/show/%s/seasons/%d", ident, wanted),
		Parse: seasonParseEpisodes(wanted)}
}

// seasonFilesSpec is the Library's episodes of a season, for the Library title titleID.
func seasonFilesSpec(ident string, wanted int, titleID int64, label TitleLabeler) Spec {
	return Spec{Name: label("files "+strconv.Itoa(wanted), "show", ident),
		Path:  fmt.Sprintf("/api/v1/titles/%d/episodes?season=%d&files=1", titleID, wanted),
		Parse: seasonParseFiles(wanted)}
}

func seasonParseEpisodes(wanted int) func(raw any) any {
	return func(raw any) any {
		obj, ok := raw.(map[string]any)
		if !ok || !titleSameNumber(obj["season"], wanted) {
			return nil
		}
		listed := obj["episodes"]
		if _, isList := listed.([]any); !isList && listed != nil {
			return nil
		}
		out := &seasonEpisodes{}
		seen := map[int64]bool{}
		for _, episode := range objects(listed) {
			number, ok := titleWhole(episode["number"], 0, 9999)
			if !ok || len(out.list) == titleEpisodeCap || seen[number] {
				continue
			}
			seen[number] = true
			e := SeasonEpisode{Number: int(number),
				Title:   popularPlain(episode["name"], 120),
				Aired:   titleDay(episode["air_day"]),
				Still:   titlePicture(episode["still"], "w780"),
				Summary: summary(popularPlain(episode["overview"], text.JSONUnits))}
			if n, ok := titleWhole(episode["runtime"], 1, 2000); ok {
				e.Runtime = int(n)
			}
			out.list = append(out.list, e)
		}
		return out
	}
}

func seasonParseFiles(wanted int) func(raw any) any {
	return func(raw any) any {
		obj, ok := raw.(map[string]any)
		if !ok {
			return nil
		}
		listed := obj["episodes"]
		if _, isList := listed.([]any); !isList && listed != nil {
			return nil
		}
		out := &seasonFiles{byNumber: map[int]seasonFile{}}
		for _, episode := range objects(listed) {
			// A show with its own episode order keeps TMDB's numbers apart.
			season, ok := episode["tmdb_season"]
			if !ok {
				season = episode["season"]
			}
			number, ok := episode["tmdb_episode"]
			if !ok {
				number = episode["episode"]
			}
			count, hasCount := titleWhole(number, 0, 9999)
			slots := objects(episode["slots"])
			if !titleSameNumber(season, wanted) || !hasCount || len(slots) == 0 {
				continue
			}
			slot := slots[0]
			for _, s := range slots {
				if _, held := s["file"].(map[string]any); held {
					slot = s
					break
				}
			}
			var fields seasonFile
			if state, ok := slot["state"].(string); ok {
				fields.State = seasonStates[state]
			}
			// The upstream File has no JSON names: its Go field names are the keys.
			if held, ok := slot["file"].(map[string]any); ok {
				quality, _ := held["Quality"].(map[string]any)
				if n, ok := titleWhole(held["Size"], 1, 1e15); ok {
					fields.SizeBytes = n
				}
				if n, ok := titleWhole(quality["resolution"], 100, 9999); ok {
					fields.Resolution = int(n)
				}
				fields.Origin = popularPlain(quality["source"], 16)
			}
			if _, held := out.byNumber[int(count)]; !held {
				out.byNumber[int(count)] = fields
			}
		}
		return out
	}
}

// SeasonResponse is title.v2 for one season of a show. Available is the number of episodes the
// Library holds, sent only when the Library answered.
type SeasonResponse struct {
	SchemaVersion int             `json:"schema_version"`
	GeneratedAt   string          `json:"generated_at"`
	Source        string          `json:"source"`
	Type          string          `json:"type"`
	ID            string          `json:"id"`
	Season        int             `json:"season"`
	Count         int             `json:"count"`
	Available     *int            `json:"available,omitempty"`
	Episodes      []SeasonEpisode `json:"episodes"`
}

// SeasonPage is the answer for one season of a show by TMDB id, and its encoding (within SeasonBytes).
// It asks load for the show's page, then for the season's episodes and, if the page names a Library
// title, the Library's episodes of that season together. The page and the season are required:
// ErrMissing if HolyArrs has no such show or season (a part is Absent, or the show is hidden),
// ErrUnavailable if either is unusable (the caller answers 429 if the part was refused by its own
// limits, else 503). Without the Library's episodes the answer is partial. ErrBadID, ErrBadSeason and
// ErrNoLabeler are refused before load is asked.
func SeasonPage(ident, season string, label TitleLabeler, load Loader) (*SeasonResponse, []byte, error) {
	return seasonWithin(ident, season, label, load, SeasonBytes)
}

func seasonWithin(ident, season string, label TitleLabeler, load Loader, limit int) (*SeasonResponse, []byte, error) {
	if !titleIdent.MatchString(ident) {
		return nil, nil, ErrBadID
	}
	if !titleSeason.MatchString(season) {
		return nil, nil, ErrBadSeason
	}
	if label == nil {
		return nil, nil, ErrNoLabeler
	}
	wanted, _ := strconv.Atoi(season)
	if load == nil {
		return nil, nil, ErrUnavailable
	}
	mainSpec, err := TitleMainSpec("show", ident, label)
	if err != nil {
		return nil, nil, err
	}
	mainPart, ok := load([]Spec{mainSpec})[mainSpec.Name]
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
	episodesSpec := seasonSpec(ident, wanted, label)
	calls := []Spec{episodesSpec}
	var filesSpec Spec
	if page.titleID != 0 {
		filesSpec = seasonFilesSpec(ident, wanted, page.titleID, label)
		calls = append(calls, filesSpec)
	}
	got := load(calls)
	seasonPart, ok := got[episodesSpec.Name]
	if !ok {
		return nil, nil, ErrUnavailable
	}
	if _, gone := seasonPart.Value.(Absent); gone {
		return nil, nil, ErrMissing
	}
	episodes, ok := seasonPart.Value.(*seasonEpisodes)
	if !ok || episodes == nil {
		return nil, nil, ErrUnavailable
	}
	parts := map[string]Part{mainSpec.Name: mainPart, episodesSpec.Name: seasonPart}
	var files *seasonFiles
	if page.titleID != 0 {
		if p, ok := got[filesSpec.Name]; ok {
			if v, ok := p.Value.(*seasonFiles); ok && v != nil {
				parts[filesSpec.Name], files = p, v
			}
		}
	}
	listed := make([]SeasonEpisode, 0, len(episodes.list))
	available := 0
	for _, e := range episodes.list {
		if files != nil {
			f := files.byNumber[e.Number]
			e.State, e.SizeBytes, e.Resolution, e.Origin = f.State, f.SizeBytes, f.Resolution, f.Origin
		}
		if e.State == "available" {
			available++
		}
		listed = append(listed, e)
	}
	stamp, source := Envelope(parts, page.titleID != 0 && files == nil)
	resp := &SeasonResponse{SchemaVersion: 2, GeneratedAt: stamp, Source: source, Type: "show", ID: "show:" + ident,
		Season: wanted, Count: len(listed), Episodes: listed}
	if files != nil {
		resp.Available = &available
	}
	for {
		body, err := contract.Encode(resp)
		if err != nil {
			return nil, nil, err
		}
		if len(body) <= limit {
			return resp, body, nil
		}
		if len(resp.Episodes) == 0 {
			// Python keeps cutting an empty list for ever; nothing is left to drop, so nothing is sent.
			return nil, nil, ErrUnavailable
		}
		resp.Episodes = resp.Episodes[:len(resp.Episodes)*3/4]
		resp.Source = partialIfLive(resp.Source)
	}
}
