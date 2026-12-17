package server

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"holyarrs-tv-proxy-go/internal/views"
)

// Slice 4: catalog dispatch, health and artwork (G2, G3).

func v1Body(ids ...int) string {
	s := `{"items":[`
	for i, id := range ids {
		if i > 0 {
			s += ","
		}
		s += fmt.Sprintf(`{"tmdb_id":"%d","kind":"movie","name":"Movie %d","overview":"o","backdrop":"/api/v1/artwork/b%d.jpg"}`, id, id, id)
	}
	return s + "]}"
}

func viewFixture(t *testing.T, rel string, set map[string]any) string {
	t.Helper()
	b, err := os.ReadFile("../views/testdata/" + rel)
	if err != nil {
		t.Fatal(err)
	}
	if set == nil {
		return string(b)
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	for k, x := range set {
		v[k] = x
	}
	out, _ := json.Marshal(v)
	return string(out)
}

func wantNames(t *testing.T, where string, got *resp, want string) {
	t.Helper()
	if a, b := strings.Join(sortedCopy(headerNames(got.head)), " "), strings.Join(sortedCopy(strings.Fields(want)), " "); a != b {
		t.Errorf("%s: header names %q, want %q", where, a, b)
	}
}

const jsonNames = "Content-Type Content-Length X-Content-Type-Options"

func TestCatalogDispatch(t *testing.T) {
	r := newRig(t)
	r.up.set("/api/v1/discover?row=trending", answer{status: 200, body: v1Body(1, 2)})
	r.up.set("/api/v1/discover?row=popular", answer{status: 200, body: v1Body(2, 3)})
	got := r.get("/tv/v1/home", "Origin: null")
	if got.status != 200 || got.header.Get("Content-Type") != "application/json; charset=utf-8" {
		t.Fatalf("v1 home %d %q", got.status, got.body)
	}
	var v map[string]any
	if err := json.Unmarshal(got.body, &v); err != nil || v["source"] != "live" || v["schema_version"] != float64(1) {
		t.Fatalf("v1 home body %q", got.body)
	}
	wantNames(t, "v1 home", got, jsonNames+" Access-Control-Allow-Origin Vary")
	// A second request is served from the cache: no new upstream call.
	before := r.up.total()
	if again := r.get("/tv/v1/home"); again.status != 200 || r.up.total() != before {
		t.Fatalf("cached v1 home %d, calls %d -> %d", again.status, before, r.up.total())
	}
}

func TestCatalogErrors(t *testing.T) {
	r := newRig(t)
	got := r.get("/tv/v1/home")
	wantError(t, got, 503, general)
	wantNames(t, "503", got, jsonNames)
	// Browse of a category HolyArrs does not have: 404 (Absent).
	r.up.set("/api/v1/explore/browse/category?type=movies&id=nope", answer{status: 404})
	wantError(t, r.get("/tv/v2/browse?type=movies&cat=nope"), 404, general)
}

// G3: no-store iff route.NoStore or a new.v2 answer that is not kept.
func TestCatalogNoStore(t *testing.T) {
	r := newRig(t)
	p0, p1 := views.PopularSpec("all", 0), views.PopularSpec("all", 1)
	r.up.set(p0.Path, answer{status: 200, body: viewFixture(t, "new/page0.json", nil)})
	r.up.set(p1.Path, answer{status: 200, body: viewFixture(t, "new/page1.json", map[string]any{"building": true})})
	got := r.get("/tv/v2/new/rows?type=all&page=1", "Origin: null")
	if got.status != 200 || got.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("pending page: %d %v", got.status, got.header)
	}
	wantNames(t, "pending", got, jsonNames+" Cache-Control Access-Control-Allow-Origin Vary")
	r2 := newRig(t)
	r2.up.set(p0.Path, answer{status: 200, body: viewFixture(t, "new/page0.json", nil)})
	r2.up.set(p1.Path, answer{status: 200, body: viewFixture(t, "new/page1.json", nil)})
	if got := r2.get("/tv/v2/new/rows?type=all&page=1"); got.status != 200 || got.header.Get("Cache-Control") != "" {
		t.Fatalf("kept page: %d %v", got.status, got.header)
	}
	// Route no-store: a search refusal keeps no-store.
	if got := r2.get("/tv/v2/search?type=all&q=a"); got.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("search: %d %v", got.status, got.header)
	}
}

func TestHealthReady(t *testing.T) {
	r := newRig(t)
	if got := r.get("/healthz"); !sameJSON(got.body, []byte(healthBody(true))) {
		t.Fatalf("ready %q", got.body)
	}
	r.key.Store("")
	got := r.get("/healthz")
	if got.status != 200 || !sameJSON(got.body, []byte(healthBody(false))) {
		t.Fatalf("not ready %d %q", got.status, got.body)
	}
	wantNames(t, "health", got, jsonNames)
	r.key.Store(testKey)
}

func TestArtwork(t *testing.T) {
	r := newRig(t)
	r.up.set("/api/v1/artwork/tmdb/w92/abc.jpg", answer{status: 200, body: "JPEGDATA", ctype: "image/jpeg"})
	r.up.set("/api/v1/artwork/x.y.png", answer{status: 200, body: "PNG", ctype: "image/PNG; q=1"})
	r.up.set("/api/v1/artwork/gone.png", answer{status: 404})
	r.up.set("/api/v1/artwork/down.png", answer{status: 500})
	r.up.set("/api/v1/artwork/html.png", answer{status: 200, body: "<html>", ctype: "text/html"})
	r.up.set("/api/v1/artwork/auth.png", answer{status: 401})
	got := r.get("/img/t/w92/abc.jpg", "Origin: null")
	if got.status != 200 || string(got.body) != "JPEGDATA" || got.header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("tmdb art %d %q %v", got.status, got.body, got.header)
	}
	wantNames(t, "art", got, jsonNames) // not a CORS path: no ACAO even with Origin null
	got = r.get("/img/c/x.y.png")
	if got.status != 200 || string(got.body) != "PNG" || got.header.Get("Content-Type") != "image/png" {
		t.Fatalf("cache art %d %q %v", got.status, got.body, got.header)
	}
	wantError(t, r.get("/img/c/gone.png"), 404, general)
	wantError(t, r.get("/img/c/down.png"), 503, general)
	wantError(t, r.get("/img/c/html.png"), 503, general)
	wantError(t, r.get("/img/c/auth.png"), 503, general)
	for _, line := range []string{"WARNING upstream artwork: not_found", "WARNING upstream artwork: unavailable", "WARNING upstream artwork: auth"} {
		if !r.log.has(line) {
			t.Errorf("missing log %q in %q", line, r.log.all())
		}
	}
}
