package difftest

// Fixture generation: Generate turns a seed into a fully materialised corpus (every upstream body
// is bytes, every request is raw bytes with side placeholders). It reads fixture files and nothing
// else; it never talks to a server. ValidateCorpus refuses an empty or malformed corpus.

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Answer is one scripted upstream (HolyArrs or googlevideo) answer.
type Answer struct {
	Status   int         `json:"status"`
	Body     []byte      `json:"body,omitempty"`
	Type     string      `json:"type,omitempty"`  // Content-Type; "" means application/json, "-" means none
	Types    []string    `json:"types,omitempty"` // several Content-Type headers
	Header   [][2]string `json:"header,omitempty"`
	DelayMS  int         `json:"delay_ms,omitempty"`  // wait before the head (ends early if the caller leaves)
	Chunked  bool        `json:"chunked,omitempty"`   // no Content-Length: chunked framing
	CutAfter int         `json:"cut_after,omitempty"` // promise the full length, send this many bytes, close
	Ranges   bool        `json:"ranges,omitempty"`    // answer a Range with 206 and Content-Range
	Location string      `json:"location,omitempty"`  // 3xx target; "{{GV2}}" is the second googlevideo host
}

// Ask is one request, sent as raw bytes to both proxies.
type Ask struct {
	Name   string `json:"name"`
	Raw    string `json:"raw"`              // {{HOST}} {{PORT}} {{T<n>}} are filled per side
	Head   bool   `json:"head,omitempty"`   // a HEAD: no body follows the answer head
	Kind   string `json:"kind,omitempty"`   // a JSON view kind: Go's encoded size must be within its cap
	Expect string `json:"expect,omitempty"` // the divergence id this request must show, or ""
}

// Step is one scenario step.
type Step struct {
	Op      string  `json:"op"` // "up" | "gv" | "ask" | "advance"
	Path    string  `json:"path,omitempty"`
	Answer  *Answer `json:"answer,omitempty"`
	Seconds float64 `json:"seconds,omitempty"`
	Ask     *Ask    `json:"ask,omitempty"`
}

// Scenario runs on one fresh Python server and one fresh Go server.
type Scenario struct {
	ID    string   `json:"id"`
	Allow []string `json:"allow,omitempty"`
	Steps []Step   `json:"steps"`
}

// Corpus is everything one seed runs.
type Corpus struct {
	Seed      uint64     `json:"seed"`
	Scenarios []Scenario `json:"scenarios"`
}

const marker = "SECRETMARKER" // request bytes that must never come back

const (
	gvHost1 = "rr1---sn-difftest.googlevideo.com"
	gvHost2 = "rr2---sn-difftest.googlevideo.com"
	// The upstream stream token of every HLS trailer.
	streamTok  = "difftestStreamTok0123"
	streamRoot = "/api/v1/trailer/stream/" + streamTok + "/"
	masterPath = streamRoot + "manifest.m3u8"
	// AllowHost is the extra Host both proxies accept (--allow-host).
	AllowHost = "tv.test:8790"
	// Expiry far after the fake epoch (2030-01-01T00:00:00Z): every token lives LIFETIME.
	farExpiry  = "2030-01-01T06:00:00Z"
	soonExpiry = "2030-01-01T00:05:00Z"
)

// fixtures reads fixture files below root (the Go module directory).
type fixtures struct {
	root string
	err  error
}

func (f *fixtures) raw(rel string) []byte {
	b, err := os.ReadFile(filepath.Join(f.root, rel))
	if err != nil && f.err == nil {
		f.err = fmt.Errorf("fixture %s: %w", rel, err)
	}
	return b
}

