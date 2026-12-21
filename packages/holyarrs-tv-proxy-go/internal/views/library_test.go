package views

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	libUserID = "00112233445566778899aabbccddeeff"
	libA      = "0123456789abcdef0123456789abcdef"
	libB      = "fedcba9876543210fedcba9876543210"
)

var (
	libBase = time.Date(2026, 12, 1, 18, 10, 0, 0, time.UTC)
	libNew  = libBase.Add(time.Minute)
)

func libUser(t testing.TB) LibraryUser {
	t.Helper()
	u, err := ParseLibraryUser(libUserID)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// libItem is an upstream item as the media server sends one; extra is more fields, with a comma first.
func libItem(kind, id, name, position, extra string) string {
	return fmt.Sprintf(`{"Type":%q,"Id":%q,"Name":%q,"UserData":{"PlaybackPositionTicks":%s,"PlayCount":2,"Played":false,`+
		`"LastPlayedDate":"2026-01-02T03:04:05Z","Key":"k","ItemId":%q}%s}`, kind, id, name, position, id, extra)
}

func libList(total int, items ...string) string {
	return fmt.Sprintf(`{"Items":[%s],"TotalRecordCount":%d,"StartIndex":0}`, strings.Join(items, ","), total)
}

// libFake answers the recent, continue and item parts from bodies; "" is a hole.
type libFake struct {
	recent, resumable, item string
	staleRecent, staleOther bool
	specs                   []Spec
	calls                   int
}

func (f *libFake) load(specs []Spec) map[string]Part {
	f.calls++
	out := map[string]Part{}
	for _, s := range specs {
		f.specs = append(f.specs, s)
		body, stale, at := f.item, f.staleOther, libBase
		if strings.HasPrefix(s.Name, "library recent ") {
			body, stale = f.recent, f.staleRecent
		} else if strings.HasPrefix(s.Name, "library continue ") {
			body, at = f.resumable, libNew
		}
		raw, err := Decode([]byte(body))
		if err != nil {
			continue
		}
		if v := s.Parse(raw); v != nil {
			out[s.Name] = Part{Fetched: at, Value: v, Stale: stale}
		}
	}
	return out
}

func libAnswer(t testing.TB, f *libFake) (*LibraryResponse, string) {
	t.Helper()
	resp, body, err := Library(libUser(t), f.load)
	if err != nil {
		t.Fatal(err)
	}
	libCheck(t, libNewSchema(t), body, "libraryResponse")
	return resp, string(body)
}

// The measured resumable set: an episode, a movie, and their season and series at position 0.
func libResumable() string {
	return libList(4,
		libItem("Season", "11111111111111111111111111111111", "Season 1", "0", `,"RunTimeTicks":null`),
		libItem("Episode", "22222222222222222222222222222222", "Pilot", "6000000000", `,"RunTimeTicks":15000000000`),
		libItem("Movie", libA, "Film A", "36000000000", `,"RunTimeTicks":108600000000,"ProductionYear":2019,"ProviderIds":{"Tmdb":"299534"}`),
		libItem("Movie", libB, "Film B", "0", ""),
		libItem("Series", "33333333333333333333333333333333", "Show", "0", `,"RunTimeTicks":0`))
}

func TestLibraryAnswer(t *testing.T) {
	f := &libFake{resumable: libResumable(), recent: libList(2082, libItem("Movie", libB, "Film B", "0",
		`,"RunTimeTicks":0,"ProductionYear":1500,"ProviderIds":{"Tmdb":"0"},"ImageTags":{"Primary":"abc"},"Path":"/x/y.mkv"`))}
	resp, body := libAnswer(t, f)
	want := `{"schema_version":2,"generated_at":"2026-12-01T18:10:00Z","source":"live","type":"movies","total":2082,"rows":[` +
		`{"id":"continue","heading":"Continue watching","items":[{"id":"` + libA + `","kind":"movie","title":"Film A","year":2019,` +
		`"runtime_ticks":108600000000,"resume_ticks":36000000000,"played":false,"to":"movie:299534"}]},` +
		`{"id":"recent","heading":"Recently added","items":[{"id":"` + libB + `","kind":"movie","title":"Film B","resume_ticks":0,"played":false,` +
		`"poster":"/img/l/w342/` + libB + `/abc"}]}]}`
	if body != want {
		t.Errorf("got  %s\nwant %s", body, want)
	}
	if f.calls != 1 || len(f.specs) != 2 || !resp.NoStore() || !resp.CORS() {
		t.Errorf("%d calls, %d specs", f.calls, len(f.specs))
	}
}

func TestLibrarySourceAndRows(t *testing.T) {
	recent := libList(5, libItem("Movie", libB, "B", "0", ""))
	cases := []struct {
		name   string
		f      libFake
		source string
		rows   int
		total  int64
	}{
		{"empty continue stays live", libFake{recent: recent, resumable: libList(0)}, "live", 1, 5},
		{"no continue", libFake{recent: recent}, "partial", 1, 5},
		{"bad continue", libFake{recent: recent, resumable: `{"Items":null,"TotalRecordCount":0}`}, "partial", 1, 5},
		{"stale recent", libFake{recent: recent, resumable: libResumable(), staleRecent: true}, "stale", 2, 5},
		{"stale recent, no continue", libFake{recent: recent, staleRecent: true}, "stale", 1, 5},
		{"empty library", libFake{recent: libList(0), resumable: libList(0)}, "live", 0, 0},
		{"a movie newer than the count", libFake{recent: libList(0), resumable: libResumable()}, "live", 1, 1},
		{"only untitled movies", libFake{recent: libList(3, libItem("Movie", libA, " ", "0", "")), resumable: libList(0)}, "live", 0, 3},
	}
	for _, c := range cases {
		resp, body := libAnswer(t, &c.f)
		if resp.Source != c.source || len(resp.Rows) != c.rows || resp.Total != c.total {
			t.Errorf("%s: %s", c.name, body)
		}
	}
	// A stale continue part is never served.
	resp, _, err := Library(libUser(t), func(specs []Spec) map[string]Part {
		out := (&libFake{recent: recent, resumable: libResumable()}).load(specs)
		p := out[specs[1].Name]
		p.Stale = true
		out[specs[1].Name] = p
		return out
	})
	if err != nil || resp.Source != "partial" || len(resp.Rows) != 1 || resp.Rows[0].ID != "recent" {
		t.Errorf("stale continue: %+v %v", resp, err)
	}
}

// A failed or malformed count is an error, never an empty or a wrongly counted library.
func TestLibraryNeedsASoundCount(t *testing.T) {
	movie := libItem("Movie", libA, "A", "0", "")
	for name, body := range map[string]string{
		"hole": "", "null": `null`, "array": `[]`, "no items": `{"TotalRecordCount":0}`, "no count": `{"Items":[]}`,
		"negative": libList(-1), "float": `{"Items":[],"TotalRecordCount":0.0}`, "too many": libList(1_000_001, movie),
		"below the listed": libList(0, movie), "nothing listed": libList(2082),
		"not only movies": libList(9, movie, libItem("Series", libB, "S", "0", "")),
		"no user data":    libList(1, `{"Type":"Movie","Id":"`+libA+`","Name":"A"}`),
	} {
		resp, out, err := Library(libUser(t), (&libFake{recent: body, resumable: libList(0)}).load)
		if !errors.Is(err, ErrUnavailable) || resp != nil || out != nil {
			t.Errorf("%s: %v %s", name, err, out)
		}
	}
}

func TestLibraryListsEachMovieOnceAndAtMostTwenty(t *testing.T) {
	var items []string
	for i := range 30 {
		it := libItem("Movie", fmt.Sprintf("%032x", i/2+1), "M", "5", "")
		items = append(items, it)
	}
	for i := range 30 {
		items = append(items, libItem("Movie", fmt.Sprintf("%032x", i+100), "M", "5", ""))
	}
	resp, _ := libAnswer(t, &libFake{recent: libList(60, items...), resumable: libList(60, items...)})
	for _, row := range resp.Rows {
		if len(row.Items) != LibraryRowCap || row.Items[1].ID != fmt.Sprintf("%032x", 2) {
			t.Errorf("%s: %d items", row.ID, len(row.Items))
		}
	}
}

func TestLibraryResumePosition(t *testing.T) {
	for _, c := range []struct {
		position, runtime string
		want              int64
	}{
		{"5", "10", 5}, {"9", "10", 9}, {"10", "10", 0}, {"11", "10", 0}, {"-1", "10", 0}, {"1.5", "10", 0},
		{"5.0", "10", 0}, {`"5"`, "10", 0}, {"null", "10", 0}, {"true", "10", 0}, {"1e3", "null", 0},
		{"1000000000000", "null", 1000000000000}, {"1000000000001", "null", 0}, {"99999999999999999999999", "0", 0},
		{"7", "-3", 7}, {"0", "10", 0},
	} {
		body := libItem("Movie", libA, "A", c.position, `,"RunTimeTicks":`+c.runtime)
		resp, out, err := LibraryItem(libUser(t), libA, (&libFake{item: body}).load)
		if err != nil {
			t.Fatalf("%+v: %v", c, err)
		}
		libCheck(t, libNewSchema(t), out, "libraryItemResponse")
		if resp.Item.ResumeTicks != c.want {
			t.Errorf("%+v: %d", c, resp.Item.ResumeTicks)
		}
		list, _ := libAnswer(t, &libFake{recent: libList(1, body), resumable: libList(1, body)})
		if inContinue := list.Rows[0].ID == "continue"; inContinue != (c.want > 0) {
			t.Errorf("%+v: in continue %v", c, inContinue)
		}
	}
}

func TestLibraryItemAnswer(t *testing.T) {
	f := &libFake{item: libItem("Movie", libA, "Film A", "36000000000", `,"RunTimeTicks":108600000000,"ProductionYear":2019,`+
		`"ProviderIds":{"Tmdb":"299534","Imdb":"tt1"},"Overview":"Heroes\ngather.","Genres":["Action","",7,"Adventure","Drama","War"],`+
		`"MediaSources":[{"Path":"/x"}]`)}
	resp, body, err := LibraryItem(libUser(t), libA, f.load)
	if err != nil {
		t.Fatal(err)
	}
	libCheck(t, libNewSchema(t), body, "libraryItemResponse")
	want := `{"schema_version":2,"generated_at":"2026-12-01T18:10:00Z","source":"live","item":{"id":"` + libA + `","kind":"movie",` +
		`"title":"Film A","year":2019,"runtime_ticks":108600000000,"resume_ticks":36000000000,"played":false,"to":"movie:299534",` +
		`"overview":"Heroes gather.","genres":["Action","Adventure","Drama"]}}`
	if string(body) != want || !resp.NoStore() || !resp.CORS() {
		t.Errorf("got  %s\nwant %s", body, want)
	}
}

func TestLibraryItemRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		f    libFake
		want error
	}{
		"series":       {libFake{item: libItem("Series", libA, "S", "0", "")}, ErrGone},
		"episode":      {libFake{item: libItem("Episode", libA, "E", "5", "")}, ErrGone},
		"folder":       {libFake{item: `{"Type":"Folder","Id":"` + libA + `","Name":"F"}`}, ErrGone},
		"untitled":     {libFake{item: libItem("Movie", libA, "", "0", "")}, ErrGone},
		"another item": {libFake{item: libItem("Movie", libB, "B", "0", "")}, ErrUnavailable},
		"no type":      {libFake{item: `{"Id":"` + libA + `","Name":"A"}`}, ErrUnavailable},
		"no user data": {libFake{item: `{"Type":"Movie","Id":"` + libA + `","Name":"A"}`}, ErrUnavailable},
		"hole":         {libFake{}, ErrUnavailable},
		"list":         {libFake{item: `[]`}, ErrUnavailable},
		"stale":        {libFake{item: libItem("Movie", libA, "A", "0", ""), staleOther: true}, ErrUnavailable},
	} {
		if resp, body, err := LibraryItem(libUser(t), libA, c.f.load); err != c.want || resp != nil || body != nil {
			t.Errorf("%s: %v %s", name, err, body)
		}
	}
	absent := func(specs []Spec) map[string]Part {
		return map[string]Part{specs[0].Name: {Fetched: libBase, Value: Absent{}}}
	}
	if _, _, err := LibraryItem(libUser(t), libA, absent); err != ErrGone {
		t.Errorf("a 404 is %v", err)
	}
	for _, id := range []string{"", libA[:31], libA + "0", strings.ToUpper(libA), libA + "\n", "../" + libA[3:], libA[:31] + "?"} {
		f := &libFake{}
		if _, _, err := LibraryItem(libUser(t), id, f.load); err != ErrBadID || f.calls != 0 {
			t.Errorf("id %q: %v after %d calls", id, err, f.calls)
		}
	}
	if _, _, err := LibraryItem(libUser(t), libA, nil); err != ErrUnavailable {
		t.Error(err)
	}
	if _, _, err := Library(libUser(t), nil); err != ErrUnavailable {
		t.Error(err)
	}
}

