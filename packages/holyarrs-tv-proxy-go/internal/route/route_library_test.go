package route

import (
	"reflect"
	"strings"
	"testing"
)

const libID = "0123456789abcdef0123456789abcdef"

// library.v2 "Requests": exact GET targets, no-store, readable by Origin null.
func TestClassifyLibrary(t *testing.T) {
	cases := []struct {
		uri  string
		kind Kind
		args []string
	}{
		{"/tv/v2/library?type=movies", KindLibrary, []string{"movies"}},
		{"/tv/v2/library/item/" + libID, KindLibraryItem, []string{libID}},
	}
	for _, c := range cases {
		want := Result{Kind: c.kind, Args: c.args, Status: 200, NoStore: true, CORSPath: true}
		if got := Classify(c.uri); !reflect.DeepEqual(got, want) {
			t.Errorf("Classify(%q) = %+v, want %+v", c.uri, got, want)
		}
	}
}

// Every refusal carries the same flags as the answer.
func TestClassifyLibraryRefusals(t *testing.T) {
	item := "/tv/v2/library/item/"
	cases := []struct {
		uri    string
		status int
	}{
		// A wrong, extra or reordered query.
		{"/tv/v2/library?", 400},
		{"/tv/v2/library?type=", 400},
		{"/tv/v2/library?type=all", 400}, // L1
		{"/tv/v2/library?type=shows", 400},
		{"/tv/v2/library?type=MOVIES", 400},
		{"/tv/v2/library?type=movies&x=1", 400},
		{"/tv/v2/library?x=1&type=movies", 400},
		{"/tv/v2/library?type=movies&type=movies", 400},
		{"/tv/v2/library?type=movies/", 400},
		{"/tv/v2/library?type=movies#f", 400},
		{"/tv/v2/library?type=movies\n", 400},
		{"/tv/v2/library?type=%6dovies", 400},
		{item + libID + "?", 400},
		{item + libID + "?x=1", 400},
		// No query, another id shape, a trailing slash.
		{"/tv/v2/library", 404},
		{"/tv/v2/library/", 404},
		{"/tv/v2/library/item", 404},
		{item, 404},
		{item + libID + "/", 404},
		{item + libID[:31], 404},
		{item + libID + "0", 404},
		{item + strings.ToUpper(libID), 404},
		{item + "01234567-89ab-cdef-0123-456789abcdef", 404},
		{item + libID[:31] + "g", 404},
		{item + "%30" + libID[1:], 404},
		{item + libID + "\n", 404},
		{item + "../" + libID, 404},
	}
	for _, c := range cases {
		want := Result{Kind: KindRefused, Status: c.status, NoStore: true, CORSPath: true}
		if got := Classify(c.uri); !reflect.DeepEqual(got, want) {
			t.Errorf("Classify(%q) = %+v, want %+v", c.uri, got, want)
		}
	}
}

// library.v2 "Art path"; the flags are those of every other artwork path.
func TestClassifyLibraryArtwork(t *testing.T) {
	for _, size := range []string{"w342", "w1280"} {
		for _, tag := range []string{"a", "A1_-z", strings.Repeat("f", 64)} {
			uri := "/img/l/" + size + "/" + libID + "/" + tag
			want := Result{Kind: KindArtworkLibrary, Args: []string{size, libID, tag}, Status: 200}
			if got := Classify(uri); !reflect.DeepEqual(got, want) {
				t.Errorf("Classify(%q) = %+v, want %+v", uri, got, want)
			}
		}
	}
	cases := []struct {
		uri    string
		status int
	}{
		{"/img/l/w500/" + libID + "/a", 404},
		{"/img/l/original/" + libID + "/a", 404},
		{"/img/l/w342/" + strings.ToUpper(libID) + "/a", 404},
		{"/img/l/w342/" + libID[1:] + "/a", 404},
		{"/img/l/w342/" + libID, 404},
		{"/img/l/w342/" + libID + "/", 404},
		{"/img/l/w342/" + libID + "/a/", 404},
		{"/img/l/w342/" + libID + "/a.jpg", 404},
		{"/img/l/w342/" + libID + "/" + strings.Repeat("f", 65), 404},
		{"/img/l/w342/" + libID + "/a?tag=b", 400},
	}
	for _, c := range cases {
		want := Result{Kind: KindRefused, Status: c.status}
		if got := Classify(c.uri); !reflect.DeepEqual(got, want) {
			t.Errorf("Classify(%q) = %+v, want %+v", c.uri, got, want)
		}
	}
}

// The library rules claim their own paths only: a neighbour keeps its full earlier result.
func TestLibraryLeavesNeighboursAlone(t *testing.T) {
	cases := []struct {
		uri  string
		want Result
	}{
		{"/tv/v2/libraryx", Result{Status: 404}},
		{"/tv/v2/library-item/" + libID, Result{Status: 404}},
		{"/tv/v2/librar?type=movies", Result{Status: 400}},
		{"/tv/v1/library?type=movies", Result{Status: 400}},
		{"/tv/v2/search?type=people", Result{Kind: KindSearch, Args: []string{"people", ""}, Status: 200, NoStore: true, CORSPath: true}},
		{"/tv/v2/home?type=movies", Result{Kind: KindHome, Args: []string{"movies"}, Status: 200, CORSPath: true}},
		{"/img/t/w342/" + libID + ".jpg", Result{Kind: KindArtworkTMDB, Args: []string{"w342", libID + ".jpg"}, Status: 200}},
		{"/img/c/" + libID + ".jpg", Result{Kind: KindArtworkCache, Args: []string{libID + ".jpg"}, Status: 200}},
	}
	for _, c := range cases {
		if got := Classify(c.uri); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Classify(%q) = %+v, want %+v", c.uri, got, c.want)
		}
	}
}
