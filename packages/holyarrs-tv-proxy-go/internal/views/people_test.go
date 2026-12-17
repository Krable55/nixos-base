package views

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/text"
)

func TestPeopleSpecsAreTheSearchAndTheLibraryShelf(t *testing.T) {
	label := srchLabel()
	term, spec, err := PeopleSearchSpec("Tom%20Hanks%26co", label)
	if err != nil || term != "Tom Hanks&co" || spec.Name != label("people", term) || spec.Path != "/api/v1/people/search?q=Tom%20Hanks%26co" {
		t.Errorf("search spec: %q %+v %v", term, spec, err)
	}
	if strings.Contains(strings.ToLower(spec.Name), "hanks") {
		t.Errorf("the name %q carries the term", spec.Name)
	}
	lib := PeopleLibrarySpec()
	if lib.Name != "search people library" || lib.Path != "/api/v1/people/shelves/library" {
		t.Errorf("library spec %+v", lib)
	}
	for _, raw := range []string{"%C3%28", "a", "%20%20", strings.Repeat("a", 65), ""} {
		if _, spec, err := PeopleSearchSpec(raw, label); !errors.Is(err, text.ErrBadTerm) {
			t.Errorf("%q: %v %+v, want ErrBadTerm", raw, err, spec)
		}
	}
	if _, _, err := PeopleSearchSpec("dune", nil); !errors.Is(err, ErrNoLabeler) {
		t.Errorf("nil labeler: %v", err)
	}
}

func TestPeopleParserRefusesWhatIsNotAPeopleAnswer(t *testing.T) {
	for _, body := range []string{`[]`, `"x"`, `null`, `3`, `{}`, `{"movies":[]}`, `{"people":{}}`, `{"people":"x"}`, `{"people":3}`, `{"people":true}`, `{"people":{"a":1}}`} {
		if got := srchPeopleParse(t, body); got != nil {
			t.Errorf("%s: parsed to %v, want unusable", body, got.Entries)
		}
	}
	for _, body := range []string{`{"people":[]}`, `{"people":null}`, `{"people":[1,"x",null,[],true]}`, `{"people":[{"name":"No id"}]}`} {
		if got := srchPeopleParse(t, body); got == nil || len(got.Entries) != 0 {
			t.Errorf("%s: %v, want usable and empty", body, got)
		}
	}
	// Both specs read the same shape.
	lib := PeopleLibrarySpec().Parse(srchDecode(t, `{"people":[{"id":"5","name":"A B"}]}`))
	if r, ok := lib.(*PeopleResult); !ok || len(r.Entries) != 1 {
		t.Errorf("library parse: %#v", lib)
	}
	if PeopleLibrarySpec().Parse(srchDecode(t, `{"shows":[]}`)) != nil {
		t.Error("library parse of an unusable body")
	}
}

func TestPeopleParserIDsMustBeStringsOfAPositiveNumber(t *testing.T) {
	var items []string
	ok := []string{"1", "5", "10", "123456789012345678", "9"}
	for _, id := range ok {
		items = append(items, fmt.Sprintf(`{"id":"%s","name":"P%s"}`, id, id))
	}
	for _, bad := range []string{`"0"`, `"05"`, `"1234567890123456789"`, `5`, `5.0`, `true`, `null`, `" 5"`, `"5 "`, `"-5"`, `"5\n"`, `"٣"`, `"5a"`, `""`, `"+5"`, `"1_0"`, `["5"]`} {
		items = append(items, fmt.Sprintf(`{"id":%s,"name":"Bad"}`, bad))
	}
	items = append(items, `{"name":"No id"}`)
	got := srchPeopleParse(t, `{"people":[`+strings.Join(items, ",")+`]}`)
	var want []string
	for _, id := range ok {
		want = append(want, "person:"+id)
	}
	if got == nil || !slices.Equal(srchPersonIDs(got), want) {
		t.Errorf("ids %v, want %v", got, want)
	}
}

