// Package route classifies a raw HTTP request target (RequestURI) into a typed
// result. It never decodes the target before matching and never serves anything.
package route

import (
	"regexp"
	"strings"
)

// Kind names what a request target is.
type Kind int

const (
	// KindRefused is a target that no view serves; Result.Status says how to refuse it.
	KindRefused Kind = iota
	KindHome
	KindHomePage
	KindBrowse
	KindSection
	KindNew
	KindNewPage
	KindDownloads
	KindSearch
	KindTitle
	KindSeason
	KindHealth
	KindHomeV1
	KindPreviewV1
	KindPreviewV2
	KindMedia
	KindHLS
	KindArtworkTMDB
	KindArtworkCache
	// pairing.v2: the TV's POST JSON pairing routes and the phone's approval page and form.
	KindPairStart
	KindPairPoll
	KindPairPage
	KindPairApprove
	// request.v2 and releases.v2 reads (the write-rollout panels).
	KindRequest
	KindReleases
	// actions.v2, request.v2 and releases.v2 paired writes (POST JSON under the write rules).
	KindDownloadAction
	KindRequestWrite
	KindReleaseSearch
	KindReleasePick
	KindReleaseNever
	KindReleaseBlock
	KindTitleFollow
	KindTitleHide
	KindTitleDelete
	// actions.v2 read: the actions a TV may offer for one title.
	KindTitleActions
	// library.v2 reads: the media server's movies, one movie, and their artwork.
	KindLibrary
	KindLibraryItem
	KindArtworkLibrary
)

// Result is the classification of one raw request target.
type Result struct {
	Kind Kind
	// Args are the matched groups, in order. Browse has (type, cat, genre) with
	// the unused one empty. Search has (type, raw q); the Library shelf's q is "".
	// Library has (type), LibraryItem (item id), ArtworkLibrary (size, item id, tag).
	Args []string
	// Status is 200 for a routed view, else the refusal status (400 or 404).
	Status int
	// PreviewShape: a refusal under a preview path is answered with the preview
	// contract's error body instead of the general one.
	PreviewShape bool
	// NoStore: the answer carries Cache-Control: no-store (decided from the target
	// before any refusal, so refusals carry it too).
	NoStore bool
	// CORSPath: the path is one a TV page with Origin "null" may read. The Host and
	// Origin guards are the server's; this only says whether the path qualifies.
	CORSPath bool
	// Post: the path names a POST-only route (pairing.v2 write rules: the method refusal is
	// 405 with Allow: POST, and a query, fragment or trailing slash is 400). Set on refusals
	// of that path too.
	Post bool
	// Phone: the path is a phone approval route (HTML answers, local network only). Set on
	// refusals of that path too.
	Phone bool
}

type pattern struct {
	kind Kind
	re   *regexp.Regexp
}

// The exact request targets that may carry a query, as written in the Python proxy.
var queryRoutes = []pattern{
	{KindHome, regexp.MustCompile(`^/tv/v2/home\?type=(all|movies|shows)$`)},
	{KindHomePage, regexp.MustCompile(`^/tv/v2/home/rows\?type=(all|movies|shows)&page=([1-5])$`)},
	{KindBrowse, regexp.MustCompile(`^/tv/v2/browse\?type=(all|movies|shows)&(?:cat=([a-z0-9-]{1,40})|genre=([1-9][0-9]{0,5}))$`)},
	{KindSection, regexp.MustCompile(`^/tv/v2/browse/section\?type=(all|movies|shows)&section=(genres|moods|stories|worlds|eras|world|collections)$`)},
	{KindNew, regexp.MustCompile(`^/tv/v2/new\?type=(all|movies|shows)$`)},
	{KindNewPage, regexp.MustCompile(`^/tv/v2/new/rows\?type=(all|movies|shows)&page=([1-5])$`)},
	{KindDownloads, regexp.MustCompile(`^/tv/v2/downloads\?type=(all|movies|shows)$`)},
	// library.v2 L1: movies only.
	{KindLibrary, regexp.MustCompile(`^/tv/v2/library\?type=(movies)$`)},
}

var titleRoutes = []pattern{
	{KindTitle, regexp.MustCompile(`^/tv/v2/title/(movie|show):([1-9][0-9]{0,17})$`)},
	{KindSeason, regexp.MustCompile(`^/tv/v2/title/show:([1-9][0-9]{0,17})/season/(0|[1-9][0-9]{0,2})$`)},
	// request.v2: one title's Add / Ask panel (titleId: at most 12 digits).
	{KindRequest, regexp.MustCompile(`^/tv/v2/request/(movie|show):([1-9][0-9]{0,11})$`)},
	// actions.v2: the actions one title may offer.
	{KindTitleActions, regexp.MustCompile(`^/tv/v2/title-actions/(movie|show):([1-9][0-9]{0,11})$`)},
}