// view is a views fixture with top-level fields replaced.
func (f *fixtures) view(rel string, set map[string]any) []byte {
	b := f.raw(filepath.Join("internal/views/testdata", rel))
	if len(set) == 0 {
		return b
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		if f.err == nil {
			f.err = fmt.Errorf("fixture %s: %w", rel, err)
		}
		return b
	}
	for k, x := range set {
		v[k] = x
	}
	out, _ := json.Marshal(v)
	return out
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

func ok(body []byte) *Answer { return &Answer{Status: 200, Body: body} }

// good is the default HolyArrs: path -> answer, as the catalog oracle's GOOD table.
func (f *fixtures) good() map[string]*Answer {
	g := map[string]*Answer{
		"/api/v1/explore/head?type=all&region=US":               ok(f.view("home/head.json", map[string]any{"type": "all"})),
		"/api/v1/explore/strip?type=all":                        ok(f.view("home/strip.json", nil)),
		"/api/v1/explore/service-top?type=all&region=US":        ok(f.view("home/service-top.json", nil)),
		"/api/v1/discover?row=trending":                         ok(v1Body(1, 2)),
		"/api/v1/discover?row=popular":                          ok(v1Body(2, 3)),
		"/api/v1/explore/browse/category?type=movies&id=action": ok(catBody("Action")),
		"/api/v1/explore/genre?type=shows&genre=18":             ok(f.view("browse/genre.json", nil)),
		"/api/v1/explore/browse?type=movies":                    ok(f.view("browse/index.json", nil)),
		"/api/v1/explore/browse/section?type=movies&section=moods": ok(f.view("browse/section.json",
			map[string]any{"section": "moods"})),
		"/api/v1/explore/browse/section?type=movies&section=genres":    ok(f.view("browse/section.json", nil)),
		"/api/v1/explore/new?type=all&page=0":                          ok(f.view("new/page0.json", nil)),
		"/api/v1/explore/new?type=all&page=1":                          ok(f.view("new/page1.json", nil)),
		"/api/v1/downloads/view?limit=100&outside_limit=1":             ok(f.view("downloads/view_mixed.json", nil)),
		"/api/v1/titles?brief=1":                                       ok(f.view("downloads/titles_mixed.json", nil)),
		"/api/v1/downloads/clients":                                    ok(f.view("downloads/clients.json", nil)),
		"/api/v1/titles/lookup?term=ab":                                ok(lookup("movies", "Ab", "Abc")),
		"/api/v1/shows/lookup?term=ab":                                 ok(lookup("shows", "Ab Show")),
		"/api/v1/people/search?q=tom":                                  ok(people),
		"/api/v1/people/shelves/library":                               ok(people),
		"/api/v1/metadata/movie/501?region=US":                         ok(f.view("title/movie.json", nil)),
		"/api/v1/extras/movie/501":                                     ok(f.view("title/extras.json", nil)),
		"/api/v1/metadata/movie/501/more-from":                         ok(f.view("title/more_from.json", nil)),
		"/api/v1/metadata/movie/501/reviews":                           ok(f.view("title/reviews.json", nil)),
		"/api/v1/people/1?role=actor&sort=popular&page_size=24&page=1": ok(f.view("title/people.json", nil)),
		"/api/v1/titles/71":                                            ok(f.view("title/library_movie.json", nil)),
		"/api/v1/metadata/show/601?region=US":                          ok(f.view("title/show.json", nil)),
		"/api/v1/extras/show/601":                                      ok(f.view("title/extras.json", nil)),
		"/api/v1/metadata/show/601/more-from":                          ok(f.view("title/more_from.json", nil)),
		"/api/v1/metadata/show/601/reviews":                            ok(f.view("title/reviews.json", nil)),
		"/api/v1/titles/72":                                            ok(f.view("title/library_show.json", nil)),
		"/api/v1/metadata/show/601/seasons/1":                          ok(f.view("title/season.json", nil)),
		"/api/v1/titles/72/episodes?season=1&files=1":                  ok(f.view("title/episodes.json", nil)),
		"/api/v1/artwork/tmdb/w342/poster1.jpg":                        {Status: 200, Body: []byte("\xff\xd8\xffJPEGDATA"), Type: "image/jpeg"},
		"/api/v1/artwork/cache-file.v2.png":                            {Status: 200, Body: []byte("\x89PNG\r\n\x1a\nPNGDATA"), Type: "image/png"},
		"/api/v1/trailer/movie/603":                                    ok(mp4Trailer("m603", true)),
		"/api/v1/trailer/show/7":                                       ok(hlsTrailer("s7", true)),
		masterPath:                                                     {Status: 200, Body: f.raw("internal/media/source/testdata/master-dubbed.m3u8"), Type: "application/vnd.apple.mpegurl"},
	}
	for n := 0; n < 7; n++ {
		g[fmt.Sprintf("/api/v1/explore/tail?type=all&region=US&page=%d", n)] = ok(f.view("home/tail.json",
			map[string]any{"page": n}))
	}
	video := f.raw("internal/media/source/testdata/video.m3u8")
	audio := f.raw("internal/media/source/testdata/audio.m3u8")
	for n := 1; n <= 6; n++ {
		b := audio
		if n >= 5 {
			b = video
		}
		g[fmt.Sprintf("%sseg/%d", streamRoot, n)] = &Answer{Status: 200, Body: b, Type: "application/vnd.apple.mpegurl"}
	}
	return g
}

func v1Body(ids ...int) []byte {
	var items []any
	for _, i := range ids {
		items = append(items, map[string]any{"tmdb_id": fmt.Sprint(i), "kind": "movie", "name": fmt.Sprintf("Movie %d", i),
			"overview": "o", "backdrop": fmt.Sprintf("/api/v1/artwork/b%d.jpg", i)})
	}
	return mustJSON(map[string]any{"items": items})
}

func catBody(name string) []byte {
	return mustJSON(map[string]any{"name": name, "items": []any{
		map[string]any{"tmdb_id": "7", "kind": "movie", "name": "First", "overview": "one"},
		map[string]any{"tmdb_id": "8", "kind": "movie", "name": "Second", "year": 1999}}})
}

func lookup(key string, names ...string) []byte {
	items := []any{}
	for n, name := range names {
		items = append(items, map[string]any{"ids": map[string]any{"tmdb": 100 + n}, "name": name, "overview": "o", "year": 2001})
	}
	return mustJSON(map[string]any{key: items})
}

var people = mustJSON(map[string]any{"people": []any{
	map[string]any{"id": "31", "name": "Tom Hanks", "department": "Acting", "note": "3 titles"},
	map[string]any{"id": "32", "name": "Tom Other"}}})

// gvURL is a googlevideo URL whose variant v the fake googlevideo answers for.
func gvURL(host, v string) string {
	return "https://" + host + "/videoplayback?v=" + v + "&{{GV}}&ip=142.250.80.46"
}

func mp4Trailer(v string, audio bool) []byte {
	return mustJSON(map[string]any{"type": "mp4", "url": gvURL(gvHost1, v), "audio": audio, "expires_at": farExpiry,
		"width": 1280, "height": 720})
}

func hlsTrailer(v string, audio bool) []byte {
	return mustJSON(map[string]any{"type": "hls", "proxy_url": masterPath, "mp4_url": gvURL(gvHost1, v),
		"mp4_audio": audio, "expires_at": farExpiry, "width": 1280, "height": 720})
}

// Generate builds the corpus of one seed. root is the Go module directory (fixtures).
func Generate(seed uint64, root string) (Corpus, error) {
	f := &fixtures{root: root}
	g := &gen{f: f, rnd: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)), good: f.good()}
	c := Corpus{Seed: seed}
	for _, build := range []func() Scenario{
		g.guards, g.parserBoundary, g.views, g.tiers, g.upstreamErrors, g.unusable, g.unkept,
		g.searchLimits, g.titleLimits, g.artwork, g.previewV1, g.previewV2, g.mp4, g.mp4Failures,
		g.hls, g.hlsBadPlaylist, g.caps, g.latePublication,
	} {
		c.Scenarios = append(c.Scenarios, build())
	}
	if f.err != nil {
		return Corpus{}, f.err
	}
	if err := ValidateCorpus(c); err != nil {
		return Corpus{}, err
	}
	return c, nil
}

type gen struct {
	f    *fixtures
	rnd  *rand.Rand
	good map[string]*Answer
}

// base is a scenario with the default HolyArrs installed (sorted, so steps are deterministic).
func (g *gen) base(id string) Scenario {
	s := Scenario{ID: id, Allow: []string{AllowHost}}
	paths := make([]string, 0, len(g.good))
	for p := range g.good {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		a := *g.good[p]
		s.Steps = append(s.Steps, Step{Op: "up", Path: p, Answer: &a})
	}
	return s
}

func get(target string, extra ...string) string {
	s := "GET " + target + " HTTP/1.1\r\nHost: {{HOST}}\r\n"
	for _, h := range extra {
		s += h + "\r\n"
	}
	return s + "\r\n"
}

func (s *Scenario) ask(name, raw string) *Ask {
	a := &Ask{Name: name, Raw: raw}
	s.Steps = append(s.Steps, Step{Op: "ask", Ask: a})
	return a
}

func (s *Scenario) view(name, target, kind string) *Ask {
	a := s.ask(name, get(target))
	a.Kind = kind
	return a
}

