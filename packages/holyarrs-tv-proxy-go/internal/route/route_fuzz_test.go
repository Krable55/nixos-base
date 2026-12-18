package route

import (
	"strings"
	"testing"
)

// queryKinds are the only kinds whose raw target may contain a "?".
var queryKinds = map[Kind]bool{
	KindHome: true, KindHomePage: true, KindBrowse: true, KindSection: true,
	KindNew: true, KindNewPage: true, KindDownloads: true, KindSearch: true, KindPairPage: true,
	KindLibrary: true,
}

var pairKinds = map[Kind]bool{KindPairStart: true, KindPairPoll: true, KindPairPage: true, KindPairApprove: true}

func FuzzClassify(f *testing.F) {
	seeds := []string{
		"/healthz", "/tv/v2/home?type=all", "/tv/v2/search?type=all&q=%E2%98%83",
		"/tv/v1/preview/movie%3A603", "/tv/v1/media/" + tok, "/tv/v1/hls/" + tok + "/v/1",
		"/img/c/a.jpg", "/tv/v2/new/?x", "/tv/v2/title/show:1/season/2", "//", "?", "",
		"/tv/v2/search?type=all&q=a%00b", "/tv/v2/home?type=all\n", "/tv/v2/home?type=all\x00",
		"/tv/v2/library?type=movies", "/tv/v2/library/item/" + libID, "/img/l/w342/" + libID + "/a1",
		"/tv/v2/pair/start", "/tv/v2/pair/poll/", "/pair?code=BKTRMWQZ", "/pair/approve", "/pair?code=BKTRMWQZ#",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		got := Classify(raw)
		if (got.Kind == KindRefused) != (got.Status != 200) {
			t.Fatalf("%q: kind %v with status %d", raw, got.Kind, got.Status)
		}
		if got.Post && got.Kind != KindRefused && got.Kind != KindPairStart && got.Kind != KindPairPoll &&
			got.Kind != KindPairApprove || got.Phone && got.Kind != KindRefused && got.Kind != KindPairPage &&
			got.Kind != KindPairApprove {
			t.Fatalf("%q: Post/Phone on %v", raw, got.Kind)
		}
		if got.Kind == KindRefused && got.Status != 400 && got.Status != 404 {
			t.Fatalf("%q: refusal status %d", raw, got.Status)
		}
		if got.Kind == KindRefused {
			return
		}
		// A routed target is visible ASCII only: no space, control byte or non-ASCII.
		for i := 0; i < len(raw); i++ {
			if raw[i] <= ' ' || raw[i] >= 0x7f {
				t.Fatalf("%q routed to %v with byte %#x", raw, got.Kind, raw[i])
			}
		}
		if strings.Contains(raw, "?") != queryKinds[got.Kind] {
			t.Fatalf("%q routed to %v: query presence does not match kind", raw, got.Kind)
		}
		if strings.Contains(raw, "#") || strings.Contains(raw, "+") {
			t.Fatalf("%q routed despite fragment or plus", raw)
		}
		if got.NoStore != (strings.HasPrefix(raw, "/tv/v1/media/") || strings.HasPrefix(raw, "/tv/v1/hls/") ||
			strings.Contains(raw, "/preview/") || got.Kind == KindSearch || got.Kind == KindDownloads ||
			got.Kind == KindLibrary || got.Kind == KindLibraryItem ||
			pairKinds[got.Kind]) {
			t.Fatalf("%q: noStore %v for %v", raw, got.NoStore, got.Kind)
		}
	})
}
