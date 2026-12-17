package route

import (
	"reflect"
	"strings"
	"testing"
)

const tok = "AbCdEfGhIjKlMnOpQrStUvWxYz012345" // 32 token characters

func TestClassifyMediaAndArtwork(t *testing.T) {
	cases := []struct {
		uri  string
		kind Kind
		args []string
	}{
		{"/healthz", KindHealth, nil},
		{"/tv/v1/home", KindHomeV1, nil},
		{"/tv/v1/preview/movie:603", KindPreviewV1, []string{"movie", "603"}},
		{"/tv/v1/preview/show%3A1399", KindPreviewV1, []string{"show", "1399"}},
		{"/tv/v1/preview/show%3a1399", KindPreviewV1, []string{"show", "1399"}},
		{"/tv/v2/preview/movie:9999999999", KindPreviewV2, []string{"movie", "9999999999"}},
		{"/tv/v1/media/" + tok, KindMedia, []string{tok}},
		{"/tv/v1/hls/" + tok + "/m.m3u8", KindHLS, []string{tok, "m.m3u8"}},
		{"/tv/v1/hls/" + tok + "/v.m3u8", KindHLS, []string{tok, "v.m3u8"}},
		{"/tv/v1/hls/" + tok + "/a.m3u8", KindHLS, []string{tok, "a.m3u8"}},
		{"/tv/v1/hls/" + tok + "/v/i", KindHLS, []string{tok, "v/i"}},
		{"/tv/v1/hls/" + tok + "/a/0", KindHLS, []string{tok, "a/0"}},
		{"/tv/v1/hls/" + tok + "/v/9999", KindHLS, []string{tok, "v/9999"}},
		{"/img/t/w342/AbC_-9.jpg", KindArtworkTMDB, []string{"w342", "AbC_-9.jpg"}},
		{"/img/t/original/x.webp", KindArtworkTMDB, []string{"original", "x.webp"}},
		{"/img/t/h632/x.png", KindArtworkTMDB, []string{"h632", "x.png"}},
		{"/img/c/poster.1.2.jpeg", KindArtworkCache, []string{"poster.1.2.jpeg"}},
		{"/img/c/a.jpg", KindArtworkCache, []string{"a.jpg"}},
	}
	for _, c := range cases {
		got := Classify(c.uri)
		if got.Kind != c.kind || !reflect.DeepEqual(got.Args, c.args) || got.Status != 200 {
			t.Errorf("Classify(%q) = %+v, want kind %v args %q", c.uri, got, c.kind, c.args)
		}
	}
}

func TestClassifyMediaNearMissesAre404(t *testing.T) {
	cases := []string{
		"/tv/v1/preview/movie:0",
		"/tv/v1/preview/movie:10000000000",
		"/tv/v1/preview/movie%3",
		"/tv/v1/preview/movie:603/",
		"/tv/v1/media/" + tok[:31],
		"/tv/v1/media/" + tok + "0",
		"/tv/v1/media/" + tok + "/",
		"/tv/v1/hls/" + tok + "/v/10000",
		"/tv/v1/hls/" + tok + "/v/01",
		"/tv/v1/hls/" + tok + "/x.m3u8",
		"/tv/v1/hls/" + tok,
		"/img/t/w999/x.jpg",
		"/img/t/w342/x.gif",
		"/img/t/w342/" + strings.Repeat("a", 76) + ".jpg",
		"/img/c/a.b.c.d.e.jpg",
		"/img/c/.jpg",
		"/img/c/a.gif",
		"/healthz/",
		"/tv/v1/home/",
		"//healthz",
		"/",
		"",
		"*",
		"http://127.0.0.1/healthz",
	}
	for _, uri := range cases {
		if got := Classify(uri); got.Kind != KindRefused || got.Status != 404 {
			t.Errorf("Classify(%q) = %+v, want refused 404", uri, got)
		}
	}
}