func (s *Scenario) up(path string, a *Answer) {
	s.Steps = append(s.Steps, Step{Op: "up", Path: path, Answer: a})
}
func (s *Scenario) gv(v string, a *Answer) {
	s.Steps = append(s.Steps, Step{Op: "gv", Path: v, Answer: a})
}
func (s *Scenario) advance(sec float64) { s.Steps = append(s.Steps, Step{Op: "advance", Seconds: sec}) }

// shuffle permutes independent asks (no token reference, no state) deterministically.
func shuffle[T any](r *rand.Rand, xs []T) {
	r.Shuffle(len(xs), func(i, j int) { xs[i], xs[j] = xs[j], xs[i] })
}

func (g *gen) guards() Scenario {
	s := g.base("guards")
	type row struct{ name, raw, expect string }
	rows := []row{
		{"health", get("/healthz"), ""},
		{"health cors", get("/healthz", "Origin: null"), ""},
		{"health allow-host", "GET /healthz HTTP/1.1\r\nHost: " + AllowHost + "\r\n\r\n", ""},
		{"health localhost", "GET /healthz HTTP/1.1\r\nHost: localhost:{{PORT}}\r\n\r\n", ""},
		{"head 405", "HEAD /healthz HTTP/1.1\r\nHost: evil.test\r\n\r\n", ""},
		{"options 405", "OPTIONS /healthz HTTP/1.1\r\nHost: {{HOST}}\r\n\r\n", ""},
		{"post 405", "POST /healthz HTTP/1.1\r\nHost: {{HOST}}\r\nContent-Length: 0\r\n\r\n", ""},
		{"lowercase get 405", "get /healthz HTTP/1.1\r\nHost: {{HOST}}\r\n\r\n", ""},
		{"bad host", "GET /healthz HTTP/1.1\r\nHost: evil.test\r\n\r\n", ""},
		{"uppercase localhost", "GET /healthz HTTP/1.1\r\nHost: LOCALHOST:{{PORT}}\r\n\r\n", ""},
		{"bad host media query", "GET /tv/v1/media/x? HTTP/1.1\r\nHost: evil.test\r\n\r\n", ""},
		{"origin https", get("/healthz", "Origin: https://a"), ""},
		{"origin null twice", get("/healthz", "Origin: null", "Origin: null"), ""},
		{"preview query + chunked", get("/tv/v1/preview/movie:1?", "Transfer-Encoding: chunked") + "0\r\n\r\n", ""},
		{"nope + chunked", get("/nope", "Transfer-Encoding: chunked") + "0\r\n\r\n", "P11"},
		{"new no query", get("/tv/v2/new"), ""},
		{"new sub query", get("/tv/v2/new/x?a"), ""},
		{"content-length 0", get("/healthz", "Content-Length: 0"), ""},
		{"content-length 5", get("/healthz", "Content-Length: 5") + "hello", "P11"},
		{"double slash", get("//healthz"), ""},
		{"trailing slash", get("/healthz/"), ""},
		{"dot segment", get("/tv/v2/title/movie:1/../x"), ""},
		{"query on health", get("/healthz?x=1"), ""},
		{"absolute form", "GET http://{{HOST}}/healthz HTTP/1.1\r\nHost: {{HOST}}\r\n\r\n", "P4"},
		{"unknown path", get("/tv/v9/none"), ""},
		{"preview bad shape", get("/tv/v1/preview/clip:1"), ""},
		{"preview v2 cors", get("/tv/v2/preview/movie:0", "Origin: null"), ""},
		{"search no-store refusal", get("/tv/v2/search?type=movies&q=ab&x=1"), ""},
		{"downloads cors", get("/tv/v2/downloads?type=bad", "Origin: null"), ""},
		{"media unknown token", get("/tv/v1/media/AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"), ""},
		{"hls unknown token", get("/tv/v1/hls/AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA/m.m3u8"), ""},
		{"connect 405", "CONNECT {{HOST}} HTTP/1.1\r\nHost: {{HOST}}\r\n\r\n", ""},
	}
	shuffle(g.rnd, rows)
	for _, r := range rows {
		s.ask(r.name, r.raw).Expect = r.expect
	}
	return s
}

func (g *gen) parserBoundary() Scenario {
	s := g.base("parser")
	type row struct{ name, raw, expect string }
	long := strings.Repeat("a", 70000) + marker
	rows := []row{
		{"tab in request line", "GET\t/healthz" + marker + " HTTP/1.1\r\nHost: {{HOST}}\r\n\r\n", "P1"},
		{"bad path escape", get("/heal%zz" + marker), "P1"},
		{"bad header name", get("/healthz", "Bad Header"+marker+": x"), "P1"},
		{"bad header value", get("/healthz", "X-A: a\x01"+marker), "P1"},
		{"oversized header", get("/healthz", "X-Long: "+long), "P1"},
		{"http/0.9", "GET /healthz\r\n\r\n", "P1"},
		{"http/2.0", "GET /healthz HTTP/2.0\r\nHost: {{HOST}}\r\n\r\n", "P1"},
		{"no host", "GET /healthz HTTP/1.1\r\n\r\n", "P2"},
		{"two hosts", get("/healthz", "Host: {{HOST}}"), "P2"},
		{"te gzip", get("/healthz", "Transfer-Encoding: gzip"+marker), "P3"},
		{"te identity", get("/healthz", "Transfer-Encoding: identity"), "P3"},
		{"expect foo", get("/healthz", "Expect: x-"+marker), "P3"},
		{"duplicate cl 0", get("/healthz", "Content-Length: 0", "Content-Length: 0"), "P5"},
		{"te on http/1.0", "GET /healthz HTTP/1.0\r\nHost: {{HOST}}\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n", "P6"},
		{"host trailing space", "GET /healthz HTTP/1.1\r\nHost: {{HOST}} \r\n\r\n", "P7"},
		{"origin trailing space", get("/healthz", "Origin: null "), "P7"},
		{"http/1.0 plain", "GET /healthz HTTP/1.0\r\nHost: {{HOST}}\r\n\r\n", ""},
		{"host obs-fold junk", "GET /healthz HTTP/1.1\r\nHost: evil\r\n {{HOST}}\r\n\r\n", "P9"},
		{"host obs-fold empty", "GET /healthz HTTP/1.1\r\nHost:\r\n {{HOST}}\r\n\r\n", ""},
		{"obs-fold elsewhere", get("/healthz", "X-A: a\r\n "+marker), ""},
		{"http/1.2", "GET /healthz HTTP/1.2\r\nHost: {{HOST}}\r\n\r\n", ""},
		{"bad escape in query", get("/tv/v2/search?type=movies&q=%zz" + marker), ""},
	}
	shuffle(g.rnd, rows)
	for _, r := range rows {
		s.ask(r.name, r.raw).Expect = r.expect
	}
	return s
}