func TestLibraryUserIsMandatory(t *testing.T) {
	// Leaving the user out by accident does not compile: a string is no LibraryUser, and the unexported
	// method keeps a foreign type from being one unless it embeds one. A type that does embed one can
	// replace its Specs, so this is no proof that every path names a user; U6 checks that when sending.
	user := reflect.TypeFor[LibraryUser]()
	sealed := false
	for i := range user.NumMethod() {
		sealed = sealed || user.Method(i).PkgPath != ""
	}
	if !sealed || reflect.TypeFor[string]().Implements(user) {
		t.Error("LibraryUser is not sealed")
	}
	if reflect.TypeOf(Library).In(0) != user || reflect.TypeOf(LibraryItem).In(0) != user {
		t.Error("a view does not take a LibraryUser")
	}
	for _, id := range []string{"", " ", strings.Repeat("0", 32), strings.ToUpper(libUserID), libUserID[:31], libUserID + "\n",
		libUserID + "&UserId=", "00112233-4455-6677-8899-aabbccddeeff"} {
		if u, err := ParseLibraryUser(id); err != ErrBadUser || u != nil {
			t.Errorf("user %q: %v %v", id, u, err)
		}
	}
	f := &libFake{}
	if _, _, err := Library(nil, f.load); err != ErrNoUser {
		t.Error(err)
	}
	if _, _, err := LibraryItem(nil, libA, f.load); err != ErrNoUser || f.calls != 0 {
		t.Error(err, f.calls)
	}
	// Media-server paths are written in one function: libraryUser.path.
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(gotoken.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, _ := d.(*ast.FuncDecl)
			ast.Inspect(d, func(n ast.Node) bool {
				if lit, ok := n.(*ast.BasicLit); ok && strings.Contains(lit.Value, "/Items") {
					found++
					if fn == nil || fn.Name.Name != "path" || fn.Recv == nil {
						t.Errorf("%s builds a media-server path outside libraryUser.path: %s", name, lit.Value)
					}
				}
				return true
			})
		}
	}
	if found != 2 {
		t.Errorf("%d path literals", found)
	}
}

