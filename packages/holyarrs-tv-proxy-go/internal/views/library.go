package views

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"

	"holyarrs-tv-proxy-go/internal/contract"
)

// The Library answers (library.v2): the media server's movies as one user sees them, and one movie
// with its resume position. Nothing private is sent: no user, path, media source or last-played date.

// Bounds of the two answers: the contract's hard limits, and the most movies a row lists.
const (
	LibraryBytes     = 64 * 1024
	LibraryItemBytes = 8 * 1024
	LibraryRowCap    = 20
)

var (
	// ErrBadUser: the media-server user id is not 32 lower-case hex digits, or is all zeros, which
	// media servers read as "no user".
	ErrBadUser = errors.New("views: bad media user id")
	// ErrNoUser: a nil LibraryUser was given.
	ErrNoUser = errors.New("views: no media user")
	// ErrGone: the media server has no such movie, or the id names something else (410 gone).
	ErrGone = errors.New("views: gone")
)

// LibraryUser is the media-server user every library read is made for. An unscoped item query answers
// 200 with a different, plausible count, so nothing in an answer reveals that the user was left out.
// Hence this package makes library Specs only as methods of this type, ParseLibraryUser refuses a
// missing or malformed id, and the zero value is nil, which the views refuse.
//
// That guards against leaving the user out by accident, not against code that sets out to: another
// package can embed a LibraryUser and replace its methods, and a Spec is plain data whose Path any
// caller can rewrite.
//
// TODO(U6): check just before sending that the path names the gate's user. That is the real guard;
// nothing here replaces it.
type LibraryUser interface {
	// String is a fixed word: the id is never logged.
	String() string
	// RecentSpec is the required list part: the count of the user's movies and the newest of them.
	RecentSpec() Spec
	// ContinueSpec is the resumable movies, last played first.
	ContinueSpec() Spec
	// ItemSpec is one item. Its 404 is final: the loader answers it with an Absent part.
	ItemSpec(id string) (Spec, error)

	path(item, query string) string
}

type libraryUser string