func TestPeopleParserNameIsPublicAndCapped(t *testing.T) {
	names := map[string]string{
		"Tom Hanks": "Tom Hanks", "  Tom   Hanks ": "Tom   Hanks", "A\tB": "A B", strings.Repeat("a", 61): strings.Repeat("a", 60),
		strings.Repeat("ab ", 30): strings.TrimRight(strings.Repeat("ab ", 30)[:60], " "), "😀😀😀": "😀😀😀", strings.Repeat("😀", 31): strings.Repeat("😀", 30),
		"Ünï Çøde": "Ünï Çøde", "<b>X</b>": "<b>X</b>",
	}
	var items []string
	n := 1
	for in := range names {
		b, _ := srchJSON(in)
		items = append(items, fmt.Sprintf(`{"id":"%d","name":%s}`, n, b))
		n++
	}
	got := srchPeopleParse(t, `{"people":[`+strings.Join(items, ",")+`]}`)
	if got == nil || len(got.Entries) != len(names) {
		t.Fatalf("%v people, want %d", got, len(names))
	}
	for _, e := range got.Entries {
		found := false
		for _, want := range names {
			found = found || e.Person.Name == want
		}
		if !found {
			t.Errorf("unexpected name %q", e.Person.Name)
		}
		if text.Units(e.Person.Name) > PersonNameCap {
			t.Errorf("name %q is over %d units", e.Person.Name, PersonNameCap)
		}
	}
	for _, name := range []string{`""`, `"   "`, `"\t\n"`, `null`, `5`, `true`, `["x"]`, `{"a":1}`} {
		if g := srchPeopleParse(t, `{"people":[{"id":"1","name":`+name+`}]}`); g == nil || len(g.Entries) != 0 {
			t.Errorf("name %s: %v, want the person dropped", name, g)
		}
	}
}

func TestPeopleParserDropsPrivatePeopleAndOnlyDropsPrivateDepartments(t *testing.T) {
	private := []string{"http://x.test/a", "https://a.b", "www.example.test", "a@b.test", "token=abc", "Bearer abc", "api/v1/x", "hak_secret1", "10.0.0.1",
		"host.local", "localhost", "ab.cd/e", "key: v", "secret=1", strings.Repeat("a1", 25), "ftp://x"}
	for _, p := range private {
		b, _ := srchJSON(p)
		got := srchPeopleParse(t, `{"people":[{"id":"1","name":`+string(b)+`,"department":"Acting"},{"id":"2","name":"Fine Name","department":`+string(b)+`}]}`)
		if got == nil || len(got.Entries) != 1 || got.Entries[0].ID != "person:2" || got.Entries[0].Person.Department != "" {
			t.Errorf("%q: %+v, want the private name dropped and the private department omitted", p, got)
		}
	}
	got := srchPeopleParse(t, `{"people":[{"id":"1","name":"A B","department":"Acting"},{"id":"2","name":"C D","department":"Visual Effects Supervisor Extra"},{"id":"3","name":"E F","department":5},{"id":"4","name":"G H","department":"  "}]}`)
	var deps []string
	for _, e := range got.Entries {
		deps = append(deps, e.Person.Department)
	}
	if !slices.Equal(deps, []string{"Acting", "Visual Effects Superviso", "", ""}) {
		t.Errorf("departments %q", deps)
	}
}

