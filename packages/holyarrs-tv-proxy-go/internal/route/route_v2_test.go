package route

import (
	"reflect"
	"testing"
)

func TestClassifyV2JSONRoutes(t *testing.T) {
	cases := []struct {
		uri  string
		kind Kind
		args []string
	}{
		{"/tv/v2/home?type=all", KindHome, []string{"all"}},
		{"/tv/v2/home?type=movies", KindHome, []string{"movies"}},
		{"/tv/v2/home?type=shows", KindHome, []string{"shows"}},
		{"/tv/v2/home/rows?type=all&page=1", KindHomePage, []string{"all", "1"}},
		{"/tv/v2/home/rows?type=shows&page=5", KindHomePage, []string{"shows", "5"}},
		{"/tv/v2/browse?type=all&cat=top-10", KindBrowse, []string{"all", "top-10", ""}},
		{"/tv/v2/browse?type=movies&genre=18", KindBrowse, []string{"movies", "", "18"}},
		{"/tv/v2/browse/section?type=all&section=genres", KindSection, []string{"all", "genres"}},
		{"/tv/v2/browse/section?type=shows&section=collections", KindSection, []string{"shows", "collections"}},
		{"/tv/v2/new?type=all", KindNew, []string{"all"}},
		{"/tv/v2/new/rows?type=movies&page=3", KindNewPage, []string{"movies", "3"}},
		{"/tv/v2/downloads?type=shows", KindDownloads, []string{"shows"}},
		{"/tv/v2/search?type=people", KindSearch, []string{"people", ""}},
		{"/tv/v2/search?type=all&q=ab", KindSearch, []string{"all", "ab"}},
		{"/tv/v2/search?type=people&q=%E2%98%83", KindSearch, []string{"people", "%E2%98%83"}},
		{"/tv/v2/title/movie:603", KindTitle, []string{"movie", "603"}},
		{"/tv/v2/title/show:1399", KindTitle, []string{"show", "1399"}},
		{"/tv/v2/title/show:1399/season/0", KindSeason, []string{"1399", "0"}},
		{"/tv/v2/title/show:1399/season/100", KindSeason, []string{"1399", "100"}},
	}
	for _, c := range cases {
		got := Classify(c.uri)
		if got.Kind != c.kind || !reflect.DeepEqual(got.Args, c.args) || got.Status != 200 {
			t.Errorf("Classify(%q) = %+v, want kind %v args %q status 200", c.uri, got, c.kind, c.args)
		}
	}
}

func TestClassifyV2RejectsNearMisses(t *testing.T) {
	// Each is a raw target that must not route to a view. status is the refusal.
	cases := []struct {
		uri    string
		status int
	}{
		{"/tv/v2/home?type=all&x=1", 400},
		{"/tv/v2/home?type=ALL", 400},
		{"/tv/v2/home?type=all#f", 400},
		{"/tv/v2/home?", 400},
		{"/tv/v2/home", 404},
		{"/tv/v2/home/rows?type=all&page=0", 400},
		{"/tv/v2/home/rows?type=all&page=6", 400},
		{"/tv/v2/home/rows?page=1&type=all", 400},
		{"/tv/v2/home/rows?type=all&page=01", 400},
		{"/tv/v2/browse?type=all&cat=UP", 400},
		{"/tv/v2/browse?type=all&genre=0", 400},
		{"/tv/v2/browse?type=all&genre=1234567", 400},
		{"/tv/v2/browse?type=all&cat=a&genre=1", 400},
		{"/tv/v2/browse/section?type=all&section=nope", 400},
		{"/tv/v2/downloads?type=all&type=all", 400},
		{"/tv/v2/search?type=all", 400},
		{"/tv/v2/search?type=all&q=a", 400},
		{"/tv/v2/search?type=all&q=a+b", 400},
		{"/tv/v2/search?type=all&q=a%2", 400},
		{"/tv/v2/search?type=all&q=a b", 400},
		{"/tv/v2/search?q=ab&type=all", 400},
		{"/tv/v2/search", 404},
		{"/tv/v2/title/movie:0", 404},
		{"/tv/v2/title/movie:603?x=1", 400},
		{"/tv/v2/title/show:1/season/1000", 404},
		{"/tv/v2/title/show:1/season/01", 404},
		{"/tv/v2/title/movie:603/season/1", 404},
	}
	for _, c := range cases {
		got := Classify(c.uri)
		if got.Kind != KindRefused || got.Status != c.status {
			t.Errorf("Classify(%q) = %+v, want refused status %d", c.uri, got, c.status)
		}
	}
}

func TestSearchTermLengthBounds(t *testing.T) {
	long := func(n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = 'a'
		}
		return string(b)
	}
	if got := Classify("/tv/v2/search?type=all&q=" + long(576)); got.Kind != KindSearch {
		t.Errorf("576 characters should route, got %+v", got)
	}
	if got := Classify("/tv/v2/search?type=all&q=" + long(577)); got.Status != 400 {
		t.Errorf("577 characters should be 400, got %+v", got)
	}
	escapes := ""
	for i := 0; i < 576; i++ {
		escapes += "%41"
	}
	if got := Classify("/tv/v2/search?type=all&q=" + escapes); got.Kind != KindSearch {
		t.Errorf("576 escapes should route, got %+v", got)
	}
	if got := Classify("/tv/v2/search?type=all&q=" + escapes + "%41"); got.Status != 400 {
		t.Errorf("577 escapes should be 400, got %+v", got)
	}
}