// views asks every JSON view once, fresh.
func (g *gen) views() Scenario {
	s := g.base("views")
	type row struct{ name, target, kind string }
	rows := []row{
		{"home v2", "/tv/v2/home?type=all", "home"},
		{"home rows 1", "/tv/v2/home/rows?type=all&page=1", "page"},
		{"home rows 3", "/tv/v2/home/rows?type=all&page=3", "page"},
		{"home v1", "/tv/v1/home", "homev1"},
		{"browse cat", "/tv/v2/browse?type=movies&cat=action", "browse"},
		{"browse genre", "/tv/v2/browse?type=shows&genre=18", "browse"},
		{"browse index", "/tv/v2/browse?type=movies", "browse"},
		{"section moods", "/tv/v2/browse/section?type=movies&section=moods", "browse"},
		{"section genres", "/tv/v2/browse/section?type=movies&section=genres", "browse"},
		{"new", "/tv/v2/new?type=all", "new"},
		{"new rows", "/tv/v2/new/rows?type=all&page=1", "newpage"},
		{"downloads all", "/tv/v2/downloads?type=all", "downloads"},
		{"downloads movies", "/tv/v2/downloads?type=movies", "downloads"},
		{"search movies", "/tv/v2/search?type=movies&q=ab", "search"},
		{"search shows", "/tv/v2/search?type=shows&q=ab", "search"},
		{"search people", "/tv/v2/search?type=people&q=tom", "search"},
		{"search shelf", "/tv/v2/search?type=people", "search"},
		{"search bad term", "/tv/v2/search?type=movies&q=%FF%FE", "search"},
		{"title movie", "/tv/v2/title/movie:501", "title"},
		{"title show", "/tv/v2/title/show:601", "title"},
		{"season", "/tv/v2/title/show:601/season/1", "season"},
		{"title encoded colon", "/tv/v2/title/movie%3A501", "title"},
	}
	shuffle(g.rnd, rows)
	for _, r := range rows {
		s.view(r.name, r.target, r.kind)
	}
	// Repeated: the second answer of each comes from the cache.
	for _, r := range rows[:4] {
		s.view(r.name+" again", r.target, r.kind)
	}
	s.view("cors view", "/tv/v2/home?type=all", "home").Raw = get("/tv/v2/home?type=all", "Origin: null")
	return s
}

