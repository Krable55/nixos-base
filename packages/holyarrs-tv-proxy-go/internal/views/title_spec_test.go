package views

import (
	"errors"
	"strings"
	"testing"
)

var ttlKey = []byte("0123456789abcdef0123456789abcdef")

func ttlLabel() TitleLabeler { return NewTitleLabeler(ttlKey) }

// Digests of title.label (Python, search.SALT = ttlKey), for "kind:ident".
func TestTitleLabelsAreKeyedDigestsOfKindAndIdent(t *testing.T) {
	label := ttlLabel()
	for _, c := range []struct{ stage, kind, ident, want string }{
		{"page", "movie", "501", "title page 335acc03a87d095c"},
		{"extras", "show", "601", "title extras 62def033bddbb713"},
		{"season 1", "show", "601", "title season 1 62def033bddbb713"},
		{"files 0", "show", "1", "title files 0 cca3568551ca2163"},
	} {
		if got := label(c.stage, c.kind, c.ident); got != c.want {
			t.Errorf("label(%q,%q,%q) = %q, want %q", c.stage, c.kind, c.ident, got, c.want)
		}
	}
}

func TestTitleLabelsHideTheTitleAndFollowTheKey(t *testing.T) {
	a, b := NewTitleLabeler(ttlKey), NewTitleLabeler([]byte("another key another key another!"))
	if a("page", "movie", "501") == b("page", "movie", "501") {
		t.Error("two keys give one label")
	}
	if a("page", "movie", "501") == a("page", "show", "501") {
		t.Error("kind is not part of the digest")
	}
	if a("page", "movie", "501") == a("page", "movie", "502") {
		t.Error("ident is not part of the digest")
	}
	for _, name := range []string{a("page", "movie", "501"), a("library", "show", "999999999999999999")} {
		if !strings.HasPrefix(name, "title ") || strings.Contains(name, "movie") || strings.Contains(name, "show") || strings.Contains(name, "999999999999999999") {
			t.Errorf("label %q names the title", name)
		}
	}
	key := append([]byte(nil), ttlKey...)
	label := NewTitleLabeler(key)
	want := label("page", "movie", "501")
	key[0] ^= 0xff // the labeler keeps its own copy of the key
	if got := label("page", "movie", "501"); got != want {
		t.Errorf("label follows the caller's slice: %q then %q", want, got)
	}
}

func TestTitleBoundaryRefusesWhatTheRouteNeverPasses(t *testing.T) {
	label := ttlLabel()
	for _, c := range []struct {
		kind, ident string
		want        error
	}{
		{"film", "501", ErrBadKind}, {"", "501", ErrBadKind}, {"Movie", "501", ErrBadKind}, {"movie ", "501", ErrBadKind},
		{"movie\n", "501", ErrBadKind}, {"movies", "501", ErrBadKind}, {"person", "501", ErrBadKind},
		{"movie", "", ErrBadID}, {"movie", "0", ErrBadID}, {"movie", "01", ErrBadID}, {"movie", "-1", ErrBadID},
		{"movie", "1234567890123456789", ErrBadID}, {"movie", "50 1", ErrBadID}, {"movie", "501\n", ErrBadID},
		{"movie", "٥٠١", ErrBadID}, {"show", "5.0", ErrBadID}, {"show", "tmdb:5", ErrBadID}, {"show", "0x1f", ErrBadID},
	} {
		if _, err := TitleSpecs(c.kind, c.ident, label); !errors.Is(err, c.want) {
			t.Errorf("TitleSpecs(%q,%q): %v, want %v", c.kind, c.ident, err, c.want)
		}
		if _, err := TitleMainSpec(c.kind, c.ident, label); !errors.Is(err, c.want) {
			t.Errorf("TitleMainSpec(%q,%q): %v, want %v", c.kind, c.ident, err, c.want)
		}
	}
	if _, err := TitleSpecs("movie", "501", nil); !errors.Is(err, ErrNoLabeler) {
		t.Errorf("nil labeler (specs): %v, want ErrNoLabeler", err)
	}
	if _, err := TitleMainSpec("movie", "501", nil); !errors.Is(err, ErrNoLabeler) {
		t.Errorf("nil labeler (main): %v, want ErrNoLabeler", err)
	}
}