func TestPeopleParserPortraitIsLocalAndTileSized(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"https://image.tmdb.org/t/p/w185/abc_D-1.jpg", "/img/t/h632/abc_D-1.jpg"},
		{"https://image.tmdb.org/t/p/original/x.png", "/img/t/h632/x.png"},
		{"/api/v1/artwork/tmdb/w342/y.webp", "/img/t/h632/y.webp"},
		{"/api/v1/artwork/cache1.jpg", "/img/c/cache1.jpg"},
		{"https://evil.test/t/p/w185/a.jpg", ""}, {"http://image.tmdb.org/t/p/w185/a.jpg", ""}, {"https://image.tmdb.org/t/p/w999/a.jpg", ""},
		{"https://image.tmdb.org/t/p/w185/a.gif", ""}, {"/api/v1/artwork/../x.jpg", ""}, {"", ""}, {"/img/t/w185/a.jpg", ""},
		{"https://image.tmdb.org/t/p/w185/a.jpg?x=1", ""}, {"https://image.tmdb.org/t/p/w185/a.jpg\n", ""},
	} {
		b, _ := srchJSON(c.in)
		got := srchPeopleParse(t, `{"people":[{"id":"7","name":"Pat Q","profile":`+string(b)+`}]}`)
		if got == nil || len(got.Entries) != 1 || got.Entries[0].Person.Portrait != c.want {
			t.Errorf("%q: %+v, want %q", c.in, got, c.want)
		}
	}
	for _, in := range []string{`null`, `5`, `true`, `["https://image.tmdb.org/t/p/w185/a.jpg"]`} {
		got := srchPeopleParse(t, `{"people":[{"id":"7","name":"Pat Q","profile":`+in+`}]}`)
		if got == nil || len(got.Entries) != 1 || got.Entries[0].Person.Portrait != "" {
			t.Errorf("profile %s: %+v", in, got)
		}
	}
}

func TestPeopleParserNoteIsAWellFormedCountOrNothing(t *testing.T) {
	good := []string{"1 title", "3 titles", "12 titles", "999999 titles", "1 titles", "3 title", "100000 title"}
	bad := []string{"0 titles", "07 titles", "1234567 titles", " 3 titles", "3 titles ", "3 titles\n", "3 Titles", "3titles", "3  titles", "3 titles!", "many titles", "",
		"-3 titles", "3.0 titles", "٣ titles", "3 titles http://x.test"}
	var items []string
	for i, note := range append(slices.Clone(good), bad...) {
		b, _ := srchJSON(note)
		items = append(items, fmt.Sprintf(`{"id":"%d","name":"Person %d","note":%s}`, i+1, i+1, b))
	}
	items = append(items, `{"id":"90","name":"Five","note":5}`, `{"id":"91","name":"Null","note":null}`, `{"id":"92","name":"Missing"}`)
	got := srchPeopleParse(t, `{"people":[`+strings.Join(items, ",")+`]}`)
	if got == nil || len(got.Entries) != len(good)+len(bad)+3 {
		t.Fatalf("%v", got)
	}
	for i, e := range got.Entries {
		want := ""
		if i < len(good) {
			want = good[i]
		}
		if e.Note != want {
			t.Errorf("person %d: note %q, want %q", i+1, e.Note, want)
		}
	}
}

func TestPeopleParserCopiesOnlyAllowlistedFields(t *testing.T) {
	body := `{"people":[{"id":"31","name":"Tom Hanks","department":"Acting","profile":"https://image.tmdb.org/t/p/w185/h.jpg","note":"4 titles",
	  "biography":"Born in ...","birthday":"1956-07-09","place_of_birth":"Concord","popularity":99.5,"known_for":[{"name":"Big"}],"credits":[{"id":"1"}],
	  "tmdb_id":"31","api_key":"hak_secret","url":"http://10.0.0.5/x","imdb_id":"nm0000158","homepage":"https://x.test","also_known_as":["Thomas"]}]}`
	got := srchPeopleParse(t, body)
	if got == nil || len(got.Entries) != 1 {
		t.Fatalf("%v", got)
	}
	want := PersonEntry{ID: "person:31", Person: Person{Name: "Tom Hanks", Department: "Acting", Portrait: "/img/t/h632/h.jpg"}, Note: "4 titles"}
	if got.Entries[0] != want {
		t.Errorf("entry %+v, want %+v", got.Entries[0], want)
	}
}