func TestLibraryPathsAndNames(t *testing.T) {
	other, err := ParseLibraryUser(libB)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, u := range []LibraryUser{libUser(t), other} {
		f := &libFake{}
		_, _, _ = Library(u, f.load)
		_, _, _ = LibraryItem(u, libA, f.load)
		_, _, _ = LibraryItem(u, libB, f.load)
		id := string(u.(libraryUser))
		for i, s := range f.specs {
			p, err := url.Parse(s.Path)
			if err != nil {
				t.Fatal(err)
			}
			q := p.Query()
			if i < 2 {
				if p.Path != "/Items" || !reflect.DeepEqual(q["UserId"], []string{id}) || q.Get("IncludeItemTypes") != "Movie" ||
					q.Get("Recursive") != "true" || q.Get("Limit") != "20" {
					t.Errorf("list path %s", s.Path)
				}
			} else if !strings.HasPrefix(p.Path, "/Items/") || !reflect.DeepEqual(q["userId"], []string{id}) || len(q) != 1 {
				t.Errorf("item path %s", s.Path)
			}
			if names[s.Name] || strings.Contains(s.Name, libA) || strings.Contains(s.Name, libB) || strings.Contains(s.Name, libUserID) {
				t.Errorf("part name %q repeats or holds an id", s.Name)
			}
			names[s.Name] = true
		}
		if shown := fmt.Sprintf("%v %+v %#v %s %q", u, u, u, u, u); strings.Contains(shown, id) {
			t.Errorf("a user prints as %s", shown)
		}
	}
	if len(names) != 8 {
		t.Errorf("%d names", len(names))
	}
	if q := libUser(t).ContinueSpec().Path; !strings.Contains(q, "Filters=IsResumable") || !strings.Contains(q, "SortBy=DatePlayed") {
		t.Error(q)
	}
}

