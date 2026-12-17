package route

import (
	"reflect"
	"testing"
)

// request.v2 and releases.v2 read routes: exact targets, no query, no-store, readable by Origin null.
func TestClassifyWriteRolloutReads(t *testing.T) {
	cases := []struct {
		uri  string
		kind Kind
		args []string
	}{
		{"/tv/v2/request/movie:438631", KindRequest, []string{"movie", "438631"}},
		{"/tv/v2/request/show:90228", KindRequest, []string{"show", "90228"}},
		{"/tv/v2/request/movie:999999999999", KindRequest, []string{"movie", "999999999999"}},
		{"/tv/v2/releases/movie:438631", KindReleases, []string{"movie:438631", "movie", "438631", "", ""}},
		{"/tv/v2/releases/show:90228/season/0", KindReleases, []string{"show:90228/season/0", "show", "90228", "0", ""}},
		{"/tv/v2/releases/show:90228/season/12/episode/3", KindReleases,
			[]string{"show:90228/season/12/episode/3", "show", "90228", "12", "3"}},
		{"/tv/v2/releases/download/dl-4d5e6f708192a3b4", KindReleases,
			[]string{"download/dl-4d5e6f708192a3b4", "download", "dl-4d5e6f708192a3b4", "", ""}},
	}
	for _, c := range cases {
		got := Classify(c.uri)
		if got.Kind != c.kind || !reflect.DeepEqual(got.Args, c.args) || got.Status != 200 || !got.NoStore ||
			!got.CORSPath || got.Post || got.Phone {
			t.Errorf("Classify(%q) = %+v, want kind %v args %q, 200, no-store, CORS", c.uri, got, c.kind, c.args)
		}
	}
}

func TestClassifyWriteRolloutReadRefusals(t *testing.T) {
	cases := []struct {
		uri    string
		status int
	}{
		{"/tv/v2/request/movie:438631?x=1", 400},
		{"/tv/v2/request/movie:438631/", 404},
		{"/tv/v2/request/movie:0", 404},
		{"/tv/v2/request/movie:0438631", 404},
		{"/tv/v2/request/movie:1234567890123", 404},
		{"/tv/v2/request/person:5", 404},
		{"/tv/v2/request/movie%3A438631", 404},
		{"/tv/v2/releases/show:90228", 404}, // no whole-show scope
		{"/tv/v2/releases/show:90228/season/1000", 404},
		{"/tv/v2/releases/show:90228/season/01", 404},
		{"/tv/v2/releases/show:90228/season/1/episode/0", 404},
		{"/tv/v2/releases/show:90228/season/1/episode/10000", 404},
		{"/tv/v2/releases/download/dl-4D5E6F708192A3B4", 404},
		{"/tv/v2/releases/download/dl-4d5e6f708192a3b", 404},
		{"/tv/v2/releases/download/4242", 404},
		{"/tv/v2/releases/movie:438631?limit=5", 400},
	}
	for _, c := range cases {
		got := Classify(c.uri)
		if got.Kind != KindRefused || got.Status != c.status {
			t.Errorf("Classify(%q) = %+v, want refused %d", c.uri, got, c.status)
		}
	}
}
