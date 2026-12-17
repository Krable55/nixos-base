package views

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// Everything that must never reach the TV: a library id, a release or file name, a folder, an external
// address, a YouTube key and credential-like text.
var ttlLeaks = []string{"SENTINEL", "987654321", "leak.test", "://", "hak_", "@", "api/v1", "Bearer", "secret=", "10.1.2.3"}

func ttlScan(t testing.TB, what string, data []byte) {
	t.Helper()
	for _, leak := range ttlLeaks {
		if strings.Contains(string(data), leak) {
			t.Errorf("%s: %q reached the public JSON: %.300s", what, leak, data)
		}
	}
}

// ttlPoisonRoutes is movie:501 and show:601 with every field the contract does not name filled with a sentinel.
func ttlPoisonRoutes(t testing.TB) map[string]any {
	t.Helper()
	routes := ttlRoutes(t)
	poison := func(m map[string]any, keys ...string) {
		for _, k := range keys {
			m[k] = "SENTINEL_" + k + " http://leak.test/" + k
		}
	}
	for _, c := range []struct{ path, name string }{{ttlMoviePath, "movie"}, {ttlShowPath, "show"}} {
		routes[c.path] = ttlObject(t, c.name, func(m map[string]any) {
			poison(m, "folder_path", "release_name", "url", "homepage", "imdb_id", "path", "api_key", "hak_token", "similar_note", "state_label")
			m["title_id"] = ttlNum("987654321")
			m["streaming"] = []any{map[string]any{"id": ttlNum("8"), "name": "SENTINELSERVICE"}}
			m["videos"] = ttlRaw(t, `[{"key":"SENTINELYTKEY","url":"https://www.youtube.com/watch?v=SENTINELYTKEY","name":"Trailer","type":"Trailer","official":true,"site":"YouTube","language":"en"}]`)
			m["trailer_key"] = "SENTINELYTKEY"
			m["ask"] = ttlRaw(t, `{"id":4,"state":"approved","state_label":"SENTINELASK","mine":true,"people":1,"user":"SENTINELUSER"}`)
			for _, p := range m["people"].([]any) {
				poison(p.(map[string]any), "email", "url", "known_for")
			}
		})
	}
	routes["/api/v1/titles/71"] = nil
	delete(routes, "/api/v1/titles/71")
	routes["/api/v1/titles/987654321"] = ttlObject(t, "library_movie", func(m map[string]any) {
		poison(m, "folder_path", "why_added", "release_name", "root_folder")
		m["tags"] = []any{"SENTINELTAG"}
		m["asks"] = ttlRaw(t, `[{"user":"SENTINELUSER","email":"a@leak.test"}]`)
		m["slots"] = ttlRaw(t, `[{"file":{"RelativePath":"SENTINELFILE.mkv","ReleaseName":"SENTINELRELEASE","Group":"SENTINELGROUP"}}]`)
	})
	routes["/api/v1/titles/987654321/episodes?season=1&files=1"] = ttlObject(t, "episodes", func(m map[string]any) { poison(m, "folder_path", "episode_order_note") })
	delete(routes, ttlFilesURL)
	routes[ttlSeasonURL] = ttlObject(t, "season", func(m map[string]any) {
		poison(m, "path", "url")
		for _, e := range m["episodes"].([]any) {
			poison(e.(map[string]any), "file", "folder_path", "release_name", "guest_url")
		}
	})
	return routes
}

func TestTitleAnswersCarryNothingTheContractDoesNotName(t *testing.T) {
	routes := ttlPoisonRoutes(t)
	// The page names Library title 987654321: serve its library and files under that id.
	for _, name := range []string{"movie", "show"} {
		path := map[string]string{"movie": ttlMoviePath, "show": ttlShowPath}[name]
		routes[path].(map[string]any)["title_id"] = ttlNum("987654321")
	}
	for _, c := range []struct{ kind, ident string }{{"movie", "501"}, {"show", "601"}} {
		_, body, err := TitlePage(c.kind, c.ident, ttlLabel(), ttlNewFake(routes).load)
		if err != nil {
			t.Fatal(err)
		}
		ttlScan(t, c.kind, body)
		if m := ttlBody(t, body); m["library"] == nil {
			t.Errorf("%s: the poisoned library part was not read at all", c.kind)
		}
	}
	_, body, err := SeasonPage("601", "1", ttlLabel(), ttlNewFake(routes).load)
	if err != nil {
		t.Fatal(err)
	}
	ttlScan(t, "season", body)
	if ttlAt(ttlBody(t, body), "episodes", 0, "state") == nil {
		t.Errorf("the poisoned files part was not read at all")
	}
}