// tiers: fresh, stale and expired copies, and an auth failure that must evict.
func (g *gen) tiers() Scenario {
	s := g.base("tiers")
	targets := [][3]string{
		{"home v1", "/tv/v1/home", "homev1"},
		{"browse", "/tv/v2/browse?type=movies&cat=action", "browse"},
		{"title", "/tv/v2/title/movie:501", "title"},
		{"downloads", "/tv/v2/downloads?type=all", "downloads"},
		{"search", "/tv/v2/search?type=movies&q=ab", "search"},
	}
	for _, t := range targets {
		s.view(t[0]+" fresh", t[1], t[2])
	}
	// Every upstream answer now fails.
	fail := 500 + g.rnd.IntN(4) // 500..503
	for _, p := range sortedKeys(g.good) {
		s.up(p, &Answer{Status: fail})
	}
	s.advance(1)
	for _, t := range targets {
		s.view(t[0]+" still fresh", t[1], t[2])
	}
	s.advance(130) // past every 120 s fresh window, inside every stale one
	for _, t := range targets {
		s.view(t[0]+" stale", t[1], t[2])
	}
	s.advance(3700) // past search's 1 h stale window and downloads' 120 s
	for _, t := range targets {
		s.view(t[0]+" stale 1h", t[1], t[2])
	}
	s.advance(25 * 3600) // past every stale window
	for _, t := range targets {
		s.view(t[0]+" expired", t[1], t[2])
	}
	// Good again, then auth refusals evict the copy at once.
	for _, p := range sortedKeys(g.good) {
		a := *g.good[p]
		s.up(p, &a)
	}
	for _, t := range targets {
		s.view(t[0]+" refreshed", t[1], t[2])
	}
	s.advance(130)
	for _, p := range sortedKeys(g.good) {
		s.up(p, &Answer{Status: 401})
	}
	for _, t := range targets {
		s.view(t[0]+" auth", t[1], t[2])
	}
	return s
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// upstreamErrors: each upstream status on a view that has no copy yet.
func (g *gen) upstreamErrors() Scenario {
	s := g.base("upstream-errors")
	statuses := []int{400, 401, 403, 404, 409, 429, 500, 502}
	shuffle(g.rnd, statuses)
	targets := []struct{ name, target, kind string }{
		{"home v2", "/tv/v2/home?type=all", "home"},
		{"browse", "/tv/v2/browse?type=movies&cat=action", "browse"},
		{"section", "/tv/v2/browse/section?type=movies&section=moods", "browse"},
		{"new", "/tv/v2/new?type=all", "new"},
		{"title", "/tv/v2/title/movie:501", "title"},
		{"season", "/tv/v2/title/show:601/season/1", "season"},
		{"search", "/tv/v2/search?type=movies&q=ab", "search"},
		{"home v1", "/tv/v1/home", "homev1"},
		{"downloads", "/tv/v2/downloads?type=all", "downloads"},
	}
	parts := map[string][]string{
		"home v2":   {"/api/v1/explore/head?type=all&region=US"},
		"browse":    {"/api/v1/explore/browse/category?type=movies&id=action"},
		"section":   {"/api/v1/explore/browse/section?type=movies&section=moods"},
		"new":       {"/api/v1/explore/new?type=all&page=0"},
		"title":     {"/api/v1/metadata/movie/501?region=US"},
		"season":    {"/api/v1/metadata/show/601/seasons/1"},
		"search":    {"/api/v1/titles/lookup?term=ab"},
		"home v1":   {"/api/v1/discover?row=trending", "/api/v1/discover?row=popular"},
		"downloads": {"/api/v1/downloads/view?limit=100&outside_limit=1"},
	}
	for i, st := range statuses {
		for _, t := range targets {
			for _, p := range parts[t.name] {
				s.up(p, &Answer{Status: st})
			}
			s.view(fmt.Sprintf("%s %d", t.name, st), t.target, t.kind)
		}
		// A new server state for the next status would need a new scenario; instead move the
		// clock past every stale window so no copy from this round answers the next.
		_ = i
		s.advance(26 * 3600)
	}
	return s
}

// unusable bodies and size caps of the upstream answer.
func (g *gen) unusable() Scenario {
	s := g.base("unusable")
	bodies := [][]byte{[]byte("nope"), []byte("{}"), []byte("[]"), []byte("null"),
		append(append([]byte{}, g.good["/api/v1/explore/browse/category?type=movies&id=action"].Body...), " {}"...)}
	for i, b := range bodies {
		s.up("/api/v1/explore/browse/category?type=movies&id=action", &Answer{Status: 200, Body: b})
		s.view(fmt.Sprintf("browse unusable %d", i), "/tv/v2/browse?type=movies&cat=action", "browse")
		s.up("/api/v1/discover?row=trending", &Answer{Status: 200, Body: b})
		s.up("/api/v1/discover?row=popular", &Answer{Status: 200, Body: b})
		s.view(fmt.Sprintf("home v1 unusable %d", i), "/tv/v1/home", "homev1")
		s.advance(26 * 3600)
	}
	// Over the 2 MiB JSON cap by one byte; exactly at it would be served.
	over := padJSON(2*1024*1024 + 1)
	s.up("/api/v1/titles/lookup?term=ab", &Answer{Status: 200, Body: over})
	s.view("search body over cap", "/tv/v2/search?type=movies&q=ab", "search")
	// Wrong Content-Type and a short body.
	s.up("/api/v1/explore/browse?type=movies", &Answer{Status: 200, Body: g.good["/api/v1/explore/browse?type=movies"].Body, CutAfter: 100})
	s.view("browse index cut", "/tv/v2/browse?type=movies", "browse")
	return s
}

// padJSON is a valid JSON object of exactly n bytes.
func padJSON(n int) []byte {
	head := []byte(`{"movies":[],"pad":"`)
	tail := []byte(`"}`)
	b := make([]byte, 0, n)
	b = append(b, head...)
	for len(b) < n-len(tail) {
		b = append(b, 'x')
	}
	return append(b, tail...)
}

// unkept: Building / Pending answers and Absent (gone upstream).
func (g *gen) unkept() Scenario {
	s := g.base("unkept")
	s.view("home fresh", "/tv/v2/home?type=all", "home")
	s.view("new fresh", "/tv/v2/new?type=all", "new")
	s.view("section fresh", "/tv/v2/browse/section?type=movies&section=moods", "browse")
	s.view("browse fresh", "/tv/v2/browse?type=movies&cat=action", "browse")
	s.advance(130)
	s.up("/api/v1/explore/head?type=all&region=US", ok(g.f.view("home/head.json", map[string]any{"type": "all", "building": true})))
	s.up("/api/v1/explore/new?type=all&page=0", ok(g.f.view("new/page0.json", map[string]any{"building": true})))
	s.up("/api/v1/explore/browse/section?type=movies&section=moods", ok(mustJSON(map[string]any{"building": true, "tiles": []any{}})))
	s.view("home building", "/tv/v2/home?type=all", "home")
	s.view("new building", "/tv/v2/new?type=all", "new")
	s.view("section building", "/tv/v2/browse/section?type=movies&section=moods", "browse")
	s.up("/api/v1/explore/new?type=all&page=0", ok(g.f.view("new/page0.json", map[string]any{"hero": []any{}})))
	s.view("new no hero", "/tv/v2/new?type=all", "new")
	// Absent: a 404 evicts the older copy, so no stale answer follows.
	s.up("/api/v1/explore/browse/category?type=movies&id=action", &Answer{Status: 404})
	s.view("browse absent", "/tv/v2/browse?type=movies&cat=action", "browse")
	s.up("/api/v1/explore/browse/category?type=movies&id=action", &Answer{Status: 500})
	s.view("browse after absent", "/tv/v2/browse?type=movies&cat=action", "browse")
	s.up("/api/v1/metadata/movie/501?region=US", &Answer{Status: 404})
	s.view("title absent", "/tv/v2/title/movie:501", "title")
	s.up("/api/v1/explore/genre?type=shows&genre=18", &Answer{Status: 400})
	s.view("genre absent 400", "/tv/v2/browse?type=shows&genre=18", "browse")
	return s
}

// searchLimits: the search bucket (6 at 1.5/s) refuses the seventh distinct fetch.
func (g *gen) searchLimits() Scenario {
	s := g.base("search-limits")
	terms := make([]string, 0, 9)
	for len(terms) < 9 {
		t := fmt.Sprintf("q%c%c", 'a'+rune(g.rnd.IntN(26)), 'a'+rune(g.rnd.IntN(26)))
		dup := false
		for _, x := range terms {
			dup = dup || x == t
		}
		if !dup {
			terms = append(terms, t)
		}
	}
	for i, t := range terms {
		s.up("/api/v1/titles/lookup?term="+t, ok(lookup("movies", "Name "+t)))
		s.view(fmt.Sprintf("search %d", i), "/tv/v2/search?type=movies&q="+t, "search")
	}
	s.view("search cached 0", "/tv/v2/search?type=movies&q="+terms[0], "search")
	s.up("/api/v1/titles/lookup?term=zz", &Answer{Status: 429})
	s.advance(2)
	s.view("search upstream 429", "/tv/v2/search?type=movies&q=zz", "search")
	s.advance(10)
	s.view("search refilled", "/tv/v2/search?type=movies&q="+terms[len(terms)-1], "search")
	return s
}

// titleLimits: 24 tokens, 6 parts a page: the fifth new title is refused.
func (g *gen) titleLimits() Scenario {
	s := g.base("title-limits")
	ids := []int{}
	for len(ids) < 5 {
		n := 700 + g.rnd.IntN(200)
		dup := false
		for _, x := range ids {
			dup = dup || x == n
		}
		if !dup {
			ids = append(ids, n)
		}
	}
	for _, id := range ids {
		s.up(fmt.Sprintf("/api/v1/metadata/movie/%d?region=US", id), ok(g.f.view("title/movie.json",
			map[string]any{"tmdb_id": fmt.Sprint(id)})))
		for _, p := range []string{"/more-from", "/reviews"} {
			s.up(fmt.Sprintf("/api/v1/metadata/movie/%d%s", id, p), g.good["/api/v1/metadata/movie/501"+p])
		}
		s.up(fmt.Sprintf("/api/v1/extras/movie/%d", id), g.good["/api/v1/extras/movie/501"])
	}
	for i, id := range ids {
		s.view(fmt.Sprintf("title %d", i), fmt.Sprintf("/tv/v2/title/movie:%d", id), "title")
	}
	s.view("title cached", fmt.Sprintf("/tv/v2/title/movie:%d", ids[0]), "title")
	s.advance(1) // 6 tokens back: exactly one title page
	s.view("title after refill", fmt.Sprintf("/tv/v2/title/movie:%d", ids[4]), "title")
	return s
}

func (g *gen) artwork() Scenario {
	s := g.base("artwork")
	s.ask("tmdb ok", get("/img/t/w342/poster1.jpg"))
	s.ask("cache ok", get("/img/c/cache-file.v2.png"))
	s.ask("tmdb ok cors", get("/img/t/w342/poster1.jpg", "Origin: null"))
	s.up("/api/v1/artwork/tmdb/w500/gone.jpg", &Answer{Status: 404})
	s.ask("tmdb 404", get("/img/t/w500/gone.jpg"))
	s.up("/api/v1/artwork/tmdb/w500/down.jpg", &Answer{Status: 500 + g.rnd.IntN(4)})
	s.ask("tmdb 5xx", get("/img/t/w500/down.jpg"))
	s.up("/api/v1/artwork/tmdb/w500/auth.jpg", &Answer{Status: 401})
	s.ask("tmdb 401", get("/img/t/w500/auth.jpg"))
	s.up("/api/v1/artwork/tmdb/w500/html.jpg", &Answer{Status: 200, Body: []byte("<html>"), Type: "text/html"})
	s.ask("tmdb wrong type", get("/img/t/w500/html.jpg"))
	s.up("/api/v1/artwork/tmdb/w500/gz.jpg", &Answer{Status: 200, Body: []byte("x"), Type: "image/jpeg",
		Header: [][2]string{{"Content-Encoding", "gzip"}}})
	s.ask("tmdb encoded", get("/img/t/w500/gz.jpg"))
	s.up("/api/v1/artwork/tmdb/w500/param.jpg", &Answer{Status: 200, Body: []byte("RIFFxxxxWEBP"), Type: "image/webp; q=1"})
	s.ask("tmdb type params", get("/img/t/w500/param.jpg"))
	big := make([]byte, 5*1024*1024+1)
	s.up("/api/v1/artwork/tmdb/w500/big.jpg", &Answer{Status: 200, Body: big, Type: "image/jpeg"})
	s.ask("tmdb over cap", get("/img/t/w500/big.jpg"))
	s.ask("bad size", get("/img/t/w999/poster1.jpg"))
	s.ask("bad cache name", get("/img/c/x.gif"))
	return s
}

func (g *gen) previewV1() Scenario {
	s := g.base("preview-v1")
	s.ask("v1 ok", get("/tv/v1/preview/movie:603"))
	s.ask("v1 again reuses", get("/tv/v1/preview/movie%3A603", "Origin: null"))
	s.ask("v1 hls trailer has mp4", get("/tv/v1/preview/show:7"))
	cases := []struct {
		name string
		a    *Answer
	}{
		{"403", &Answer{Status: 403}}, {"404", &Answer{Status: 404}}, {"409", &Answer{Status: 409}},
		{"500", &Answer{Status: 500}}, {"429", &Answer{Status: 429}},
		{"bad json", ok([]byte("nope"))},
		{"no url", ok(mustJSON(map[string]any{"type": "mp4", "expires_at": farExpiry}))},
		{"soon", ok(mustJSON(map[string]any{"type": "mp4", "url": gvURL(gvHost1, "x"), "expires_at": soonExpiry}))},
		{"bad host", ok(mustJSON(map[string]any{"type": "mp4", "url": "https://evil.test/v", "expires_at": farExpiry}))},
		{"hls only", ok(mustJSON(map[string]any{"type": "hls", "proxy_url": masterPath, "expires_at": farExpiry}))},
		{"bad audio", ok(mustJSON(map[string]any{"type": "mp4", "url": gvURL(gvHost1, "x"), "audio": "yes", "expires_at": farExpiry}))},
		{"over cap", ok(padJSON(64*1024 + 1))},
	}
	shuffle(g.rnd, cases)
	for i, c := range cases {
		path := fmt.Sprintf("/api/v1/trailer/movie/%d", 900+i)
		s.up(path, c.a)
		s.ask("v1 "+c.name, get(fmt.Sprintf("/tv/v1/preview/movie:%d", 900+i)))
	}
	return s
}

func (g *gen) previewV2() Scenario {
	s := g.base("preview-v2")
	s.ask("v2 mp4", get("/tv/v2/preview/movie:603"))
	s.ask("v2 hls", get("/tv/v2/preview/show:7"))
	s.ask("v2 hls again", get("/tv/v2/preview/show:7", "Origin: null"))
	narrow := mustJSON(map[string]any{"type": "mp4", "url": gvURL(gvHost1, "n"), "expires_at": farExpiry, "width": 720, "height": 1280})
	cases := []struct {
		name string
		a    *Answer
		path string
		body *Answer
	}{
		{"403", &Answer{Status: 403}, "", nil}, {"500", &Answer{Status: 502}, "", nil},
		{"narrow", ok(narrow), "", nil},
		{"soon", ok(mustJSON(map[string]any{"type": "hls", "proxy_url": masterPath, "expires_at": soonExpiry})), "", nil},
		{"hls master 404, mp4 kept", ok(mustJSON(map[string]any{"type": "hls", "proxy_url": streamRoot2(1), "mp4_url": gvURL(gvHost1, "y"),
			"expires_at": farExpiry})), "m404", &Answer{Status: 404}},
		{"hls master unusable, no mp4", ok(mustJSON(map[string]any{"type": "hls", "proxy_url": streamRoot2(2), "expires_at": farExpiry})),
			"bad", &Answer{Status: 200, Body: []byte("#EXTM3U\n"), Type: "application/vnd.apple.mpegurl"}},
		{"hls master wrong type", ok(mustJSON(map[string]any{"type": "hls", "proxy_url": streamRoot2(3), "mp4_url": gvURL(gvHost1, "z"),
			"expires_at": farExpiry})), "type", &Answer{Status: 200, Body: g.good[masterPath].Body, Type: "text/plain"}},
		{"bad proxy url", ok(mustJSON(map[string]any{"type": "hls", "proxy_url": "/api/v1/other", "expires_at": farExpiry})), "", nil},
	}
	shuffle(g.rnd, cases)
	for i, c := range cases {
		path := fmt.Sprintf("/api/v1/trailer/show/%d", 800+i)
		s.up(path, c.a)
		if c.body != nil {
			var v map[string]any
			_ = json.Unmarshal(c.a.Body, &v)
			s.up(v["proxy_url"].(string), c.body)
		}
		s.ask("v2 "+c.name, get(fmt.Sprintf("/tv/v2/preview/show:%d", 800+i)))
	}
	return s
}

func streamRoot2(n int) string {
	return fmt.Sprintf("/api/v1/trailer/stream/difftestOther%d/manifest.m3u8", n)
}

// mediaBytes is n deterministic bytes.
func (g *gen) mediaBytes(n int, lead string) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(g.rnd.Uint32())
	}
	copy(b, lead)
	return b
}

