// Package relay is the media orchestration the server calls for the preview, MP4 and HLS
// routes: it issues and resolves tokens, chooses and validates source state, fetches and
// rewrites playlists through the narrow source API, opens confined upstream media through
// injected openers, prepares stream plans and owns every response body, slot and goroutine it
// starts. It serves no HTTP: the server writes the plan, copies the body and closes the answer.
// Every error is a *Error whose text is fixed.
package relay

import (
	"context"
	"time"

	"holyarrs-tv-proxy-go/internal/media/stream"
	"holyarrs-tv-proxy-go/internal/media/token"
	"holyarrs-tv-proxy-go/internal/media/transport"
)

// Opener opens a Googlevideo MP4 URL through the confined transport; *transport.Client
// satisfies it.
type Opener interface {
	Open(ctx context.Context, r transport.Request) (*transport.Response, error)
}

// Loader returns one upstream TrailerStream body (Python's load()). An *upstream.Error with
// status 403, 404 or 409 means no preview; any other error means the preview is unavailable.
type Loader func(ctx context.Context) ([]byte, error)

// Config injects every dependency; the relay reads no clock, environment or network itself.
type Config struct {
	Tokens *token.Table
	// MP4 opens the token's Googlevideo URL (redirects, DNS and TLS confined by transport).
	MP4 Opener
	// Segments opens path, a confined stream path from source.Request.Path, on the configured
	// HolyArrs origin with the API key, forwarding rangeValue when it is not empty. It must not
	// follow redirects: a redirect is an answer, which the stream check refuses.
	Segments func(ctx context.Context, path, rangeValue string) (*transport.Response, error)
	// Playlist reads one HolyArrs playlist (master or media) by its confined stream path.
	Playlist func(ctx context.Context, path string) ([]byte, error)
	// Now is the wall clock for stream read and write deadlines.
	Now func() time.Time
	// Setup, Idle and Total are the stream timing (zero means the stream defaults).
	Setup, Idle, Total time.Duration
	// ManifestTimeout bounds the master read during OfferV2; zero means the caller's context only.
	ManifestTimeout time.Duration
	// Master, when set, is told how each master read during OfferV2 was offered (Python's
	// media.offer_hls log line). A failed read is not reported here: the Playlist reader sees it.
	Master func(MasterEvent)
}

// Relay is safe for concurrent use.
type Relay struct {
	cfg           Config
	mp4Slots      *stream.Slots
	segSlots      *stream.Slots
	manifestSlots *stream.Slots
}

// New validates cfg. A missing dependency is ErrConfig.
func New(cfg Config) (*Relay, error) {
	if cfg.Tokens == nil || cfg.MP4 == nil || cfg.Segments == nil || cfg.Playlist == nil || cfg.Now == nil {
		return nil, ErrConfig
	}
	return &Relay{cfg: cfg, mp4Slots: stream.NewSlots(stream.Streams),
		segSlots: stream.NewSlots(stream.Segments), manifestSlots: stream.NewSlots(stream.Manifests)}, nil
}
