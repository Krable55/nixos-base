package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Slice 5: previews v1/v2 — detached context, v2 resolve bound, Preview table (G9).

func trailerJSON(t testing.TB, fields map[string]any) string {
	t.Helper()
	b, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mp4Trailer(t testing.TB) string {
	return trailerJSON(t, map[string]any{"type": "mp4", "url": videoURL, "audio": true,
		"expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
}

func hlsTrailer(t testing.TB) string {
	return trailerJSON(t, map[string]any{"type": "hls", "proxy_url": masterPath, "mp4_url": videoURL, "mp4_audio": true,
		"expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339), "width": 1280, "height": 720})
}

type previewV1 struct {
	SchemaVersion int `json:"schema_version"`
	Preview       struct {
		URL       string `json:"url"`
		ExpiresIn int64  `json:"expires_in"`
		Audio     bool   `json:"audio"`
	} `json:"preview"`
}

type previewV2 struct {
	SchemaVersion int `json:"schema_version"`
	Preview       struct {
		ExpiresIn int64            `json:"expires_in"`
		Sources   []map[string]any `json:"sources"`
	} `json:"preview"`
}

func TestPreviewV1(t *testing.T) {
	r := newRig(t)
	r.up.set(trailerPath, answer{status: 200, body: mp4Trailer(t)})
	got := r.get("/tv/v1/preview/movie:603", "Origin: null")
	var v previewV1
	if got.status != 200 || json.Unmarshal(got.body, &v) != nil || v.SchemaVersion != 1 ||
		!strings.HasPrefix(v.Preview.URL, "/tv/v1/media/") || len(v.Preview.URL) != len("/tv/v1/media/")+32 ||
		!v.Preview.Audio || v.Preview.ExpiresIn <= 0 || v.Preview.ExpiresIn > 3600 {
		t.Fatalf("v1 %d %q", got.status, got.body)
	}
	var raw map[string]map[string]any
	_ = json.Unmarshal(got.body, &raw)
	if len(raw["preview"]) != 3 {
		t.Fatalf("v1 preview fields %v", raw["preview"])
	}
	wantNames(t, "v1", got, jsonNames+" Cache-Control Access-Control-Allow-Origin Vary")
	if strings.Contains(string(got.body), "googlevideo") {
		t.Fatal("upstream URL in the answer")
	}
	// The escaped colon names the same title: the token is reused.
	again := r.get("/tv/v1/preview/movie%3a603")
	var w previewV1
	if json.Unmarshal(again.body, &w) != nil || w.Preview.URL != v.Preview.URL {
		t.Fatalf("escaped colon %q", again.body)
	}
}

func TestPreviewErrors(t *testing.T) {
	cases := []struct {
		status  int
		body    string
		want    int
		logWord string
	}{
		{404, "", 404, "not_found"},
		{403, "", 404, "auth"},
		{409, "", 404, "unavailable"},
		{401, "", 503, "auth"},
		{500, "", 503, "unavailable"},
		{429, "", 503, "rate_limited"},
		{200, `{"type":"mp4"}`, 503, "unavailable"},
		{200, `not json`, 503, "unavailable"},
	}
	for _, c := range cases {
		r := newRig(t)
		r.up.set(trailerPath, answer{status: c.status, body: c.body})
		for _, v := range []string{"v1", "v2"} {
			got := r.get("/tv/" + v + "/preview/movie:603")
			if got.status != c.want || !sameJSON(got.body, []byte(previewErr[c.want])) {
				t.Errorf("%s upstream %d %q: %d %q", v, c.status, c.body, got.status, got.body)
			}
		}
		if !r.log.has("WARNING upstream preview: " + c.logWord) {
			t.Errorf("upstream %d %q: logs %q", c.status, c.body, r.log.all())
		}
	}
}

func TestPreviewV2HLS(t *testing.T) {
	r := newRig(t)
	r.up.set("/api/v1/trailer/show/7", answer{status: 200, body: hlsTrailer(t)})
	r.up.set(masterPath, answer{status: 200, body: string(readFixture(t, "master")), ctype: "application/vnd.apple.mpegurl"})
	got := r.get("/tv/v2/preview/show:7", "Origin: null")
	var v previewV2
	if got.status != 200 || json.Unmarshal(got.body, &v) != nil || v.SchemaVersion != 2 || len(v.Preview.Sources) != 2 {
		t.Fatalf("v2 %d %q", got.status, got.body)
	}
	hls, mp4 := v.Preview.Sources[0], v.Preview.Sources[1]
	if hls["type"] != "hls" || !strings.HasSuffix(hls["url"].(string), "/m.m3u8") || hls["width"] == nil || hls["height"] == nil {
		t.Fatalf("hls source %v", hls)
	}
	if mp4["type"] != "mp4" || mp4["width"] != nil || mp4["height"] != nil || len(mp4) != 3 {
		t.Fatalf("mp4 source %v", mp4)
	}
	if r.up.count(masterPath) != 1 {
		t.Fatalf("master reads %d", r.up.count(masterPath))
	}
	wantNames(t, "v2", got, jsonNames+" Cache-Control Access-Control-Allow-Origin Vary")
}

// G9: a hanging upstream on v2 answers 503 Preview at ResolveV2 (scaled: 500 ms ± 300 ms).
func TestPreviewV2Deadline(t *testing.T) {
	r := newRig(t, func(c *Config) { c.Timeouts.ResolveV2 = 500 * time.Millisecond })
	hold := make(chan struct{})
	defer close(hold)
	r.up.set(trailerPath, answer{hold: hold})
	start := time.Now()
	got := r.get("/tv/v2/preview/movie:603")
	d := time.Since(start)
	wantError(t, got, 503, previewErr)
	if d < 400*time.Millisecond || d > 800*time.Millisecond {
		t.Fatalf("answered after %v, want 500ms ± 300ms", d)
	}
	if !r.log.has("WARNING upstream preview: timeout") {
		t.Fatalf("logs %q", r.log.all())
	}
}

// G9: the TV leaving during a v1 resolve does not stop it: the token is still held.
func TestPreviewDetached(t *testing.T) {
	r := newRig(t)
	hold := make(chan struct{})
	r.up.starts = make(chan string, 1)
	r.up.done = make(chan string, 1)
	r.up.set(trailerPath, answer{status: 200, body: mp4Trailer(t), hold: hold})
	c := r.dial()
	if _, err := c.Write([]byte(r.request("GET", "/tv/v1/preview/movie:603"))); err != nil {
		t.Fatal(err)
	}
	select {
	case <-r.up.starts:
	case <-time.After(5 * time.Second):
		t.Fatal("no upstream call")
	}
	c.Close()
	time.Sleep(100 * time.Millisecond) // the server sees the hang-up
	close(hold)
	select {
	case <-r.up.done:
	case <-time.After(5 * time.Second):
		t.Fatal("upstream call did not finish")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, ok := r.srv.tokens.Reusable("movie:603"); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("token not held after the TV left")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