// releasesRoute is releases.v2's scope grammar. Args: the whole scope, then its kind (movie, show or
// download), its title number or dl- handle, its season and its episode ("" when absent).
var releasesRoute = regexp.MustCompile(`^/tv/v2/releases/((movie):([1-9][0-9]{0,11})|(show):([1-9][0-9]{0,11})` +
	`/season/(0|[1-9][0-9]{0,2})(?:/episode/([1-9][0-9]{0,3}))?|(download)/(dl-[0-9a-f]{16}))$`)

func releasesArgs(raw string) ([]string, bool) {
	m := releasesRoute.FindStringSubmatch(raw)
	if m == nil {
		return nil, false
	}
	switch {
	case m[2] != "":
		return []string{m[1], m[2], m[3], "", ""}, true
	case m[4] != "":
		return []string{m[1], m[4], m[5], m[6], m[7]}, true
	}
	return []string{m[1], m[8], m[9], "", ""}, true
}

// writeReadPrefixes are the write-rollout read paths: never kept, readable by Origin null.
var writeReadPrefixes = []string{"/tv/v2/request/", "/tv/v2/releases/", "/tv/v2/title-actions/"}

func writeRead(target string) bool {
	for _, p := range writeReadPrefixes {
		if strings.HasPrefix(target, p) {
			return true
		}
	}
	return false
}

// libraryRead reports whether a path is library.v2's, which shows watch state: never kept, readable
// by Origin null.
func libraryRead(target string) bool {
	return target == "/tv/v2/library" || strings.HasPrefix(target, "/tv/v2/library/")
}

const (
	searchPrefix = "/tv/v2/search?type="
	searchShelf  = "/tv/v2/search?type=people"
	minTermUnits = 2
	maxTermUnits = 576
)

const tmdbArt = `(w92|w154|w185|w300|w342|w500|w780|w1280|h632|original)/([A-Za-z0-9_-]{1,75}\.(?:jpg|png|webp))`
const cacheArt = `([A-Za-z0-9_-]{1,100}(?:\.[A-Za-z0-9_-]{1,20}){0,3}\.(?:jpg|jpeg|png|webp))`
const libraryID = `([0-9a-f]{32})`
const hlsPart = `(m\.m3u8|v\.m3u8|a\.m3u8|[va]/(?:i|0|[1-9][0-9]{0,3}))`

// Plain-path routes, tried after the query routes and the title routes.
var plainRoutes = []pattern{
	{KindPreviewV1, regexp.MustCompile(`^/tv/v1/preview/(movie|show)(?::|%3[Aa])([1-9][0-9]{0,9})$`)},
	{KindPreviewV2, regexp.MustCompile(`^/tv/v2/preview/(movie|show)(?::|%3[Aa])([1-9][0-9]{0,9})$`)},
	{KindArtworkTMDB, regexp.MustCompile(`^/img/t/` + tmdbArt + `$`)},
	{KindArtworkCache, regexp.MustCompile(`^/img/c/` + cacheArt + `$`)},
	{KindArtworkLibrary, regexp.MustCompile(`^/img/l/(w342|w1280)/` + libraryID + `/([A-Za-z0-9_-]{1,64})$`)},
	{KindLibraryItem, regexp.MustCompile(`^/tv/v2/library/item/` + libraryID + `$`)},
	{KindMedia, regexp.MustCompile(`^/tv/v1/media/([A-Za-z0-9_-]{32})$`)},
	{KindHLS, regexp.MustCompile(`^/tv/v1/hls/([A-Za-z0-9_-]{32})/` + hlsPart + `$`)},
}

var newPaths = map[string]bool{"/tv/v2/new": true, "/tv/v2/new/rows": true}

func refuse(status int) Result { return Result{Kind: KindRefused, Status: status} }

func ok(kind Kind, args []string) Result { return Result{Kind: kind, Args: args, Status: 200} }

// queryRouted matches a raw target against every route that may carry a query.
func queryRouted(raw string) (Result, bool) {
	for _, p := range queryRoutes {
		if m := p.re.FindStringSubmatch(raw); m != nil {
			return ok(p.kind, m[1:]), true
		}
	}
	if raw == searchShelf {
		return ok(KindSearch, []string{"people", ""}), true
	}
	if typ, q, matched := searchTarget(raw); matched {
		return ok(KindSearch, []string{typ, q}), true
	}
	return Result{}, false
}

