package relay

import (
	"context"

	"holyarrs-tv-proxy-go/internal/media/source"
	"holyarrs-tv-proxy-go/internal/media/stream"
	"holyarrs-tv-proxy-go/internal/media/token"
	"holyarrs-tv-proxy-go/internal/media/transport"
)

// PlaylistType is the Content-Type of every playlist answer.
const PlaylistType = "application/vnd.apple.mpegurl"

// Answer is what an HLS name gets: exactly one of a playlist (sent as 200 PlaylistType) or a
// media answer (whose Plan, Copy and Close the server uses as for MP4).
type Answer struct {
	Playlist []byte
	Media    *Media
}

// HLS is the /tv/v1/hls/{token}/{name} route, Python's HlsRelay.route. A token that is not live
// or has no HLS, a name the state does not hold, a track the title lacks, a segment of a playlist
// not yet read and a segment past the end are all 404. Upstream paths come only from the
// server-side playlists, never from the request.
func (r *Relay) HLS(ctx context.Context, tok, name string, ranges []string) (Answer, error) {
	e, ok := r.cfg.Tokens.Get(tok)
	h := hlsOf(e)
	if !ok || h == nil {
		return Answer{}, ErrNotFound
	}
	act, err := h.current().Route(name)
	if err != nil {
		return Answer{}, ErrNotFound
	}
	switch act.Kind {
	case source.Master:
		return Answer{Playlist: act.Body}, nil
	case source.Playlist, source.LoadPlaylist:
		b, err := r.playlist(ctx, e, h, act.Track, name)
		if err != nil {
			return Answer{}, err
		}
		return Answer{Playlist: b}, nil
	case source.Segment:
		kind := stream.Video
		if act.Track == "a" {
			kind = stream.Audio
		}
		path := act.Fetch.Path()
		m, err := r.serve(ctx, e, r.segSlots, kind, ranges, func(ctx context.Context, rng string) (*transport.Response, error) {
			return r.cfg.Segments(ctx, path, rng)
		})
		if err != nil {
			return Answer{}, err
		}
		return Answer{Media: m}, nil
	}
	return Answer{}, ErrNotFound
}

// playlist is Python's HlsRelay.playlist: a manifest slot (429), then the track's lock, then the
// media playlist, read from upstream the first time only. A failed read is not kept. The token
// must still be live when the answer is ready.
func (r *Relay) playlist(ctx context.Context, e token.Entry, h *titleHLS, track, name string) ([]byte, error) {
	release, ok := r.manifestSlots.TryAcquire()
	if !ok {
		return nil, ErrBusy
	}
	defer release()
	unlock, err := h.lock(ctx, track)
	if err != nil {
		return nil, err
	}
	act, err := h.current().Route(name)
	if err == nil && act.Kind == source.LoadPlaylist {
		act, err = r.loadPlaylist(ctx, h, track, name, act.Fetch.Path())
	}
	unlock()
	if err != nil {
		return nil, err
	}
	if act.Kind != source.Playlist {
		return nil, ErrNotFound
	}
	if !r.cfg.Tokens.Live(e) {
		return nil, ErrNotFound
	}
	return act.Body, nil
}

// loadPlaylist reads the track's media playlist and publishes the state that holds it. The
// track's lock is held.
func (r *Relay) loadPlaylist(ctx context.Context, h *titleHLS, track, name, path string) (source.Action, error) {
	b, err := r.cfg.Playlist(ctx, path)
	if err != nil {
		if ctx.Err() != nil {
			return source.Action{}, ErrLeft
		}
		return source.Action{}, ErrPlaylist
	}
	// The other track may publish meanwhile (it holds its own lock): build on whatever is current
	// and retry if it changed, so neither track's playlist is lost.
	for {
		cur := h.current()
		next, err := cur.WithPlaylist(track, b)
		if err != nil {
			return source.Action{}, ErrPlaylist
		}
		if h.state.CompareAndSwap(cur, next) {
			return next.Route(name)
		}
	}
}
