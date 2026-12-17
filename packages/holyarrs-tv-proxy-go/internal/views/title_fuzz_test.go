package views

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func ttlFuzzSeeds(f *testing.F) {
	for _, name := range []string{"movie", "show", "library_movie", "library_show", "episodes", "season", "extras", "more_from", "reviews", "people"} {
		body, err := os.ReadFile(filepath.Join("testdata", "title", name+".json"))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(body, uint16(0))
	}
	f.Add([]byte(`{"hidden":true}`), uint16(300))
	f.Add([]byte(`[1,"a",null,{"people":[{"id":"1","role":"actor"}]}]`), uint16(50))
}

// ttlFuzzCheck is what holds for any answer: it fits, decodes, and holds nothing private.
func ttlFuzzCheck(t *testing.T, body []byte, err error, limit int) {
	t.Helper()
	if err != nil {
		if !errors.Is(err, ErrMissing) && !errors.Is(err, ErrUnavailable) {
			t.Fatalf("unexpected error %v", err)
		}
		if strings.Contains(err.Error(), "SENT") {
			t.Fatalf("error echoes input: %v", err)
		}
		return
	}
	if len(body) > limit {
		t.Fatalf("body %d over limit %d", len(body), limit)
	}
	if _, derr := Decode(body); derr != nil {
		t.Fatalf("body does not decode: %v", derr)
	}
	for _, bad := range []string{"folder_path", "RelativePath", "ReleaseName", "trailer_key", "youtube"} {
		if strings.Contains(string(body), bad) {
			t.Fatalf("body holds %q", bad)
		}
	}
}

func FuzzTitlePage(f *testing.F) {
	ttlFuzzSeeds(f)
	f.Fuzz(func(t *testing.T, data []byte, cut uint16) {
		v, err := Decode(data)
		if err != nil {
			return
		}
		raws := ttlRoutes(t)
		for path := range raws {
			raws[path] = v
		}
		raws[ttlMoviePath] = v
		if m, ok := v.(map[string]any); ok { // keep the page asking for its second call
			m2 := map[string]any{}
			for k, x := range m {
				m2[k] = x
			}
			raws["/api/v1/people/1?role=actor&sort=popular&page_size=24&page=1"], raws["/api/v1/titles/71"] = v, v
		}
		fake := ttlNewFake(raws)
		limit := TitleBytes
		if cut != 0 {
			limit = 8192 + int(cut)*16 // above the one-item floor, which Python's fit also returns over any smaller limit
		}
		_, body, perr := titleWithin("movie", "501", ttlLabel(), fake.load, limit)
		ttlFuzzCheck(t, body, perr, limit)
	})
}

func FuzzSeasonPage(f *testing.F) {
	ttlFuzzSeeds(f)
	f.Fuzz(func(t *testing.T, data []byte, cut uint16) {
		v, err := Decode(data)
		if err != nil {
			return
		}
		raws := ttlRoutes(t)
		raws[ttlSeasonURL], raws[ttlFilesURL] = v, v
		fake := ttlNewFake(raws)
		limit := SeasonBytes
		if cut != 0 {
			limit = int(cut) * 16
		}
		_, body, perr := seasonWithin("601", "1", ttlLabel(), fake.load, limit)
		ttlFuzzCheck(t, body, perr, limit)
	})
}

func FuzzTitleBoundary(f *testing.F) {
	f.Add("movie", "501", "1")
	f.Add("film", "0", "-1")
	f.Fuzz(func(t *testing.T, kind, ident, season string) {
		hole := func([]Spec) map[string]Part { return nil }
		if _, _, err := TitlePage(kind, ident, ttlLabel(), hole); err == nil {
			t.Fatal("a hole answered")
		}
		if _, _, err := SeasonPage(ident, season, ttlLabel(), hole); err == nil {
			t.Fatal("a hole answered")
		}
	})
}