func TestPeopleParserKeepsTheFirstCopyAndNinetySixPeople(t *testing.T) {
	var items []string
	items = append(items, `{"id":"1","name":"First"}`, `7`, `{"id":"1","name":"Copy"}`)
	for n := 2; n <= 150; n++ {
		items = append(items, fmt.Sprintf(`{"id":"%d","name":"Person %d"}`, n, n))
		if n == 5 {
			items = append(items, `{"id":"2","name":"Later copy"}`)
		}
	}
	got := srchPeopleParse(t, `{"people":[`+strings.Join(items, ",")+`]}`)
	if got == nil || len(got.Entries) != PeopleCap || PeopleCap != 96 {
		t.Fatalf("%v entries, want %d", got, PeopleCap)
	}
	if got.Entries[0].Person.Name != "First" || got.Entries[1].Person.Name != "Person 2" || got.Entries[PeopleCap-1].ID != "person:96" {
		t.Errorf("first copies not kept: %q %q %s", got.Entries[0].Person.Name, got.Entries[1].Person.Name, got.Entries[PeopleCap-1].ID)
	}
	// Unusable items take no place of the cap.
	var mixed []string
	for n := 1; n <= 200; n++ {
		mixed = append(mixed, `{"id":"0","name":"bad"}`, fmt.Sprintf(`{"id":"%d","name":"P %d"}`, n, n))
	}
	if got := srchPeopleParse(t, `{"people":[`+strings.Join(mixed, ",")+`]}`); got == nil || len(got.Entries) != PeopleCap {
		t.Errorf("mixed: %v", got)
	}
}

const (
	srchPeoplePath  = "/api/v1/people/search?q=dune"
	srchLibraryPath = "/api/v1/people/shelves/library"
)

func srchPeopleBody(n int) string {
	var items []string
	for i := 1; i <= n; i++ {
		items = append(items, fmt.Sprintf(`{"id":"%d","name":"Person %d","department":"Acting","profile":"https://image.tmdb.org/t/p/w185/p%d.jpg","note":"%d titles"}`, 100+i, i, i, i))
	}
	return `{"people":[` + strings.Join(items, ",") + `]}`
}

func TestPeopleSearchBuildsOneRowOfPortraits(t *testing.T) {
	f := srchNewFake(t, map[string]string{"/api/v1/people/search?q=Dune": srchPeopleBody(3)})
	f.fetched["/api/v1/people/search?q=Dune"] = srchBase.Add(-5 * time.Minute)
	resp, body, err := PeopleSearch("Dune%20", srchLabel(), f.load)
	if err != nil {
		t.Fatal(err)
	}
	if want := [][]string{{srchLabel()("people", "Dune")}}; len(f.calls) != 1 || !slices.Equal(f.calls[0], want[0]) {
		t.Errorf("loader calls %v, want %v", f.calls, want)
	}
	if resp.SchemaVersion != 2 || resp.Type != "people" || resp.Q != "Dune" || resp.More || resp.Source != "live" || resp.GeneratedAt != "2026-01-15T11:55:00Z" {
		t.Errorf("envelope %+v", resp)
	}
	if len(resp.Rows) != 1 {
		t.Fatalf("rows %+v", resp.Rows)
	}
	row := resp.Rows[0]
	if row.ID != text.RowID("people") || row.Type != "search_people" || row.Layout != "portrait" || row.Heading != "People" {
		t.Errorf("row %+v", row)
	}
	want := []PersonRef{{"person:101", "1 titles"}, {"person:102", "2 titles"}, {"person:103", "3 titles"}}
	if !slices.Equal(row.Items, want) {
		t.Errorf("items %v, want %v", row.Items, want)
	}
	if len(resp.People) != 3 || resp.People["person:102"] != (Person{Name: "Person 2", Department: "Acting", Portrait: "/img/t/h632/p2.jpg"}) {
		t.Errorf("people %+v", resp.People)
	}
	if !resp.NoStore() {
		t.Error("a people answer may be cached")
	}
	obj := srchObject(t, body)
	for _, key := range []string{"schema_version", "generated_at", "source", "type", "q", "people", "rows", "more"} {
		if _, ok := obj[key]; !ok {
			t.Errorf("no %q", key)
		}
	}
	if len(obj) != 8 {
		t.Errorf("%d keys: %v", len(obj), obj)
	}
	item := obj["rows"].([]any)[0].(map[string]any)["items"].([]any)[0].(map[string]any)
	if len(item) != 2 || item["id"] != "person:101" || item["note"] != "1 titles" {
		t.Errorf("item %v", item)
	}
}

