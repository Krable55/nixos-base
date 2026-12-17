package relay

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/upstream"
)

func statusOf(t testing.TB, err error) int {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("error %v is not *Error", err)
	}
	return e.Status()
}

func TestResolveV1IssuesToken(t *testing.T) {
	f := newFixture(t)
	r := f.relay()
	got, err := r.ResolveV1(context.Background(), "movie:603", loader(previewBody(t, mp4Fields(nil)), nil))
	if err != nil {
		t.Fatal(err)
	}
	tok := strings.TrimPrefix(got.URL, "/tv/v1/media/")
	if len(tok) != 32 || tok == got.URL || !got.Audio || got.ExpiresIn != 1200 {
		t.Fatalf("got %+v", got)
	}
	e, ok := f.table.Get(tok)
	if !ok || e.URL() != videoURL || e.Title() != "movie:603" {
		t.Fatal("the token stands for the upstream URL")
	}
	again, err := r.ResolveV1(context.Background(), "movie:603", loader(previewBody(t, mp4Fields(nil)), nil))
	if err != nil || again.URL != got.URL {
		t.Fatalf("a live token is reused: %+v %v", again, err)
	}
	// Expiry closer than Lifetime+Margin shortens the life: 25 minutes - 10 = 15.
	other, err := r.ResolveV1(context.Background(), "show:9",
		loader(previewBody(t, mp4Fields(map[string]any{"expires_at": stamp(25 * time.Minute), "audio": nil})), nil))
	if err != nil || other.ExpiresIn != 900 || other.Audio || other.URL == got.URL {
		t.Fatalf("other title: %+v %v", other, err)
	}
	if _, ok := f.table.Get(tok); ok {
		t.Fatal("a new title revokes the older token")
	}
}

func TestResolveV1Refusals(t *testing.T) {
	cases := []struct {
		name   string
		body   []byte
		err    error
		status int
	}{
		{"upstream 404", nil, &upstream.Error{Kind: upstream.KindNotFound, Status: 404}, 404},
		{"upstream 403", nil, &upstream.Error{Kind: upstream.KindAuth, Status: 403}, 404},
		{"upstream 409", nil, &upstream.Error{Kind: upstream.KindUnavailable, Status: 409}, 404},
		{"upstream 401", nil, &upstream.Error{Kind: upstream.KindAuth, Status: 401}, 503},
		{"upstream 500", nil, &upstream.Error{Kind: upstream.KindUnavailable, Status: 500}, 503},
		{"timeout", nil, &upstream.Error{Kind: upstream.KindTimeout}, 503},
		{"other error", nil, errors.New("boom https://secret"), 503},
		{"not json", []byte("{"), nil, 503},
		{"bad type", previewBody(t, mp4Fields(map[string]any{"type": "dash"})), nil, 503},
		{"no url", previewBody(t, mp4Fields(map[string]any{"url": nil})), nil, 404},
		{"foreign url", previewBody(t, mp4Fields(map[string]any{"url": "https://evil.example/v"})), nil, 404},
		{"hls without mp4", previewBody(t, hlsFields(map[string]any{"mp4_url": nil})), nil, 404},
		{"expires soon", previewBody(t, mp4Fields(map[string]any{"expires_at": stamp(10 * time.Minute)})), nil, 404},
	}
	for _, c := range cases {
		f := newFixture(t)
		_, err := f.relay().ResolveV1(context.Background(), "movie:1", loader(c.body, c.err))
		if got := statusOf(t, err); got != c.status {
			t.Errorf("%s: status %d, want %d", c.name, got, c.status)
		}
		if strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: leaks", c.name)
		}
	}
}

func TestResolveV1LeftCallerSendsNothing(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	_, err := f.relay().ResolveV1(ctx, "movie:1", func(ctx context.Context) ([]byte, error) {
		cancel()
		return nil, ctx.Err()
	})
	if statusOf(t, err) != 0 {
		t.Fatalf("got %v", err)
	}
}

// A request that arrived first but resolved last must not replace the newer title's token.
func TestResolveV1Overtaken(t *testing.T) {
	f := newFixture(t)
	r := f.relay()
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := r.ResolveV1(context.Background(), "movie:1", func(context.Context) ([]byte, error) {
			close(started)
			<-release
			return previewBody(t, mp4Fields(nil)), nil
		})
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the load never started")
	}
	newer, err := r.ResolveV1(context.Background(), "movie:2", loader(previewBody(t, mp4Fields(nil)), nil))
	if err != nil {
		t.Fatal(err)
	}
	close(release)
	err = <-done
	if got := statusOf(t, err); got != 503 || !errors.Is(err, ErrOvertaken) {
		t.Fatalf("overtaken: %v", err)
	}
	if _, ok := f.table.Get(strings.TrimPrefix(newer.URL, "/tv/v1/media/")); !ok {
		t.Fatal("the newer token survives")
	}
}