// ttlPayloads are the texts the privacy filter must drop whole or clean, wherever a free text is read.
var ttlPayloads = []string{
	"http://leak.test/a", "see https://leak.test", "www.leak.test", "mail me@leak.test", "api/v1/leak", "Bearer SENTINELTOKEN", "secret=SENTINEL", "key: SENTINEL",
	"token = SENTINEL", "hak_SENTINELKEYabcdefgh", "server 10.1.2.3 here", "box.local", "localhost", "a.leak.test/x",
	"&lt;a href=&quot;http://leak.test&quot;&gt;x&lt;/a&gt;", "&amp;lt;b&amp;gt;http://leak.test&amp;lt;/b&amp;gt;", "<a href=\"x\">http://leak.test</a>",
	strings.Repeat("A1", 25), "SENTINEL9_" + strings.Repeat("z", 40),
}

// ttlTextFields set a payload into each free-text field the title and season builders read.
var ttlTextFields = []struct {
	name string
	set  func(m map[string]any, v string)
	in   string // the route the field is in
}{
	{"name", func(m map[string]any, v string) { m["name"] = "Name " + v }, "page"},
	{"overview", func(m map[string]any, v string) { m["overview"] = "About " + v }, "page"},
	{"genres", func(m map[string]any, v string) { m["genres"] = []any{v, "Drama"} }, "page"},
	{"tagline", func(m map[string]any, v string) { m["tagline"] = v }, "page"},
	{"rating", func(m map[string]any, v string) { m["rating"] = v }, "page"},
	{"status", func(m map[string]any, v string) { m["status"] = v }, "page"},
	{"studios", func(m map[string]any, v string) { m["studios"] = []any{v} }, "page"},
	{"video name", func(m map[string]any, v string) {
		m["videos"] = []any{map[string]any{"name": "N " + v, "type": "Trailer"}}
	}, "page"},
	{"video type", func(m map[string]any, v string) { m["videos"] = []any{map[string]any{"name": "N", "type": "T " + v}} }, "page"},
	{"person name", func(m map[string]any, v string) {
		m["people"] = []any{map[string]any{"name": "P " + v, "role": "actor", "id": "5"}}
	}, "page"},
	{"character", func(m map[string]any, v string) {
		m["people"] = []any{map[string]any{"name": "P", "role": "actor", "id": "5", "character": "C " + v}}
	}, "page"},
	{"similar name", func(m map[string]any, v string) {
		m["similar"] = []any{map[string]any{"tmdb_id": "9", "kind": "movie", "name": "S " + v}}
	}, "page"},
	{"similar overview", func(m map[string]any, v string) {
		m["similar"] = []any{map[string]any{"tmdb_id": "9", "kind": "movie", "name": "S", "overview": v, "genres": []any{v}}}
	}, "page"},
	{"fresh text", func(m map[string]any, v string) {
		m["similar"] = []any{map[string]any{"tmdb_id": "9", "kind": "movie", "name": "S", "fresh": map[string]any{"kind": "coming", "text": v}}}
	}, "page"},
	{"more from person", func(m map[string]any, v string) { m["person"] = "P " + v }, "more_from"},
	{"more from item", func(m map[string]any, v string) {
		m["items"] = []any{map[string]any{"tmdb_id": "9", "kind": "movie", "name": "I " + v}}
	}, "more_from"},
	{"review author", func(m map[string]any, v string) {
		m["reviews"] = []any{map[string]any{"author": "A " + v, "text": "fine"}}
	}, "reviews"},
	{"review text", func(m map[string]any, v string) {
		m["reviews"] = []any{map[string]any{"author": "A", "text": "fine " + v}}
	}, "reviews"},
	{"known name", func(m map[string]any, v string) {
		m["known_for"] = []any{map[string]any{"name": "K " + v, "ids": map[string]any{"tmdb": ttlNum("9")}}}
	}, "people"},
	{"known overview", func(m map[string]any, v string) {
		m["known_for"] = []any{map[string]any{"name": "K", "overview": v, "genres": []any{v}, "ids": map[string]any{"tmdb": ttlNum("9")}}}
	}, "people"},
	{"library rules", func(m map[string]any, v string) { m["pick_rules_name"] = "R " + v }, "library"},
	{"library network", func(m map[string]any, v string) {
		m["show"].(map[string]any)["network"] = "N " + v
		m["show"].(map[string]any)["status"] = "S " + v
	}, "library"},
	{"episode name", func(m map[string]any, v string) {
		m["episodes"].([]any)[0].(map[string]any)["name"] = "E " + v
		m["episodes"].([]any)[0].(map[string]any)["overview"] = "O " + v
	}, "season"},
	{"file origin", func(m map[string]any, v string) {
		m["episodes"].([]any)[0].(map[string]any)["slots"].([]any)[0].(map[string]any)["file"].(map[string]any)["Quality"] = map[string]any{"source": v}
	}, "files"},
}

