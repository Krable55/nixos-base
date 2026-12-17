package views

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// fakeLoad serves parts by upstream path from JSON bodies; a path mapped to "" is not fetched.
type fakeLoad struct {
	bodies map[string]string
	asked  []string
	at     time.Time
}

func (f *fakeLoad) load(specs []Spec) map[string]Part {
	out := map[string]Part{}
	for _, s := range specs {
		f.asked = append(f.asked, s.Path)
		b, ok := f.bodies[s.Path]
		if !ok || b == "" {
			continue
		}
		raw, err := Decode([]byte(b))
		if err != nil {
			continue
		}
		v := s.Parse(raw)
		if v == nil {
			continue
		}
		out[s.Name] = Part{Fetched: f.at, Value: v}
	}
	return out
}

// opIDs is a deterministic op- issuer that records each scope it bound.
type opIDs struct{ scopes map[string]string }

func (o *opIDs) issue(id int64, scope string) string {
	h := fmt.Sprintf("op-%016x", id)
	if o.scopes == nil {
		o.scopes = map[string]string{}
	}
	o.scopes[h] = scope
	return h
}

const (
	movieLookup = "/api/v1/titles/lookup?term=tmdb:438631"
	showLookup  = "/api/v1/shows/lookup?term=tmdb:90228"
	foldersPath = "/api/v1/library-folders"
	rulesPath   = "/api/v1/pick-rules"
	defaultPath = "/api/v1/settings/title-defaults"
)

const foldersBody = `{"library_folders":[
 {"id":3,"path":"/data/media/video/tv","kind":"show","label":"TV Shows","health":"ok","health_reason":"","default_pick_rules_id":12,"free_space":99},
 {"id":1,"path":"/data/media/video/movies","kind":"movie","label":"Movies","health":"ok","default_pick_rules_id":11},
 {"id":5,"path":"/mnt/nas/anime","kind":"show","label":"/mnt/nas/anime","health":"missing","default_pick_rules_id":null},
 {"id":7,"path":"/x","kind":"movie","label":"Kids <films>","health":"ok","default_pick_rules_id":null}]}`

const rulesBody = `{"pick_rules":[
 {"id":12,"name":"Good everyday","kinds":["show"],"preset":true,"in_use":2},
 {"id":11,"name":"Movies 4K","kinds":["movie"],"preset":false,"in_use":1},
 {"id":14,"name":"token=abc123","kinds":[],"preset":false,"in_use":0},
 {"id":13,"name":"Anything","kinds":[],"preset":false,"in_use":0}]}`

const defaultsBody = `{"movie":{"library_folder_id":0,"pick_rules_id":0,"keep_up_to_date":true,"search_on_add":true},
 "show":{"library_folder_id":0,"pick_rules_id":0,"keep_up_to_date":true,"search_on_add":false}}`

func addLoad(lookupPath, lookup string) *fakeLoad {
	return &fakeLoad{at: time.Date(2026, 12, 5, 20, 15, 0, 0, time.UTC), bodies: map[string]string{
		lookupPath: lookup, foldersPath: foldersBody, rulesPath: rulesBody, defaultPath: defaultsBody}}
}

func panelJSON(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	return v
}