func TestPeopleLibraryHasNoTermAndItsOwnRow(t *testing.T) {
	f := srchNewFake(t, map[string]string{srchLibraryPath: srchPeopleBody(2) + ""})
	resp, body, err := PeopleLibrary(f.load)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 || !slices.Equal(f.calls[0], []string{"search people library"}) || !slices.Equal(f.paths[0], []string{srchLibraryPath}) {
		t.Errorf("calls %v %v", f.calls, f.paths)
	}
	if resp.Q != "" || strings.Contains(string(body), `"q"`) || resp.Type != "people" {
		t.Errorf("q or type: %+v %s", resp, body)
	}
	if len(resp.Rows) != 1 || resp.Rows[0].ID != text.RowID("library") || resp.Rows[0].Type != "search_library" || resp.Rows[0].Layout != "portrait" ||
		resp.Rows[0].Heading != "From your Library" || len(resp.Rows[0].Items) != 2 {
		t.Errorf("rows %+v", resp.Rows)
	}
	if obj := srchObject(t, body); len(obj) != 7 {
		t.Errorf("%d keys: %v", len(obj), obj)
	}
}

func TestPeopleNothingFoundIsAnAnswerWithEmptyCollections(t *testing.T) {
	for _, body := range []string{`{"people":[]}`, `{"people":null}`, `{"people":[{"id":"0","name":"x"}]}`} {
		f := srchNewFake(t, map[string]string{srchPeoplePath: body})
		resp, out, err := PeopleSearch("dune", srchLabel(), f.load)
		if err != nil || len(resp.Rows) != 0 || len(resp.People) != 0 || !strings.Contains(string(out), `"rows":[]`) || !strings.Contains(string(out), `"people":{}`) {
			t.Errorf("%s: %v %s", body, err, out)
		}
	}
}

func TestPeopleSourceIsLiveOrStaleNeverPartial(t *testing.T) {
	f := srchNewFake(t, map[string]string{srchPeoplePath: srchPeopleBody(1)})
	f.stale[srchPeoplePath] = true
	f.fetched[srchPeoplePath] = srchBase.Add(-time.Hour)
	if resp, _, err := PeopleSearch("dune", srchLabel(), f.load); err != nil || resp.Source != "stale" || resp.GeneratedAt != "2026-01-15T11:00:00Z" {
		t.Errorf("stale: %v %+v", err, resp)
	}
	f = srchNewFake(t, map[string]string{srchLibraryPath: srchPeopleBody(1)})
	f.stale[srchLibraryPath] = true
	if resp, _, err := PeopleLibrary(f.load); err != nil || resp.Source != "stale" {
		t.Errorf("library stale: %v %+v", err, resp)
	}
}

func TestPeopleWithoutAUsablePartIsUnavailable(t *testing.T) {
	for _, bodies := range []map[string]string{{}, {srchPeoplePath: `{"movies":[]}`}, {srchPeoplePath: `[]`}} {
		f := srchNewFake(t, bodies)
		if resp, body, err := PeopleSearch("dune", srchLabel(), f.load); !errors.Is(err, ErrUnavailable) || resp != nil || body != nil {
			t.Errorf("%v: %v %v", bodies, resp, err)
		}
	}
	if resp, _, err := PeopleLibrary(srchNewFake(t, nil).load); !errors.Is(err, ErrUnavailable) || resp != nil {
		t.Errorf("library: %v %v", resp, err)
	}
	label := srchLabel()
	for _, value := range []any{Absent{}, &Building{}, (*PeopleResult)(nil), &SearchResult{}, "x", nil} {
		load := func([]Spec) map[string]Part {
			return map[string]Part{label("people", "dune"): {Fetched: srchBase, Value: value}}
		}
		if resp, _, err := PeopleSearch("dune", label, load); !errors.Is(err, ErrUnavailable) || resp != nil {
			t.Errorf("%T: %v %v", value, resp, err)
		}
	}
	other := func([]Spec) map[string]Part {
		return map[string]Part{"search people other": {Fetched: srchBase, Value: &PeopleResult{}}}
	}
	if _, _, err := PeopleSearch("dune", label, other); !errors.Is(err, ErrUnavailable) {
		t.Errorf("a part of another name: %v", err)
	}
	if _, _, err := PeopleLibrary(func([]Spec) map[string]Part { return nil }); !errors.Is(err, ErrUnavailable) {
		t.Errorf("nil map: %v", err)
	}
}