func TestTitleFreeTextNeverCarriesPrivateTextOrMarkup(t *testing.T) {
	cases := 0
	for _, field := range ttlTextFields {
		for _, payload := range ttlPayloads {
			routes := ttlRoutes(t)
			switch field.in {
			case "page":
				routes[ttlShowPath] = ttlObject(t, "show", func(m map[string]any) { field.set(m, payload) })
				routes[ttlMoviePath] = ttlObject(t, "movie", func(m map[string]any) { field.set(m, payload) })
			case "more_from":
				routes["/api/v1/metadata/movie/501/more-from"] = ttlObject(t, "more_from", func(m map[string]any) { field.set(m, payload) })
			case "reviews":
				routes["/api/v1/metadata/movie/501/reviews"] = ttlObject(t, "reviews", func(m map[string]any) { field.set(m, payload) })
			case "people":
				routes["/api/v1/people/1?role=actor&sort=popular&page_size=24&page=1"] = ttlObject(t, "people", func(m map[string]any) { field.set(m, payload) })
			case "library":
				routes["/api/v1/titles/71"] = ttlObject(t, "library_movie", func(m map[string]any) {
					m["show"] = map[string]any{}
					field.set(m, payload)
				})
				routes["/api/v1/titles/72"] = ttlObject(t, "library_show", func(m map[string]any) { field.set(m, payload) })
			case "season":
				routes[ttlSeasonURL] = ttlObject(t, "season", func(m map[string]any) { field.set(m, payload) })
			case "files":
				routes[ttlFilesURL] = ttlObject(t, "episodes", func(m map[string]any) { field.set(m, payload) })
			}
			for _, call := range []func() ([]byte, error){
				func() ([]byte, error) {
					_, b, err := TitlePage("movie", "501", ttlLabel(), ttlNewFake(routes).load)
					return b, err
				},
				func() ([]byte, error) {
					_, b, err := TitlePage("show", "601", ttlLabel(), ttlNewFake(routes).load)
					return b, err
				},
				func() ([]byte, error) {
					_, b, err := SeasonPage("601", "1", ttlLabel(), ttlNewFake(routes).load)
					return b, err
				},
			} {
				body, err := call()
				if err != nil {
					continue // a usable page needs a usable name, which a payload may remove
				}
				cases++
				ttlScan(t, fmt.Sprintf("%s with %q", field.name, payload), body)
				for _, c := range []string{"<", ">", "&lt;", "&gt;", "&amp;", "&#"} {
					if strings.Contains(string(body), c) {
						t.Errorf("%s with %q: markup %q reached the public JSON: %.200s", field.name, payload, c, body)
					}
				}
			}
		}
	}
	if cases < 1000 {
		t.Errorf("only %d answered cases were scanned", cases)
	}
}

func TestTitleErrorsNeverEchoWhatWasAsked(t *testing.T) {
	label := ttlLabel()
	hole := func([]Spec) map[string]Part { return nil }
	var errs []error
	for _, ident := range []string{"SENTINEL", "987654321x", "http://leak.test", "12\n34", "0"} {
		_, _, e1 := TitlePage("movie", ident, label, hole)
		_, _, e2 := SeasonPage(ident, "1", label, hole)
		_, _, e3 := SeasonPage("601", ident, label, hole)
		_, _, e4 := TitlePage(ident, "501", label, hole)
		errs = append(errs, e1, e2, e3, e4)
	}
	f := ttlNewFake(ttlRoutes(t))
	f.missing[ttlMoviePath] = true
	_, _, e := TitlePage("movie", "501", label, f.load)
	errs = append(errs, e, ErrMissing, ErrUnavailable, ErrBadKind, ErrBadID, ErrBadSeason, ErrNoLabeler)
	for _, err := range errs {
		if err == nil {
			t.Errorf("a bad request was accepted")
			continue
		}
		for _, text := range []string{err.Error(), fmt.Sprintf("%v", err), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err), fmt.Sprintf("%q", err)} {
			ttlScan(t, "error", []byte(text))
			if strings.Contains(text, "501") || strings.Contains(text, "601") || strings.Contains(text, "12") {
				t.Errorf("error %q echoes what was asked", text)
			}
		}
		var wrapped interface{ Unwrap() error }
		if errors.As(err, &wrapped) {
			t.Errorf("error %v wraps another: its text could carry what was asked", err)
		}
	}
}