func (g *gen) mp4() Scenario {
	s := g.base("mp4")
	size := 150000 + g.rnd.IntN(50000)
	body := g.mediaBytes(size, "\x00\x00\x00\x18ftypmp42")
	s.gv("m603", &Answer{Status: 200, Body: body, Type: "video/mp4", Ranges: true, Header: [][2]string{{"Accept-Ranges", "bytes"}}})
	s.ask("preview", get("/tv/v1/preview/movie:603"))
	s.ask("mp4 known", get("/tv/v1/media/{{T0}}"))
	a, b := g.rnd.IntN(1000), 1000+g.rnd.IntN(5000)
	s.ask("mp4 range", get("/tv/v1/media/{{T0}}", fmt.Sprintf("Range: bytes=%d-%d", a, b)))
	s.ask("mp4 open range", get("/tv/v1/media/{{T0}}", fmt.Sprintf("Range: bytes=%d-", size-100)))
	s.ask("mp4 bad range", get("/tv/v1/media/{{T0}}", "Range: bytes=9-1"))
	s.ask("mp4 two ranges", get("/tv/v1/media/{{T0}}", "Range: bytes=0-1", "Range: bytes=2-3"))
	s.ask("mp4 query", get("/tv/v1/media/{{T0}}?x"))
	s.ask("mp4 head", "HEAD /tv/v1/media/{{T0}} HTTP/1.1\r\nHost: {{HOST}}\r\n\r\n").Head = true
	// Chunked upstream: the TV gets a close-delimited answer.
	s.gv("m603", &Answer{Status: 200, Body: body[:20000], Type: "video/mp4", Chunked: true})
	s.ask("mp4 close-delimited", get("/tv/v1/media/{{T0}}")).Expect = "P12"
	// A redirect to another googlevideo host is followed.
	s.gv("m603", &Answer{Status: 302, Location: "{{GV2}}"})
	s.gv("m603r", &Answer{Status: 200, Body: body[:3000], Type: "video/mp4"})
	s.ask("mp4 redirect", get("/tv/v1/media/{{T0}}"))
	return s
}