// searchTarget matches /tv/v2/search?type=T&q=Q where Q is what encodeURIComponent
// produces: 2 to 576 unreserved characters or %XX escapes.
func searchTarget(raw string) (typ, q string, matched bool) {
	rest, found := strings.CutPrefix(raw, searchPrefix)
	if !found {
		return "", "", false
	}
	typ, q, found = strings.Cut(rest, "&q=")
	if !found {
		return "", "", false
	}
	switch typ {
	case "all", "movies", "shows", "people":
	default:
		return "", "", false
	}
	n := 0
	for i := 0; i < len(q); n++ {
		switch c := q[i]; {
		case c == '%':
			if i+2 >= len(q) || !isHex(q[i+1]) || !isHex(q[i+2]) {
				return "", "", false
			}
			i += 3
		case isUnreserved(c):
			i++
		default:
			return "", "", false
		}
	}
	if n < minTermUnits || n > maxTermUnits {
		return "", "", false
	}
	return typ, q, true
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func isUnreserved(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
		strings.IndexByte("_.!~*'()-", c) >= 0
}

var corsPaths = map[string]bool{
	"/healthz": true, "/tv/v1/home": true, "/tv/v2/downloads": true,
	"/tv/v2/home": true, "/tv/v2/home/rows": true, "/tv/v2/browse": true,
	"/tv/v2/browse/section": true, "/tv/v2/new": true, "/tv/v2/new/rows": true,
	"/tv/v2/search": true,
}

// postRoutes are the TV's POST JSON routes (pairing.v2 write rules) by exact path: the two pairing
// routes and every paired write of actions.v2, request.v2 and releases.v2.
var postRoutes = map[string]Kind{
	"/tv/v2/pair/start":           KindPairStart,
	"/tv/v2/pair/poll":            KindPairPoll,
	"/tv/v2/downloads/action":     KindDownloadAction,
	"/tv/v2/request":              KindRequestWrite,
	"/tv/v2/releases/search":      KindReleaseSearch,
	"/tv/v2/releases/pick":        KindReleasePick,
	"/tv/v2/releases/never":       KindReleaseNever,
	"/tv/v2/releases/block-group": KindReleaseBlock,
	"/tv/v2/title/follow":         KindTitleFollow,
	"/tv/v2/title/hide":           KindTitleHide,
	"/tv/v2/title/delete":         KindTitleDelete,
}

var pairPage = regexp.MustCompile(`^/pair\?code=([BCDFGHJKLMNPQRSTVWXZ]{8})$`)

// pairRoute classifies a target whose path (up to the first "?" or "#") is a pairing route or a
// paired write route.
// Only the exact raw target routes; anything else on that path is a 400 of the route's family.
func pairRoute(raw string) (Result, bool) {
	path := raw
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		path = raw[:i]
	}
	var r Result
	exact := strings.TrimSuffix(path, "/")
	if k, ok := postRoutes[exact]; ok {
		r = Result{Kind: k, Post: true, CORSPath: true}
	} else {
		switch exact {
		case "/pair/approve":
			r = Result{Kind: KindPairApprove, Post: true, Phone: true}
		case "/pair":
			r = Result{Kind: KindPairPage, Phone: true}
			if m := pairPage.FindStringSubmatch(raw); m != nil {
				r.Args = m[1:]
			}
		default:
			return Result{}, false
		}
	}
	r.NoStore = true
	switch {
	case r.Kind == KindPairPage && r.Args != nil:
		r.Status = 200
	case r.Kind != KindPairPage && raw == exact:
		r.Status = 200
	default:
		r.Kind, r.Status = KindRefused, 400
	}
	return r, true
}

// Classify classifies the raw RequestURI exactly as the client sent it.
func Classify(raw string) Result {
	if r, ok := pairRoute(raw); ok {
		return r
	}
	target, _, hasQuery := strings.Cut(raw, "?")
	preview := strings.HasPrefix(target, "/tv/v1/preview/") || strings.HasPrefix(target, "/tv/v2/preview/")
	bare := preview || strings.HasPrefix(target, "/tv/v1/media/") || strings.HasPrefix(target, "/tv/v1/hls/")
	r := decide(raw, target, hasQuery, preview, bare)
	r.NoStore = bare || target == "/tv/v2/search" || target == "/tv/v2/downloads" || writeRead(target) ||
		libraryRead(target)
	r.CORSPath = preview || strings.HasPrefix(target, "/tv/v2/title/") || corsPaths[target] || writeRead(target) ||
		libraryRead(target)
	r.PreviewShape = r.Kind == KindRefused && r.Status == 404 && preview
	return r
}

func decide(raw, target string, hasQuery, preview, bare bool) Result {
	// Any query on a preview, media or HLS path, even a bare "?", names nothing.
	if bare && hasQuery {
		return refuse(404)
	}
	// Under /tv/v2/new/ only the two exact paths exist.
	if strings.HasPrefix(target, "/tv/v2/new/") && !newPaths[target] && hasQuery {
		return refuse(404)
	}
	if r, ok := queryRouted(raw); ok {
		return r
	}
	// Only the exact targets above may carry a query; the new paths need one.
	if hasQuery || newPaths[raw] {
		return refuse(400)
	}
	for _, p := range titleRoutes {
		if m := p.re.FindStringSubmatch(raw); m != nil {
			return ok(p.kind, m[1:])
		}
	}
	if args, matched := releasesArgs(raw); matched {
		return ok(KindReleases, args)
	}
	switch raw {
	case "/healthz":
		return ok(KindHealth, nil)
	case "/tv/v1/home":
		return ok(KindHomeV1, nil)
	}
	for _, p := range plainRoutes {
		if m := p.re.FindStringSubmatch(raw); m != nil {
			return ok(p.kind, m[1:])
		}
	}
	return refuse(404)
}