func TestRequestPanelShowAdd(t *testing.T) {
	l := addLoad(showLookup, `{"shows":[{"name":"X","ids":{"tmdb":"90228"},"never_add":false}],"source":"tmdb"}`)
	ops := &opIDs{}
	p, body, err := RequestPanelPage("show", "90228", allowAll, ops.issue, l.load)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"schema_version":2,"generated_at":"2026-12-05T20:15:00Z","id":"show:90228","status":"open","mode":"add","rows":[` +
		`{"id":"folder","choices":[{"value":"op-0000000000000003","label":"TV Shows"},{"value":"op-0000000000000005","label":"Library folder 2"}],"selected":"op-0000000000000003"},` +
		`{"id":"rules","choices":[{"value":"op-000000000000000c","label":"Good everyday"},{"value":"op-000000000000000d","label":"Anything"},{"value":"op-000000000000000e","label":"Pick rules 3"}],"selected":"op-000000000000000c"},` +
		`{"id":"seasons","choices":["all","future","latest","none"],"selected":"all"},` +
		`{"id":"new_seasons","choices":["all","none"],"selected":"all"},` +
		`{"id":"order","choices":["aired","daily","absolute"],"selected":"aired"},` +
		`{"id":"details","choices":["tmdb","tvmaze","tvdb"],"selected":"tmdb"}]}`
	if string(body) != want {
		t.Fatalf("body\n got %s\nwant %s", body, want)
	}
	if p.Mode != "add" || !p.NoStore() || !p.CORS() {
		t.Fatalf("panel %+v", p)
	}
	// op- values are bound to the title's kind and to the row.
	if ops.scopes["op-0000000000000003"] != "show/folder" || ops.scopes["op-000000000000000c"] != "show/rules" {
		t.Fatalf("scopes %v", ops.scopes)
	}
}

func TestRequestPanelMovieAddDefaults(t *testing.T) {
	cases := []struct {
		name, defaults, folder, rules string
	}{
		// No saved default: the first healthy folder; then that folder's default rules.
		{"built-in", defaultsBody, "op-0000000000000001", "op-000000000000000b"},
		// Saved defaults still offered win.
		{"saved", `{"movie":{"library_folder_id":7,"pick_rules_id":13},"show":{}}`, "op-0000000000000007",
			"op-000000000000000d"},
		// A saved folder or rules no longer offered falls back.
		{"stale saved", `{"movie":{"library_folder_id":3,"pick_rules_id":12},"show":{}}`, "op-0000000000000001",
			"op-000000000000000b"},
		// The saved folder has no default rules: the first offered.
		{"folder without rules", `{"movie":{"library_folder_id":7,"pick_rules_id":0},"show":{}}`, "op-0000000000000007",
			"op-000000000000000b"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := addLoad(movieLookup, `{"movies":[{"name":"X","ids":{"tmdb":"438631"},"never_add":false}]}`)
			l.bodies[defaultPath] = c.defaults
			p, body, err := RequestPanelPage("movie", "438631", allowAll, (&opIDs{}).issue, l.load)
			if err != nil {
				t.Fatal(err)
			}
			if len(p.Rows) != 2 || p.Rows[0].ID != "folder" || p.Rows[1].ID != "rules" {
				t.Fatalf("rows %s", body)
			}
			if p.Rows[0].Selected != c.folder || p.Rows[1].Selected != c.rules {
				t.Fatalf("selected %s / %s, want %s / %s", p.Rows[0].Selected, p.Rows[1].Selected, c.folder, c.rules)
			}
			// "Kids <films>" fails the label pattern: positional label.
			if !strings.Contains(string(body), `{"value":"op-0000000000000007","label":"Library folder 2"}`) {
				t.Fatalf("label: %s", body)
			}
		})
	}
}

// The first folder whose health is ok, else the first.
func TestRequestPanelFolderHealthFallback(t *testing.T) {
	l := addLoad(movieLookup, `{"movies":[{"ids":{"tmdb":"438631"}}]}`)
	l.bodies[foldersPath] = `{"library_folders":[{"id":4,"kind":"movie","label":"A","health":"missing"},` +
		`{"id":9,"kind":"movie","label":"B","health":"ok"}]}`
	p, _, err := RequestPanelPage("movie", "438631", allowAll, (&opIDs{}).issue, l.load)
	if err != nil || p.Rows[0].Selected != "op-0000000000000009" {
		t.Fatalf("%v %+v", err, p)
	}
	l.bodies[foldersPath] = `{"library_folders":[{"id":9,"kind":"movie","label":"B","health":"missing"},` +
		`{"id":4,"kind":"movie","label":"A","health":"full"}]}`
	p, _, err = RequestPanelPage("movie", "438631", allowAll, (&opIDs{}).issue, l.load)
	if err != nil || p.Rows[0].Selected != "op-0000000000000004" { // id order: 4 first
		t.Fatalf("%v %+v", err, p)
	}
}

func TestRequestPanelStatusAndMode(t *testing.T) {
	only := func(keys ...string) Allowed {
		return func(e string) bool {
			for _, k := range keys {
				if k == e {
					return true
				}
			}
			return false
		}
	}
	none := func(string) bool { return false }
	cases := []struct {
		name, kind, lookup string
		allowed            Allowed
		status, mode       string
		rows               string
	}{
		{"in library", "movie", `{"movies":[{"ids":{"tmdb":"438631"},"title_id":55}]}`, allowAll, "in_library", "none", `[]`},
		{"never add", "movie", `{"movies":[{"ids":{"tmdb":"438631"},"never_add":true}]}`, allowAll, "never_add", "none", `[]`},
		{"asked by me", "movie", `{"movies":[{"ids":{"tmdb":"438631"},"ask":{"id":3,"state":"open","mine":true}}]}`,
			allowAll, "asked", "none", `[]`},
		{"asked by another", "movie", `{"movies":[{"ids":{"tmdb":"438631"},"ask":{"id":3,"mine":false}}]}`,
			only("request.ask"), "open", "ask", `[]`},
		{"movie ask", "movie", `{"movies":[{"ids":{"tmdb":"438631"}}]}`, only("request.ask"), "open", "ask", `[]`},
		{"add probe of the other kind", "movie", `{"movies":[{"ids":{"tmdb":"438631"}}]}`,
			only("request.add_show", "request.ask"), "open", "ask", `[]`},
		{"show ask", "show", `{"shows":[{"ids":{"tmdb":"90228"}}]}`, only("request.ask"), "open", "ask",
			`[{"id":"ask_scope","choices":["all","future"],"selected":"all"}]`},
		{"nothing allowed", "show", `{"shows":[{"ids":{"tmdb":"90228"}}]}`, none, "open", "none", `[]`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path, tmdb := movieLookup, "438631"
			if c.kind == "show" {
				path, tmdb = showLookup, "90228"
			}
			l := addLoad(path, c.lookup)
			p, body, err := RequestPanelPage(c.kind, tmdb, c.allowed, (&opIDs{}).issue, l.load)
			if err != nil {
				t.Fatal(err)
			}
			if p.Status != c.status || p.Mode != c.mode {
				t.Fatalf("status %s mode %s, want %s %s", p.Status, p.Mode, c.status, c.mode)
			}
			if !strings.HasSuffix(string(body), `"rows":`+c.rows+`}`) {
				t.Fatalf("body %s, want rows %s", body, c.rows)
			}
			if c.mode != "add" {
				for _, asked := range l.asked {
					if asked != path {
						t.Fatalf("%s fetched outside add mode", asked)
					}
				}
			}
		})
	}
}

func TestRequestPanelErrors(t *testing.T) {
	// The lookup has no entry with this TMDB id: no such title.
	l := addLoad(movieLookup, `{"movies":[{"ids":{"tmdb":"1"}}]}`)
	if _, _, err := RequestPanelPage("movie", "438631", allowAll, (&opIDs{}).issue, l.load); !errors.Is(err, ErrMissing) {
		t.Fatalf("no match: %v", err)
	}
	// No lookup answer, or an unusable one.
	for _, body := range []string{"", `{"shows":[]}`, `[]`} {
		l = addLoad(movieLookup, body)
		if _, _, err := RequestPanelPage("movie", "438631", allowAll, (&opIDs{}).issue, l.load); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("lookup %q: %v", body, err)
		}
	}
	// Add mode needs folders, rules and defaults.
	for _, p := range []string{foldersPath, rulesPath, defaultPath} {
		l = addLoad(movieLookup, `{"movies":[{"ids":{"tmdb":"438631"}}]}`)
		l.bodies[p] = ""
		if _, _, err := RequestPanelPage("movie", "438631", allowAll, (&opIDs{}).issue, l.load); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("without %s: %v", p, err)
		}
	}
	if _, _, err := RequestPanelPage("person", "1", allowAll, (&opIDs{}).issue, l.load); err == nil {
		t.Fatal("bad kind accepted")
	}
}

// With no folder (or no rules) of this kind there is no add panel; the panel falls to ask.
func TestRequestPanelNoFolderFallsToAsk(t *testing.T) {
	l := addLoad(movieLookup, `{"movies":[{"ids":{"tmdb":"438631"}}]}`)
	l.bodies[foldersPath] = `{"library_folders":[{"id":3,"kind":"show","label":"TV","health":"ok"}]}`
	p, _, err := RequestPanelPage("movie", "438631", allowAll, (&opIDs{}).issue, l.load)
	if err != nil || p.Mode != "ask" || len(p.Rows) != 0 {
		t.Fatalf("%v %+v", err, p)
	}
}

// At most 12 choices per row, in upstream id order; no path, health or free space ever.
func TestRequestPanelCapsAndPrivacy(t *testing.T) {
	var fs, rs []string
	for i := 30; i > 0; i-- {
		fs = append(fs, fmt.Sprintf(`{"id":%d,"path":"/srv/secret%d","kind":"movie","label":"F%d","health":"ok",`+
			`"health_reason":"disk 192.168.1.9 gone","free_space":123456789,"default_pick_rules_id":null}`, i, i, i))
		rs = append(rs, fmt.Sprintf(`{"id":%d,"name":"R%d","kinds":["movie"]}`, i, i))
	}
	l := addLoad(movieLookup, `{"movies":[{"ids":{"tmdb":"438631"}}]}`)
	l.bodies[foldersPath] = `{"library_folders":[` + strings.Join(fs, ",") + `]}`
	l.bodies[rulesPath] = `{"pick_rules":[` + strings.Join(rs, ",") + `]}`
	p, body, err := RequestPanelPage("movie", "438631", allowAll, (&opIDs{}).issue, l.load)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range p.Rows {
		ch := row.Choices.([]OptionChoice)
		if len(ch) != 12 || ch[0].Label != fmt.Sprintf("%c1", row.ID[0]-32) {
			t.Fatalf("%s choices %v", row.ID, ch)
		}
	}
	for _, bad := range []string{"/srv", "secret", "192.168", "123456789", "health", "path", "free"} {
		if strings.Contains(string(body), bad) {
			t.Fatalf("leak %q: %s", bad, body)
		}
	}
	if len(body) > RequestBytes {
		t.Fatalf("%d bytes", len(body))
	}
}