func (g *gen) mp4Failures() Scenario {
	s := g.base("mp4-failures")
	s.ask("preview", get("/tv/v1/preview/movie:603"))
	fails := []struct {
		name string
		a    *Answer
	}{
		{"403", &Answer{Status: 403, Type: "text/html"}},
		{"html", &Answer{Status: 200, Body: []byte("<html>"), Type: "text/html"}},
		{"gzip", &Answer{Status: 200, Body: []byte("xx"), Type: "video/mp4", Header: [][2]string{{"Content-Encoding", "gzip"}}}},
		{"two types", &Answer{Status: 200, Body: []byte("xx"), Types: []string{"video/mp4", "video/mp4"}}},
		{"redirect away", &Answer{Status: 302, Location: "https://evil.test/x"}},
		{"redirect empty", &Answer{Status: 302}},
	}
	shuffle(g.rnd, fails)
	for _, f := range fails {
		s.gv("m603", f.a)
		s.ask("mp4 "+f.name, get("/tv/v1/media/{{T0}}"))
	}
	// Cut short after whole chunks: the TV reads fewer bytes than Content-Length, then EOF.
	body := g.mediaBytes(200000, "\x00\x00\x00\x18ftypmp42")
	s.gv("m603", &Answer{Status: 200, Body: body, Type: "video/mp4", CutAfter: 140000})
	s.ask("mp4 cut", get("/tv/v1/media/{{T0}}")).Expect = "L1"
	// A new title revokes the old token.
	s.ask("preview other", get("/tv/v1/preview/show:7"))
	s.ask("mp4 revoked", get("/tv/v1/media/{{T0}}"))
	return s
}

func (g *gen) hls() Scenario {
	s := g.base("hls")
	seg := g.mediaBytes(30000+g.rnd.IntN(10000), "G@")
	aud := g.mediaBytes(9000, "ID3\x04")
	s.up(streamRoot+"seg/60", &Answer{Status: 200, Body: seg, Type: "application/octet-stream"})
	s.up(streamRoot+"seg/84", &Answer{Status: 200, Body: aud, Type: "application/octet-stream"})
	s.up(streamRoot+"seg/61", &Answer{Status: 200, Body: seg[:5000], Type: "video/mp2t", Chunked: true})
	s.up(streamRoot+"seg/62", &Answer{Status: 302, Location: "/elsewhere"})
	s.up(streamRoot+"seg/63", &Answer{Status: 200, Body: []byte("not media at all"), Type: "application/octet-stream"})
	s.up(streamRoot+"seg/64", &Answer{Status: 200, Body: seg, Type: "application/octet-stream", Ranges: true})
	s.ask("v2 hls", get("/tv/v2/preview/show:7"))
	s.ask("master", get("/tv/v1/hls/{{T0}}/m.m3u8"))
	s.ask("segment before playlist", get("/tv/v1/hls/{{T0}}/v/0"))
	s.ask("video playlist", get("/tv/v1/hls/{{T0}}/v.m3u8"))
	s.ask("audio playlist", get("/tv/v1/hls/{{T0}}/a.m3u8"))
	s.ask("video playlist again", get("/tv/v1/hls/{{T0}}/v.m3u8", "Origin: null"))
	s.ask("seg ts sniffed", get("/tv/v1/hls/{{T0}}/v/0"))
	s.ask("seg audio id3", get("/tv/v1/hls/{{T0}}/a/0"))
	s.ask("seg chunked typed", get("/tv/v1/hls/{{T0}}/v/1")).Expect = "P12"
	s.ask("seg redirect", get("/tv/v1/hls/{{T0}}/v/2"))
	s.ask("seg unsniffable", get("/tv/v1/hls/{{T0}}/v/3"))
	s.ask("seg range", get("/tv/v1/hls/{{T0}}/v/4", "Range: bytes=0-99"))
	s.ask("seg range later", get("/tv/v1/hls/{{T0}}/v/4", "Range: bytes=100-199"))
	s.ask("seg missing upstream", get("/tv/v1/hls/{{T0}}/v/5"))
	s.ask("seg past end", get("/tv/v1/hls/{{T0}}/v/9999"))
	s.ask("init absent", get("/tv/v1/hls/{{T0}}/v/i"))
	s.ask("bad name", get("/tv/v1/hls/{{T0}}/x.m3u8"))
	s.ask("hls query", get("/tv/v1/hls/{{T0}}/m.m3u8?x"))
	s.ask("mp4 of hls token", get("/tv/v1/media/{{T0}}", "Range: bytes=0-9"))
	return s
}