func TestPeopleSearchRefusesBeforeAskingAnything(t *testing.T) {
	asked := false
	load := func([]Spec) map[string]Part { asked = true; return nil }
	for _, c := range []struct {
		raw   string
		label SearchLabeler
		want  error
	}{{"%C3%28", srchLabel(), text.ErrBadTerm}, {"a", srchLabel(), text.ErrBadTerm}, {"%20%20", srchLabel(), text.ErrBadTerm}, {"dune", nil, ErrNoLabeler}} {
		if resp, body, err := PeopleSearch(c.raw, c.label, load); !errors.Is(err, c.want) || resp != nil || body != nil {
			t.Errorf("%q: %v", c.raw, err)
		}
	}
	if asked {
		t.Error("the loader was asked for a refused request")
	}
}

func TestPeopleAnswerAtTheCapsStaysUnderTheSearchLimitAndIsNeverTrimmed(t *testing.T) {
	var items []string
	for i := 1; i <= 150; i++ {
		items = append(items, fmt.Sprintf(`{"id":"%d","name":"%s","department":"%s","profile":"https://image.tmdb.org/t/p/w185/%s.jpg","note":"999999 titles"}`,
			99999999999999+i, strings.Repeat("字", 60), strings.Repeat("字", 24), strings.Repeat("p", 70)))
	}
	f := srchNewFake(t, map[string]string{srchPeoplePath: `{"people":[` + strings.Join(items, ",") + `]}`})
	resp, body, err := PeopleSearch("dune", srchLabel(), f.load)
	if err != nil || len(resp.Rows[0].Items) != PeopleCap || len(resp.People) != PeopleCap || len(body) >= SearchBytes || resp.Source != "live" {
		t.Errorf("%v: %d items %d bytes %s", err, len(resp.Rows[0].Items), len(body), resp.Source)
	}
}

func TestPeopleAnswerCarriesNothingPrivate(t *testing.T) {
	hostile := `{"people":[
	  {"id":"1","name":"Real Name","department":"Acting","profile":"https://image.tmdb.org/t/p/w185/ok.jpg","note":"2 titles",
	   "api_key":"hak_topsecret","url":"http://10.1.2.3:8989/x","biography":"see https://x.test token=abc","path":"/data/people/1","email":"a@b.test"},
	  {"id":"2","name":"http://10.1.2.3/x","department":"Bearer abcdef"},
	  {"id":"3","name":"Bad Profile","department":"host.local","profile":"https://evil.test/a.jpg","note":"3 titles http://x.test"},
	  {"id":"4","name":"hak_topsecret"}]}`
	f := srchNewFake(t, map[string]string{srchPeoplePath: hostile})
	resp, body, err := PeopleSearch("dune", srchLabel(), f.load)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"hak_", "http", "10.1.2.3", "@", "token", "Bearer", "/data/", "evil", "host.local", "biography", "api_key", "email", "8989", "://"} {
		if strings.Contains(string(body), leak) {
			t.Errorf("answer holds %q: %s", leak, body)
		}
	}
	if len(resp.People) != 2 || resp.People["person:3"].Department != "" || resp.People["person:3"].Portrait != "" {
		t.Errorf("people %+v", resp.People)
	}
}