func TestTitleBoundaryAcceptsTheRouteGrammar(t *testing.T) {
	label := ttlLabel()
	for _, ident := range []string{"1", "9", "10", "501", "123456789012345678", "999999999999999999"} {
		for _, kind := range []string{"movie", "show"} {
			if _, err := TitleSpecs(kind, ident, label); err != nil {
				t.Errorf("TitleSpecs(%q,%q): %v", kind, ident, err)
			}
		}
	}
}

func TestTitleSpecsAreTheFirstCallInOrder(t *testing.T) {
	specs, err := TitleSpecs("movie", "501", ttlLabel())
	if err != nil {
		t.Fatal(err)
	}
	wantPaths := []string{"/api/v1/metadata/movie/501?region=US", "/api/v1/extras/movie/501",
		"/api/v1/metadata/movie/501/more-from", "/api/v1/metadata/movie/501/reviews"}
	wantNames := []string{"title page 335acc03a87d095c"}
	if len(specs) != 4 {
		t.Fatalf("%d specs, want 4", len(specs))
	}
	for i, s := range specs {
		if s.Path != wantPaths[i] {
			t.Errorf("spec %d path %q, want %q", i, s.Path, wantPaths[i])
		}
	}
	if specs[0].Name != wantNames[0] {
		t.Errorf("main name %q, want %q", specs[0].Name, wantNames[0])
	}
	label := ttlLabel()
	for i, stage := range []string{"page", "extras", "more_from", "reviews"} {
		if specs[i].Name != label(stage, "movie", "501") {
			t.Errorf("spec %d name %q, want the %q label", i, specs[i].Name, stage)
		}
	}
	main, err := TitleMainSpec("show", "601", label)
	if err != nil || main.Path != "/api/v1/metadata/show/601?region=US" || main.Name != label("page", "show", "601") {
		t.Errorf("TitleMainSpec = %+v, %v", main, err)
	}
	if _, err := TitleMainSpec("film", "601", label); !errors.Is(err, ErrBadKind) {
		t.Errorf("TitleMainSpec bad kind: %v", err)
	}
}

func TestTitleFinalPathsAreTheOnesPythonMarksFinal(t *testing.T) {
	for _, path := range []string{"/api/v1/metadata/movie/501?region=US", "/api/v1/metadata/show/601?region=US",
		"/api/v1/metadata/show/601/seasons/0", "/api/v1/metadata/show/601/seasons/1", "/api/v1/metadata/show/601/seasons/999",
		"/api/v1/metadata/show/123456789012345678/seasons/12"} {
		if !TitleFinal(path) {
			t.Errorf("%q is final in Python: a 404 or 400 is Missing", path)
		}
	}
	for _, path := range []string{"", "/api/v1/extras/movie/501", "/api/v1/metadata/movie/501/more-from",
		"/api/v1/metadata/movie/501/reviews", "/api/v1/metadata/movie/501", "/api/v1/metadata/movie/501?region=GB", "/api/v1/metadata/movie/501?region=UK", "/api/v1/metadata/movie/501?region=U",
		"/api/v1/metadata/movie/501?region=US&x=1", "/api/v1/metadata/movie/501?region=US\n", "/api/v1/metadata/person/5?region=US",
		"/api/v1/metadata/show/601/seasons/01", "/api/v1/metadata/show/601/seasons/1000", "/api/v1/metadata/movie/5/seasons/1",
		"/api/v1/titles/71", "/api/v1/titles/72/episodes?season=1&files=1", "/api/v1/people/1?role=actor&sort=popular&page_size=24&page=1",
		"/api/v1/metadata/show/0/seasons/1", "/api/v1/metadata/show/601/seasons/1/"} {
		if TitleFinal(path) {
			t.Errorf("%q is not final in Python", path)
		}
	}
}
