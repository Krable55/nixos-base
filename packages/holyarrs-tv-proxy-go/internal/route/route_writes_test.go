package route

import (
	"reflect"
	"testing"
)

// actions.v2, request.v2 and releases.v2 write routes: exact POST targets under the pairing.v2
// write rules, never kept, readable by Origin null. Near misses keep the Post family so the
// server answers 405 or 400 by the write rules instead of a read 404.
func TestClassifyWriteRoutes(t *testing.T) {
	cases := []struct {
		uri  string
		kind Kind
	}{
		{"/tv/v2/downloads/action", KindDownloadAction},
		{"/tv/v2/request", KindRequestWrite},
		{"/tv/v2/releases/search", KindReleaseSearch},
		{"/tv/v2/releases/pick", KindReleasePick},
		{"/tv/v2/releases/never", KindReleaseNever},
		{"/tv/v2/releases/block-group", KindReleaseBlock},
		{"/tv/v2/title/follow", KindTitleFollow},
		{"/tv/v2/title/hide", KindTitleHide},
		{"/tv/v2/title/delete", KindTitleDelete},
	}
	for _, c := range cases {
		got := Classify(c.uri)
		if got.Kind != c.kind || got.Status != 200 || !got.Post || got.Phone || !got.NoStore || !got.CORSPath || got.Args != nil {
			t.Errorf("Classify(%q) = %+v, want kind %v, 200, Post, no-store, CORS", c.uri, got, c.kind)
		}
		for _, near := range []string{c.uri + "?", c.uri + "?x=1", c.uri + "/", c.uri + "#f", c.uri + "/?a"} {
			got := Classify(near)
			if got.Kind != KindRefused || got.Status != 400 || !got.Post || !got.NoStore || !got.CORSPath {
				t.Errorf("Classify(%q) = %+v, want a Post 400 refusal", near, got)
			}
		}
	}
	// Other paths under the same prefixes are not write routes.
	for _, uri := range []string{"/tv/v2/downloads/actions", "/tv/v2/title/follows", "/tv/v2/releases/picks",
		"/tv/v2/releases/block", "/tv/v2/title/delete/x", "/tv/v2/downloads/action/x"} {
		if got := Classify(uri); got.Post || got.Status != 404 {
			t.Errorf("Classify(%q) = %+v, want a read 404", uri, got)
		}
	}
}

// actions.v2 GET /tv/v2/title-actions/{movie|show}:{tmdb}: an exact read, never kept, Origin null.
func TestClassifyTitleActions(t *testing.T) {
	for _, c := range []struct {
		uri  string
		args []string
	}{
		{"/tv/v2/title-actions/movie:438631", []string{"movie", "438631"}},
		{"/tv/v2/title-actions/show:999999999999", []string{"show", "999999999999"}},
	} {
		got := Classify(c.uri)
		if got.Kind != KindTitleActions || !reflect.DeepEqual(got.Args, c.args) || got.Status != 200 || !got.NoStore ||
			!got.CORSPath || got.Post {
			t.Errorf("Classify(%q) = %+v", c.uri, got)
		}
	}
	for _, c := range []struct {
		uri    string
		status int
	}{
		{"/tv/v2/title-actions/movie:438631?x", 400},
		{"/tv/v2/title-actions/movie:438631/", 404},
		{"/tv/v2/title-actions/movie:0", 404},
		{"/tv/v2/title-actions/movie:1234567890123", 404},
		{"/tv/v2/title-actions/person:1", 404},
	} {
		if got := Classify(c.uri); got.Kind != KindRefused || got.Status != c.status || !got.NoStore {
			t.Errorf("Classify(%q) = %+v, want refused %d", c.uri, got, c.status)
		}
	}
}
