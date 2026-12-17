package source

import (
	"errors"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/media/token"
)

func TestSourceForTheTokenTable(t *testing.T) {
	p, err := ParsePreview(body(t, hlsFields(nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := fixtureState(t)
	src := p.Source(s)
	if src.URL != mp4URL || !src.Audio || src.Expires.Unix() != goodUnix || src.HLS != any(s) {
		t.Fatalf("source %v %v %v %v", src.URL, src.Audio, src.Expires, src.HLS)
	}
	// no state is a nil interface, not a typed nil the table would mistake for HLS
	if none := p.Source(nil); none.HLS != nil {
		t.Fatalf("typed nil leaked into Source.HLS: %#v", none.HLS)
	}
	// an answer without an MP4 still says its audio flag, exactly as parsed
	q, _ := ParsePreview(body(t, hlsFields(map[string]any{"mp4_url": nil, "mp4_audio": nil})))
	if src := q.Source(s); src.URL != "" || src.Audio {
		t.Fatalf("%v %v", src.URL, src.Audio)
	}
}

func TestV1SourceNeedsAnMP4(t *testing.T) {
	p, _ := ParsePreview(body(t, mp4Fields(nil)))
	src, err := p.V1Source()
	if err != nil || src.URL != videoURL || !src.Audio || src.HLS != nil || !src.Expires.Equal(time.Unix(goodUnix, 0)) {
		t.Fatalf("%+v %v", src, err)
	}
	for name, f := range map[string]map[string]any{
		"url dropped": mp4Fields(map[string]any{"url": "https://evil.test/x"}),
		"hls only":    hlsFields(map[string]any{"mp4_url": nil}),
	} {
		p, _ := ParsePreview(body(t, f))
		_, err := p.V1Source()
		if status(t, err) != 404 {
			t.Errorf("%s: %v", name, err)
		}
	}
	// v1 serves any shape: an hls answer with a usable mp4 works
	h, _ := ParsePreview(body(t, hlsFields(nil)))
	if src, err := h.V1Source(); err != nil || src.URL != mp4URL {
		t.Fatalf("v1 of an hls answer: %+v %v", src, err)
	}
	// the zero Preview has none
	if _, err := (Preview{}).V1Source(); status(t, err) != 404 {
		t.Fatal(err)
	}
}

func TestTableRoundTrip(t *testing.T) {
	// the Source the package hands out is what token.Table.Hold accepts, and the state comes back out
	now := time.Unix(goodUnix-3600, 0)
	tb, err := token.New(token.Config{Wall: func() time.Time { return now }, Mono: func() time.Duration { return time.Hour }})
	if err != nil {
		t.Fatal(err)
	}
	p, _ := ParsePreview(body(t, hlsFields(nil)))
	s := fixtureState(t)
	e, left, err := tb.Hold(tb.Ticket(), "movie:1", p.Source(s))
	if err != nil || left != 1200 {
		t.Fatalf("hold: %v left=%d", err, left)
	}
	got, ok := e.HLS().(*State)
	if !ok || got != s {
		t.Fatalf("HLS came back as %T", e.HLS())
	}
	if e.URL() != mp4URL {
		t.Fatal("url")
	}
}

func TestErrorKinds(t *testing.T) {
	var r *Refused
	if !errors.As(refuse("x"), &r) || r.Error() != "source: refused: x" {
		t.Fatal("Refused")
	}
	if ErrNotFound.Error() != "source: not found" {
		t.Fatal("ErrNotFound")
	}
}

func TestParseV1IsPythonStream(t *testing.T) {
	src, err := ParseV1(body(t, mp4Fields(nil)))
	if err != nil || src.URL != videoURL || !src.Audio || src.Expires.Unix() != goodUnix || src.HLS != nil {
		t.Fatalf("%+v %v", src, err)
	}
	if _, err := ParseV1([]byte("{")); status(t, err) != 503 {
		t.Fatalf("an unusable body is 503, got %v", err)
	}
	if _, err := ParseV1(body(t, mp4Fields(map[string]any{"url": "https://evil.test/x"}))); status(t, err) != 404 {
		t.Fatalf("no usable mp4 is 404, got %v", err)
	}
	if _, err := ParseV1(body(t, mp4Fields(map[string]any{"expires_at": nil, "url": "https://evil.test/x"}))); status(t, err) != 503 {
		t.Fatalf("503 is checked before 404, got %v", err)
	}
}
