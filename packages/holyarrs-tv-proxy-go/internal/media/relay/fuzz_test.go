package relay

import (
	"context"
	"errors"
	"strings"
	"testing"

	"holyarrs-tv-proxy-go/internal/media/transport"
)

var allowedStatus = map[int]bool{0: true, 404: true, 416: true, 429: true, 502: true}

// Any local name and Range value: no panic, a known status, and an upstream open only for a
// segment the server-side playlist holds, at the path that playlist gives.
func FuzzHLSRoute(f *testing.F) {
	for _, s := range []string{"m.m3u8", "v.m3u8", "a.m3u8", "v/0", "a/i", "v/23", "v/9999", "../x", "v/0\x00", "v/-1", "v/1e3", ""} {
		f.Add(s, "bytes=0-")
	}
	f.Add("v/1", "bytes=-5")
	f.Add("a/2", "bytes=1-0")
	f.Fuzz(func(t *testing.T, name, rng string) {
		fx := newFixture(t)
		r := fx.relay()
		tok := fx.hlsToken(r)
		playlistOf(t, r, tok, "v.m3u8")
		playlistOf(t, r, tok, "a.m3u8")
		fx.segs.respond = func(_ context.Context, path, _ string) (*transport.Response, error) {
			if !strings.HasPrefix(path, root) || strings.Contains(path, "..") {
				t.Errorf("unconfined path %q", path)
			}
			return response(200, map[string]string{"Content-Type": "video/mp2t"}, newBody([]byte("G"))), nil
		}
		var ranges []string
		if rng != "" {
			ranges = []string{rng}
		}
		a, err := r.HLS(context.Background(), tok, name, ranges)
		if err != nil {
			var e *Error
			if !errors.As(err, &e) || !allowedStatus[e.Status()] {
				t.Fatalf("%q %q: %v", name, rng, err)
			}
			if fx.segs.count() > 0 && e.Status() == 404 {
				t.Fatalf("opened upstream for a refused name %q", name)
			}
		} else if a.Media != nil {
			a.Media.Close()
		}
		if r.segSlots.InUse()+r.manifestSlots.InUse() != 0 {
			t.Fatal("slot held")
		}
	})
}

// Any upstream preview body: no panic, 404/503 or a well-formed answer.
func FuzzPreviewBody(f *testing.F) {
	f.Add([]byte(`{"type":"mp4","url":"` + videoURL + `","expires_at":"2027-01-15T08:00:00Z"}`))
	f.Add([]byte(`{"type":"hls","proxy_url":"` + masterPath + `","expires_at":"2027-01-15T08:00:00Z"}`))
	f.Add([]byte(`{"type":"hls","proxy_url":"` + masterPath + `","expires_at":"2027-01-15T08:00:00+02:00","width":1,"height":9}`))
	f.Add([]byte(`[[[[[[[[`))
	f.Add([]byte(`{"type":NaN}`))
	f.Fuzz(func(t *testing.T, body []byte) {
		fx := newFixture(t)
		r := fx.relay()
		for _, v2 := range []bool{false, true} {
			var err error
			var n int
			if v2 {
				var got V2
				got, err = r.OfferV2(context.Background(), "movie:1", loader(body, nil))
				n = len(got.Sources)
			} else {
				var got V1
				got, err = r.ResolveV1(context.Background(), "movie:1", loader(body, nil))
				if err == nil {
					n = 1
					if !strings.HasPrefix(got.URL, MediaPrefix) || got.ExpiresIn <= 0 {
						t.Fatalf("v1 %+v", got)
					}
				}
			}
			if err != nil {
				if s := statusOf(t, err); s != 404 && s != 503 {
					t.Fatalf("status %d", s)
				}
			} else if n == 0 {
				t.Fatal("an answer with no source")
			}
		}
	})
}
