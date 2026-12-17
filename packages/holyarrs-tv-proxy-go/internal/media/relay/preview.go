package relay

import (
	"context"
	"errors"

	"holyarrs-tv-proxy-go/internal/media/source"
	"holyarrs-tv-proxy-go/internal/media/token"
	"holyarrs-tv-proxy-go/internal/upstream"
)

// MediaPrefix and HLSPrefix are the local routes a token is offered under.
const (
	MediaPrefix = "/tv/v1/media/"
	HLSPrefix   = "/tv/v1/hls/"
)

// V1 is the contract-v1 preview object: {"url", "expires_in", "audio"}.
type V1 struct {
	URL       string
	ExpiresIn int64
	Audio     bool
}

// load runs the injected Loader and maps its failure as Python's preview() does: 403, 404 and
// 409 from upstream mean no preview; anything else means unavailable; a caller that left gets
// ErrLeft. Nothing from the error is kept.
func load(ctx context.Context, l Loader) ([]byte, error) {
	b, err := l(ctx)
	if err == nil {
		return b, nil
	}
	if ctx.Err() != nil {
		return nil, ErrLeft
	}
	var u *upstream.Error
	if errors.As(err, &u) && u != nil && (u.Status == 403 || u.Status == 404 || u.Status == 409) {
		return nil, ErrNotFound
	}
	return nil, ErrUnavailable
}

// previewError maps a token or source refusal to a relay error: a 404 is no preview; anything
// else (an unusable answer, a closed table, failed entropy) is unavailable.
func previewError(err error) error {
	var te *token.Error
	if errors.As(err, &te) && te.Status == 404 {
		return ErrNotFound
	}
	return ErrUnavailable
}

// holdError maps a Hold refusal: its only 503 is a request overtaken by a newer one.
func holdError(err error) error {
	var te *token.Error
	if errors.As(err, &te) && te.Status == 503 {
		return ErrOvertaken
	}
	return previewError(err)
}

// ResolveV1 is Python's Tokens.resolve: the v1 preview object for title, from the body load
// returns. The request's ticket is taken before the load, so a request overtaken by a newer one
// is refused rather than replacing its token.
func (r *Relay) ResolveV1(ctx context.Context, title string, l Loader) (V1, error) {
	ticket := r.cfg.Tokens.Ticket()
	body, err := load(ctx, l)
	if err != nil {
		return V1{}, err
	}
	src, err := source.ParseV1(body)
	if err != nil {
		return V1{}, previewError(err)
	}
	e, left, err := r.cfg.Tokens.Hold(ticket, title, src)
	if err != nil {
		return V1{}, holdError(err)
	}
	return V1{URL: MediaPrefix + e.Token(), ExpiresIn: left, Audio: e.Audio()}, nil
}

// Offer is one v2 source: {"type", "url", "audio"} plus "width" and "height" for HLS.
type Offer struct {
	Type   string // "hls" or "mp4"
	URL    string
	Audio  bool
	Width  int // HLS only
	Height int // HLS only
}

// V2 is the contract-v2 preview object: {"expires_in", "sources"}, HLS first.
type V2 struct {
	ExpiresIn int64
	Sources   []Offer
}

// OfferV2 is Python's Tokens.offer: the v2 preview object for title. The HLS master is read
// (through Config.Playlist, bounded by ManifestTimeout) only when the answer names the one
// followable master and the held record has no HLS yet; a master that cannot be read or used
// leaves the MP4 alone. A title narrower than landscape is never previewed.
func (r *Relay) OfferV2(ctx context.Context, title string, l Loader) (V2, error) {
	t := r.cfg.Tokens
	ticket := t.Ticket()
	body, err := load(ctx, l)
	if err != nil {
		return V2{}, err
	}
	p, err := source.ParsePreview(body)
	if err != nil {
		return V2{}, previewError(err)
	}
	if err := t.Check(p.Expires()); err != nil {
		return V2{}, previewError(err)
	}
	if p.Narrow() {
		return V2{}, ErrNotFound
	}
	held, isHeld := t.Reusable(title)
	var found *titleHLS
	if master, ok := p.Master(); ok && !(isHeld && held.HLS() != nil) {
		found = r.findMaster(ctx, master)
		if ctx.Err() != nil {
			return V2{}, ErrLeft
		}
	}
	if p.MP4URL() == "" && found == nil && !isHeld {
		return V2{}, ErrNotFound
	}
	src := token.Source{URL: p.MP4URL(), Audio: p.Audio(), Expires: p.Expires()}
	if found != nil {
		src.HLS = found // never a typed nil: the table would take it for HLS
	}
	e, left, err := t.Hold(ticket, title, src)
	if err != nil {
		return V2{}, holdError(err)
	}
	var offered []Offer
	if h := hlsOf(e); h != nil {
		st := h.current()
		offered = append(offered, Offer{Type: "hls", URL: HLSPrefix + e.Token() + "/m.m3u8",
			Audio: st.Audio(), Width: st.Width(), Height: st.Height()})
	}
	if e.URL() != "" {
		offered = append(offered, Offer{Type: "mp4", URL: MediaPrefix + e.Token(), Audio: e.Audio()})
	}
	if len(offered) == 0 {
		return V2{}, ErrNotFound
	}
	return V2{ExpiresIn: left, Sources: offered}, nil
}

// findMaster reads and offers the master at path, or nil when it cannot be read or used.
func (r *Relay) findMaster(ctx context.Context, path string) *titleHLS {
	if r.cfg.ManifestTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.cfg.ManifestTimeout)
		defer cancel()
	}
	b, err := r.cfg.Playlist(ctx, path)
	if err != nil {
		return nil
	}
	st, err := source.OfferHLS(path, b)
	if err != nil {
		var refused *source.Refused
		switch {
		case errors.As(err, &refused) && refused.Reason == "no usable variant":
			r.master(MasterEvent{Outcome: MasterUnusable})
		case errors.As(err, &refused):
			r.master(MasterEvent{Outcome: MasterRefused, Reason: masterReason(refused.Reason)})
		default:
			r.master(MasterEvent{Outcome: MasterRefused, Reason: masterReason("")})
		}
		return nil
	}
	r.master(MasterEvent{Outcome: MasterSelected, Audio: st.Audio()})
	return newTitleHLS(st)
}

// MasterOutcome is how a master read during OfferV2 was offered.
type MasterOutcome int

// The outcomes of Python's media.offer_hls.
const (
	MasterSelected MasterOutcome = iota + 1 // a rendition pair was chosen
	MasterUnusable                          // no usable variant
	MasterRefused                           // a rendition reference or the master may not be used
)

// MasterEvent carries only fixed values: no URL, token, dimension, codec or upstream text.
type MasterEvent struct {
	Outcome MasterOutcome
	Audio   bool   // MasterSelected: the chosen pair has audio
	Reason  string // MasterRefused: one of masterReasons
}

// masterReasons are the refusal words OfferHLS can give for a master; anything else is
// reported as "playlist".
var masterReasons = map[string]bool{"reference": true, "choice": true, "master": true, "playlist": true}

func masterReason(reason string) string {
	if masterReasons[reason] {
		return reason
	}
	return "playlist"
}

func (r *Relay) master(e MasterEvent) {
	if r.cfg.Master != nil {
		r.cfg.Master(e)
	}
}