var (
	libraryID  = regexp.MustCompile(`^[0-9a-f]{32}\z`)
	libraryNil = regexp.MustCompile(`^0+\z`)
	// libraryTag is an image tag /img/l/ can carry.
	libraryTag = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}\z`)
)

// ParseLibraryUser is the user with this media-server id.
func ParseLibraryUser(id string) (LibraryUser, error) {
	if !libraryID.MatchString(id) || libraryNil.MatchString(id) {
		return nil, ErrBadUser
	}
	return libraryUser(id), nil
}

func (libraryUser) String() string { return "library user" }

// GoString keeps the id out of %#v too.
func (u libraryUser) GoString() string { return u.String() }

// path is the one place a media-server path is made, and it always names the user. Both spellings of
// the parameter are the ones measured to scope their route.
func (u libraryUser) path(item, query string) string {
	if item != "" {
		return "/Items/" + item + "?userId=" + string(u)
	}
	return "/Items?UserId=" + string(u) + query
}

// name is a part name a log may show and a cache may keep: a digest keyed by the user id, so it shows
// neither the user nor the item, and two users never share a part.
func (u libraryUser) name(stage, item string) string {
	mac := hmac.New(sha256.New, []byte(u))
	mac.Write([]byte(stage + ":" + item))
	return "library " + stage + " " + hex.EncodeToString(mac.Sum(nil))[:16]
}

const libraryMovies = "&Recursive=true&IncludeItemTypes=Movie&SortOrder=Descending&Limit=20&Fields=ProviderIds&EnableUserData=true"

func (u libraryUser) RecentSpec() Spec {
	return Spec{Name: u.name("recent", ""), Path: u.path("", libraryMovies+"&SortBy=DateCreated"),
		Parse: func(raw any) any {
			v := parseLibraryRecent(raw)
			if v != nil {
				libraryListArt(raw, v.list)
			}
			return nilless(v)
		}}
}

func (u libraryUser) ContinueSpec() Spec {
	return Spec{Name: u.name("continue", ""), Path: u.path("", libraryMovies+"&Filters=IsResumable&SortBy=DatePlayed"),
		Parse: func(raw any) any {
			v := parseLibraryContinue(raw)
			if v != nil {
				libraryListArt(raw, v.list)
			}
			return nilless(v)
		}}
}

func (u libraryUser) ItemSpec(id string) (Spec, error) {
	if !libraryID.MatchString(id) {
		return Spec{}, ErrBadID
	}
	return Spec{Name: u.name("item", id), Path: u.path(id, ""),
		Parse: func(raw any) any {
			v := parseLibraryItem(raw, id)
			if d, ok := v.(*LibraryDetail); ok {
				item, _ := raw.(map[string]any)
				libraryArt(&d.LibraryMovie, item)
			}
			return v
		}}, nil
}

// libraryListArt gives each movie of list, parsed from the list answer raw, its art. A movie is the
// first upstream movie with its id, as libraryList keeps it.
func libraryListArt(raw any, list []LibraryMovie) {
	obj, _ := raw.(map[string]any)
	byID := map[string]map[string]any{}
	for _, item := range objects(obj["Items"]) {
		if id := str(item["Id"]); item["Type"] == "Movie" && byID[id] == nil {
			byID[id] = item
		}
	}
	for i := range list {
		libraryArt(&list[i], byID[list[i].ID])
	}
}

// libraryArt sets m's art paths from its upstream item: the poster from the primary image's tag, the
// backdrop from the first backdrop's. A tag that /img/l/ could not carry leaves that path out alone.
func libraryArt(m *LibraryMovie, item map[string]any) {
	tags, _ := item["ImageTags"].(map[string]any)
	if tag := str(tags["Primary"]); libraryTag.MatchString(tag) {
		m.Poster = libraryArtPath(LibraryPoster, m.ID, tag)
	}
	if backdrops, _ := item["BackdropImageTags"].([]any); len(backdrops) > 0 {
		if tag := str(backdrops[0]); libraryTag.MatchString(tag) {
			m.Backdrop = libraryArtPath(LibraryBackdrop, m.ID, tag)
		}
	}
}

// The two art sizes library.v2 names: a poster is w342, a backdrop w1280.
const (
	LibraryPoster   = "w342"
	LibraryBackdrop = "w1280"
)

// libraryArtPath is the proxy's path for the art of movie id at size, with the media server's tag.
func libraryArtPath(size, id, tag string) string { return "/img/l/" + size + "/" + id + "/" + tag }

// LibraryMovie is library.v2's movie. Poster and backdrop are /img/l/ paths, set only for a usable
// image tag; neither is ever a media-server URL.
type LibraryMovie struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	Title        string `json:"title"`
	Year         int    `json:"year,omitempty"`
	RuntimeTicks int64  `json:"runtime_ticks,omitempty"`
	ResumeTicks  int64  `json:"resume_ticks"`
	Played       bool   `json:"played"`
	Poster       string `json:"poster,omitempty"`
	Backdrop     string `json:"backdrop,omitempty"`
	To           string `json:"to,omitempty"`
}

// LibraryDetail is library.v2's movieDetail.
type LibraryDetail struct {
	LibraryMovie
	Overview string   `json:"overview,omitempty"`
	Genres   []string `json:"genres,omitempty"`
}

// LibraryRow is one row of the list; it is never sent empty.
type LibraryRow struct {
	ID      string         `json:"id"`
	Heading string         `json:"heading"`
	Items   []LibraryMovie `json:"items"`
}

// LibraryResponse is library.v2's libraryResponse.
type LibraryResponse struct {
	SchemaVersion int          `json:"schema_version"`
	GeneratedAt   string       `json:"generated_at"`
	Source        string       `json:"source"`
	Type          string       `json:"type"`
	Total         int64        `json:"total"`
	Rows          []LibraryRow `json:"rows"`
}

// NoStore is true: the answer shows watch state.
func (*LibraryResponse) NoStore() bool { return true }

// CORS is true: the TV page (Origin "null") reads it.
func (*LibraryResponse) CORS() bool { return true }

// LibraryItemResponse is library.v2's libraryItemResponse.
type LibraryItemResponse struct {
	SchemaVersion int           `json:"schema_version"`
	GeneratedAt   string        `json:"generated_at"`
	Source        string        `json:"source"`
	Item          LibraryDetail `json:"item"`
}

// NoStore is true: the answer shows watch state.
func (*LibraryItemResponse) NoStore() bool { return true }

// CORS is true: the TV page (Origin "null") reads it.
func (*LibraryItemResponse) CORS() bool { return true }

// Library is the list of user's movies, and its encoding. It asks load for both parts together.
// ErrUnavailable without the recent part: a failed read is never an empty library. Without the
// continue part, or with only a stale copy of it, that row is left out and the answer is partial.
func Library(user LibraryUser, load Loader) (*LibraryResponse, []byte, error) {
	if user == nil {
		return nil, nil, ErrNoUser
	}
	if load == nil {
		return nil, nil, ErrUnavailable
	}
	recentSpec, continueSpec := user.RecentSpec(), user.ContinueSpec()
	got := load([]Spec{recentSpec, continueSpec})
	recentPart := got[recentSpec.Name]
	recent, ok := recentPart.Value.(*libraryRecent)
	if !ok || recent == nil {
		return nil, nil, ErrUnavailable
	}
	used := map[string]Part{recentSpec.Name: recentPart}
	rows := []LibraryRow{}
	continuePart := got[continueSpec.Name]
	resumable, ok := continuePart.Value.(*libraryContinue)
	read := ok && resumable != nil && !continuePart.Stale
	if read {
		used[continueSpec.Name] = continuePart
		if len(resumable.list) > 0 {
			rows = append(rows, LibraryRow{ID: "continue", Heading: "Continue watching", Items: resumable.list})
		}
	}
	if len(recent.list) > 0 {
		rows = append(rows, LibraryRow{ID: "recent", Heading: "Recently added", Items: recent.list})
	}
	// The continue part can be newer than the count and hold a movie the count had not seen yet.
	listed := map[string]bool{}
	for _, row := range rows {
		for _, m := range row.Items {
			listed[m.ID] = true
		}
	}
	stamp, source := Envelope(used, !read)
	resp := &LibraryResponse{SchemaVersion: 2, GeneratedAt: stamp, Source: source, Type: "movies",
		Total: max(recent.total, int64(len(listed))), Rows: rows}
	body, err := libraryEncode(resp, LibraryBytes)
	if err != nil {
		return nil, nil, err
	}
	return resp, body, nil
}

// LibraryItem is one movie of user, and its encoding. ErrBadID before load is asked if id is not an
// item id; ErrGone if the media server has no such item or it is not a movie; ErrUnavailable if the
// part is missing, unusable or stale: a resume position is always the current one.
func LibraryItem(user LibraryUser, id string, load Loader) (*LibraryItemResponse, []byte, error) {
	if user == nil {
		return nil, nil, ErrNoUser
	}
	spec, err := user.ItemSpec(id)
	if err != nil {
		return nil, nil, err
	}
	if load == nil {
		return nil, nil, ErrUnavailable
	}
	part := load([]Spec{spec})[spec.Name]
	if _, gone := part.Value.(Absent); gone {
		return nil, nil, ErrGone
	}
	item, ok := part.Value.(*LibraryDetail)
	if !ok || item == nil || part.Stale {
		return nil, nil, ErrUnavailable
	}
	stamp, source := Envelope(map[string]Part{spec.Name: part}, false)
	resp := &LibraryItemResponse{SchemaVersion: 2, GeneratedAt: stamp, Source: source, Item: *item}
	body, err := libraryEncode(resp, LibraryItemBytes)
	if err != nil {
		return nil, nil, err
	}
	return resp, body, nil
}

func libraryEncode(v any, limit int) ([]byte, error) {
	body, err := contract.Encode(v)
	if err != nil {
		return nil, err
	}
	if len(body) > limit {
		return nil, ErrTooLarge
	}
	return body, nil
}