// hlsBadPlaylist: media playlists the relay's parser refuses after a good fetch (L3).
func (g *gen) hlsBadPlaylist() Scenario {
	s := g.base("hls-bad-playlist")
	bad := []byte("#EXTM3U\n#EXT-X-TARGETDURATION:8\n#EXTINF:4,\n60\n")
	for n := 1; n <= 6; n++ {
		s.up(fmt.Sprintf("%sseg/%d", streamRoot, n), &Answer{Status: 200, Body: bad, Type: "application/vnd.apple.mpegurl"})
	}
	s.ask("v2 hls", get("/tv/v2/preview/show:7"))
	s.ask("video playlist refused", get("/tv/v1/hls/{{T0}}/v.m3u8")).Expect = "L3"
	s.ask("segment without playlist", get("/tv/v1/hls/{{T0}}/v/0"))
	return s
}

// caps: big upstream answers that the views trim to their encoded-size caps; arrays keep order.
func (g *gen) caps() Scenario {
	s := g.base("caps")
	long := strings.Repeat("Lorem ipsum dolor sit amet ", 20)
	var items []any
	for i := 0; i < 60; i++ {
		items = append(items, map[string]any{"tmdb_id": fmt.Sprint(1000 + i), "kind": "movie", "name": fmt.Sprintf("Big %03d %s", i, long[:40]),
			"overview": long, "year": 2000 + i%20, "poster": fmt.Sprintf("https://image.tmdb.org/t/p/w342/p%d.jpg", i),
			"backdrop": fmt.Sprintf("https://image.tmdb.org/t/p/w1280/b%d.jpg", i)})
	}
	s.up("/api/v1/explore/browse/category?type=movies&id=action", ok(mustJSON(map[string]any{"name": "Big", "items": items})))
	s.view("browse big", "/tv/v2/browse?type=movies&cat=action", "browse")
	var lk []any
	for i := 0; i < 80; i++ {
		lk = append(lk, map[string]any{"ids": map[string]any{"tmdb": 2000 + i}, "name": fmt.Sprintf("Ab %03d %s", i, long[:50]),
			"overview": long, "year": 2001})
	}
	s.up("/api/v1/titles/lookup?term=ab", ok(mustJSON(map[string]any{"movies": lk})))
	s.view("search big", "/tv/v2/search?type=movies&q=ab", "search")
	// Many tail rows of full items.
	var rows []any
	for r := 0; r < 12; r++ {
		var its []any
		for i := 0; i < 24; i++ {
			its = append(its, map[string]any{"tmdb_id": fmt.Sprint(3000 + r*100 + i), "kind": "show", "name": fmt.Sprintf("Row %d item %d %s", r, i, long[:30]),
				"overview": long, "year": 2020, "poster": fmt.Sprintf("https://image.tmdb.org/t/p/w342/q%d_%d.jpg", r, i),
				"backdrop": fmt.Sprintf("https://image.tmdb.org/t/p/w1280/c%d_%d.jpg", r, i)})
		}
		rows = append(rows, map[string]any{"id": fmt.Sprintf("genre:g%d", r), "type": "genre", "title": fmt.Sprintf("Row %d", r),
			"title_layer": "fixed", "items": its})
	}
	for n := 0; n < 7; n++ {
		s.up(fmt.Sprintf("/api/v1/explore/tail?type=all&region=US&page=%d", n), ok(mustJSON(map[string]any{"type": "all", "page": n,
			"more": n < 6, "rows": rows})))
	}
	s.view("home big", "/tv/v2/home?type=all", "home")
	s.view("home rows big", "/tv/v2/home/rows?type=all&page=1", "page")
	s.view("home rows big 4", "/tv/v2/home/rows?type=all&page=4", "page")
	return s
}

// latePublication: the people shelf call outlives the 4 s search request and publishes its answer.
func (g *gen) latePublication() Scenario {
	s := g.base("late-publication")
	s.up("/api/v1/people/shelves/library", &Answer{Status: 200, Body: people, DelayMS: 4600})
	s.view("shelf slow", "/tv/v2/search?type=people", "search")
	s.view("shelf published", "/tv/v2/search?type=people", "search")
	return s
}

// ValidateCorpus refuses a corpus the harness must not run: empty, duplicate scenario or ask
// names, an ask without bytes, an unknown op, or an Expect that names no divergence form.
func ValidateCorpus(c Corpus) error {
	if len(c.Scenarios) == 0 {
		return errors.New("corpus: no scenario")
	}
	ids := map[string]bool{}
	asks := 0
	for _, s := range c.Scenarios {
		if s.ID == "" || ids[s.ID] {
			return fmt.Errorf("corpus: empty or duplicate scenario id %q", s.ID)
		}
		ids[s.ID] = true
		names := map[string]bool{}
		for i, st := range s.Steps {
			switch st.Op {
			case "up", "gv":
				if st.Path == "" || st.Answer == nil || st.Answer.Status < 100 || st.Answer.Status > 599 {
					return fmt.Errorf("corpus: %s step %d: bad upstream script", s.ID, i)
				}
			case "advance":
				if st.Seconds <= 0 {
					return fmt.Errorf("corpus: %s step %d: advance must move forward", s.ID, i)
				}
			case "ask":
				if st.Ask == nil || st.Ask.Name == "" || st.Ask.Raw == "" || names[st.Ask.Name] {
					return fmt.Errorf("corpus: %s step %d: empty or duplicate ask", s.ID, i)
				}
				names[st.Ask.Name] = true
				asks++
			default:
				return fmt.Errorf("corpus: %s step %d: unknown op %q", s.ID, i, st.Op)
			}
		}
	}
	if asks == 0 {
		return errors.New("corpus: no request")
	}
	return nil
}