func TestQueryOnBarePathsIsNotFoundBeforeOtherRefusals(t *testing.T) {
	cases := []struct {
		uri     string
		preview bool
	}{
		{"/tv/v1/preview/movie:603?", true},
		{"/tv/v2/preview/show:1?x=1", true},
		{"/tv/v2/preview/anything-else?x", true},
		{"/tv/v1/media/" + tok + "?", false},
		{"/tv/v1/media/?x", false},
		{"/tv/v1/hls/" + tok + "/m.m3u8?x=1", false},
	}
	for _, c := range cases {
		got := Classify(c.uri)
		if got.Kind != KindRefused || got.Status != 404 || got.PreviewShape != c.preview {
			t.Errorf("Classify(%q) = %+v, want refused 404 previewShape=%v", c.uri, got, c.preview)
		}
	}
}

func TestUnknownPreviewPathHasPreviewShapedNotFound(t *testing.T) {
	for _, uri := range []string{"/tv/v1/preview/nope", "/tv/v2/preview/", "/tv/v2/preview/movie:0"} {
		got := Classify(uri)
		if got.Kind != KindRefused || got.Status != 404 || !got.PreviewShape {
			t.Errorf("Classify(%q) = %+v, want preview-shaped 404", uri, got)
		}
	}
	if got := Classify("/nope"); got.PreviewShape {
		t.Errorf("non-preview 404 must not be preview-shaped: %+v", got)
	}
}

func TestNewSubtreeQueryIsNotFound(t *testing.T) {
	cases := []struct {
		uri    string
		status int
	}{
		{"/tv/v2/new/?type=all", 404},
		{"/tv/v2/new/other?type=all", 404},
		{"/tv/v2/new/rows/?type=all&page=1", 404},
		{"/tv/v2/new/rows?type=all", 400}, // exact path, bad query
		{"/tv/v2/new", 400},               // exact path, no query
		{"/tv/v2/new/rows", 400},
		{"/tv/v2/new?type=all&x=1", 400},
		{"/tv/v2/new/", 404}, // no query: falls through to not found
	}
	for _, c := range cases {
		if got := Classify(c.uri); got.Kind != KindRefused || got.Status != c.status {
			t.Errorf("Classify(%q) = %+v, want refused %d", c.uri, got, c.status)
		}
	}
}

func TestQueryOnOtherPathsIsBadRequest(t *testing.T) {
	for _, uri := range []string{"/healthz?x", "/tv/v1/home?x=1", "/img/t/w342/a.jpg?x", "/nope?x", "/?"} {
		if got := Classify(uri); got.Kind != KindRefused || got.Status != 400 {
			t.Errorf("Classify(%q) = %+v, want refused 400", uri, got)
		}
	}
}

func TestResponsePolicyFlags(t *testing.T) {
	cases := []struct {
		uri     string
		noStore bool
		cors    bool
	}{
		{"/healthz", false, true},
		{"/tv/v1/home", false, true},
		{"/tv/v2/home?type=all", false, true},
		{"/tv/v2/home/rows?type=all&page=1", false, true},
		{"/tv/v2/browse?type=all&cat=a", false, true},
		{"/tv/v2/browse/section?type=all&section=eras", false, true},
		{"/tv/v2/new?type=all", false, true},
		{"/tv/v2/new/rows?type=all&page=2", false, true},
		{"/tv/v2/downloads?type=all", true, true},
		{"/tv/v2/search?type=people", true, true},
		{"/tv/v2/search?type=all&q=ab", true, true},
		{"/tv/v2/title/movie:1", false, true},
		{"/tv/v2/title/show:1/season/1", false, true},
		{"/tv/v1/preview/movie:1", true, true},
		{"/tv/v2/preview/movie:1?x", true, true},
		{"/tv/v1/media/" + tok, true, false},
		{"/tv/v1/hls/" + tok + "/m.m3u8", true, false},
		{"/img/t/w342/a.jpg", false, false},
		{"/nope", false, false},
		{"/tv/v2/title/", false, true}, // CORS is by path prefix, as in the Python guard
	}
	for _, c := range cases {
		got := Classify(c.uri)
		if got.NoStore != c.noStore || got.CORSPath != c.cors {
			t.Errorf("Classify(%q) noStore=%v cors=%v, want %v %v", c.uri, got.NoStore, got.CORSPath, c.noStore, c.cors)
		}
	}
}