// There is no private trailer descriptor: the YouTube key is never read, so there is nothing to serialize or
// format. These checks are the proof: no type of the answer or of a parsed part has a field for one.
func TestTitleHasNoFieldThatCouldHoldAYouTubeKeyOrAFormattableSecret(t *testing.T) {
	var walk func(rt reflect.Type, path string, seen map[reflect.Type]bool)
	walk = func(rt reflect.Type, path string, seen map[reflect.Type]bool) {
		for rt.Kind() == reflect.Pointer || rt.Kind() == reflect.Slice || rt.Kind() == reflect.Map || rt.Kind() == reflect.Array {
			if rt.Kind() == reflect.Map {
				walk(rt.Key(), path+"[key]", seen)
			}
			rt = rt.Elem()
		}
		if seen[rt] {
			return
		}
		seen[rt] = true
		switch rt.Kind() {
		case reflect.Interface:
			t.Errorf("%s: an interface field can hold anything, a key included", path)
		case reflect.Struct:
			for i := 0; i < rt.NumField(); i++ {
				f := rt.Field(i)
				name := strings.ToLower(f.Name)
				if strings.Contains(name, "key") || strings.Contains(name, "youtube") || strings.Contains(name, "url") || strings.Contains(name, "token") {
					if f.Name != "KeepUpToDate" {
						t.Errorf("%s.%s: a field that could hold a key", path, f.Name)
					}
				}
				walk(f.Type, path+"."+f.Name, seen)
			}
			for _, m := range []string{"String", "Error", "GoString", "Format", "MarshalJSON", "MarshalText"} {
				if _, has := reflect.PointerTo(rt).MethodByName(m); has {
					t.Errorf("%s has a %s method: it could print or encode more than its fields", path, m)
				}
			}
		}
	}
	for name, rt := range map[string]reflect.Type{"TitleResponse": reflect.TypeOf(TitleResponse{}), "SeasonResponse": reflect.TypeOf(SeasonResponse{}),
		"titleMain": reflect.TypeOf(titleMain{}), "titleScores": reflect.TypeOf(titleScores{}), "titleMoreFrom": reflect.TypeOf(titleMoreFrom{}),
		"titleKnown": reflect.TypeOf(titleKnown{}), "titleReviews": reflect.TypeOf(titleReviews{}), "TitleLibrary": reflect.TypeOf(TitleLibrary{}),
		"seasonEpisodes": reflect.TypeOf(seasonEpisodes{}), "seasonFiles": reflect.TypeOf(seasonFiles{})} {
		walk(rt, name, map[reflect.Type]bool{})
	}
	if got := reflect.TypeOf(TitleTrailer{}).NumField(); got != 3 {
		t.Errorf("TitleTrailer has %d fields, want name, type and official", got)
	}
	// And the parsed page, printed every way Go can, holds no key even though the upstream body is full of them.
	page := ttlPage(t, "movie", "501", ttlPoisonRoutes(t)[ttlMoviePath])
	for _, text := range []string{fmt.Sprintf("%v", page), fmt.Sprintf("%+v", page), fmt.Sprintf("%#v", *page), fmt.Sprintf("%v", page.answer),
		string(ttlMustJSON(t, page.answer)), fmt.Sprintf("%q", fmt.Sprint(page.answer.Trailers)), fmt.Sprintf("%x", fmt.Sprint(page.answer.Trailers))} {
		for _, leak := range []string{"SENTINEL", "leak.test", "://", "youtube"} {
			if strings.Contains(text, leak) {
				t.Errorf("%q in %.200s", leak, text)
			}
		}
	}
}

func ttlMustJSON(t testing.TB, v any) []byte {
	t.Helper()
	return []byte(ttlJSON(t, v))
}
