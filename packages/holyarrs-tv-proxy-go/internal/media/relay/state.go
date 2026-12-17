package relay

import (
	"context"
	"sync/atomic"

	"holyarrs-tv-proxy-go/internal/media/source"
	"holyarrs-tv-proxy-go/internal/media/token"
)

// titleHLS is a token's mutable HLS holder (Python's Hls): the immutable source.State as read so
// far, replaced as media playlists arrive, and one lock per track so each playlist is read once
// while video and audio are read side by side. It is stored as the token Source's HLS value and
// is private to this package.
type titleHLS struct {
	state atomic.Pointer[source.State]
	locks [2]chan struct{} // video, audio: a buffered channel of one is a lock a context can abandon
}

func newTitleHLS(st *source.State) *titleHLS {
	h := &titleHLS{}
	h.state.Store(st)
	for i := range h.locks {
		h.locks[i] = make(chan struct{}, 1)
	}
	return h
}

func (h *titleHLS) current() *source.State { return h.state.Load() }

// lock takes the track's lock, or gives up when ctx ends.
func (h *titleHLS) lock(ctx context.Context, track string) (unlock func(), err error) {
	l := h.locks[0]
	if track == "a" {
		l = h.locks[1]
	}
	select {
	case l <- struct{}{}:
		return func() { <-l }, nil
	case <-ctx.Done():
		return nil, ErrLeft
	}
}

// hlsOf is the entry's HLS holder, or nil.
func hlsOf(e token.Entry) *titleHLS {
	h, _ := e.HLS().(*titleHLS)
	return h
}
