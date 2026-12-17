package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"holyarrs-tv-proxy-go/internal/media/transport"
)

var secrets = []string{"SENTINELSIG", "googlevideo", streamToken, "203.0.113", "seg/48", "api/v1"}

func leaks(t testing.TB, what, s string) {
	t.Helper()
	for _, bad := range secrets {
		if strings.Contains(s, bad) {
			t.Errorf("%s leaks %q: %s", what, bad, s)
		}
	}
}

func TestNothingPrivatePrints(t *testing.T) {
	f := newFixture(t)
	r := f.relay()
	tok := f.hlsToken(r)
	f.mp4.respond = func(context.Context, string, string) (*transport.Response, error) {
		resp, _ := mp4Answer("x")
		return resp, nil
	}
	m, err := r.MP4(context.Background(), tok, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	a, _ := r.HLS(context.Background(), tok, "v.m3u8", nil)
	for _, v := range []any{r, *r, m, a, f.config()} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x"} {
			leaks(t, fmt.Sprintf("%T %s", v, verb), fmt.Sprintf(verb, v))
		}
	}
	if b, err := json.Marshal(m); err == nil {
		leaks(t, "json media", string(b))
	}
	leaks(t, "playlist", string(a.Playlist))
}

// A failing dependency's error text never reaches the relay's error.
func TestDependencyErrorsAreDropped(t *testing.T) {
	f := newFixture(t)
	r := f.relay()
	tok := f.hlsToken(r)
	secret := fmt.Errorf("GET %s%s: SENTINELSIG 203.0.113.7", root, "seg/48")
	f.lists.hook = func(context.Context, string) error { return secret }
	_, err := r.HLS(context.Background(), tok, "v.m3u8", nil)
	leaks(t, "playlist error", err.Error())
	f.mp4.respond = func(context.Context, string, string) (*transport.Response, error) { return nil, secret }
	_, err = r.MP4(context.Background(), tok, nil)
	leaks(t, "mp4 error", err.Error())
	_, err = r.OfferV2(context.Background(), "show:3", loader(nil, secret))
	leaks(t, "preview error", err.Error())
}