func TestLibraryOverview(t *testing.T) {
	word := strings.Repeat("abcd ", 400)
	got := libraryOverview(word)
	if len(got) > 1002 || !strings.HasSuffix(got, "abcd…") {
		t.Errorf("%d bytes, ends %q", len(got), got[len(got)-10:])
	}
	if got := libraryOverview(strings.Repeat("x", 1000)); got != strings.Repeat("x", 1000) {
		t.Error("a text at the cap is cut")
	}
	if got := libraryOverview(strings.Repeat("x", 1001)); got != strings.Repeat("x", 999)+"…" {
		t.Error("one long word")
	}
	if libraryOverview(nil) != "" || libraryOverview(" \n") != "" {
		t.Error("an empty overview")
	}
}

// The widest text the caps allow (six bytes a character once escaped) stays within both hard limits.
func TestLibraryFitsItsLimits(t *testing.T) {
	wide := func(n int) string { return "a" + strings.Repeat("\u2028", n-2) + "a" }
	extra := `,"RunTimeTicks":1000000000000,"ProductionYear":2019,"ProviderIds":{"Tmdb":"299534299534"},"Overview":"` + wide(1000) +
		`","Genres":["` + wide(24) + `","` + wide(24) + `","` + wide(24) + `"]`
	var items, others []string
	for i := range LibraryRowCap {
		items = append(items, libItem("Movie", fmt.Sprintf("%032x", i+1), wide(200), "999999999999", extra))
		others = append(others, libItem("Movie", fmt.Sprintf("%032x", i+50), wide(200), "999999999999", extra))
	}
	_, body := libAnswer(t, &libFake{recent: libList(1_000_000, items...), resumable: libList(20, others...)})
	_, one, err := LibraryItem(libUser(t), fmt.Sprintf("%032x", 1), (&libFake{item: items[0]}).load)
	if err != nil {
		t.Fatal(err)
	}
	libCheck(t, libNewSchema(t), one, "libraryItemResponse")
	t.Logf("list %d of %d, item %d of %d", len(body), LibraryBytes, len(one), LibraryItemBytes)
	if _, err := libraryEncode("abc", 4); err != ErrTooLarge {
		t.Error(err)
	}
}
