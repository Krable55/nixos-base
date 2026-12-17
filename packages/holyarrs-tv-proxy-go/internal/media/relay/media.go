package relay

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"

	"holyarrs-tv-proxy-go/internal/media/stream"
	"holyarrs-tv-proxy-go/internal/media/token"
	"holyarrs-tv-proxy-go/internal/media/transport"
)

// Media is one prepared upstream answer: the plan to send and the body to copy. It owns the
// upstream body, the slot it was admitted with and the goroutine watching it. The server must
// call Close exactly when it is done, whatever happened; Close is idempotent and safe during
// Copy (the blocked read then fails and Copy returns).
type Media struct {
	s       *stream.Stream
	cancel  context.CancelFunc
	release func()
	once    sync.Once
}

// Plan is the response head to send before Copy: status, Content-Type chosen here, length,
// Content-Range and Accept-Ranges already checked. It holds no URL, token or upstream type.
func (m *Media) Plan() stream.Plan { return m.s.Plan() }

// Copy writes the body to w. nil means the body ended as framed. Any error has Status 0: the
// head is gone and the server must abort the connection instead of ending the response cleanly.
func (m *Media) Copy(w io.Writer) (stream.Result, error) {
	res, err := m.s.Copy(w)
	if err != nil {
		e := classify(context.Background(), err)
		return res, &Error{status: 0, reason: e.reason}
	}
	return res, nil
}

// Close releases the body, the watcher and the slot.
func (m *Media) Close() {
	m.once.Do(func() {
		m.s.Close()
		m.cancel()
		m.release()
	})
}

const mediaMarker = "relay.Media"

func (*Media) String() string               { return mediaMarker }
func (*Media) GoString() string             { return mediaMarker }
func (*Media) Format(f fmt.State, _ rune)   { _, _ = io.WriteString(f, mediaMarker) }
func (*Media) LogValue() slog.Value         { return slog.StringValue(mediaMarker) }
func (*Media) MarshalText() ([]byte, error) { return []byte(mediaMarker), nil }
func (*Media) MarshalJSON() ([]byte, error) { return []byte(`"` + mediaMarker + `"`), nil }

type openFunc func(ctx context.Context, rangeValue string) (*transport.Response, error)

func closeBody(resp *transport.Response) {
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
}

// watchRevoked cancels when e is revoked, until stop is called; stop joins the watcher and
// reports whether revocation fired.
func watchRevoked(e token.Entry, cancel context.CancelFunc) (stop func() bool) {
	done, fired := make(chan struct{}), make(chan bool, 1)
	go func() {
		select {
		case <-e.Revoked():
			cancel()
			fired <- true
		case <-done:
			fired <- false
		}
	}()
	return func() bool { close(done); return <-fired }
}

func (r *Relay) streamConfig() stream.Config {
	return stream.Config{Now: r.cfg.Now, Live: r.cfg.Tokens.Live, Setup: r.cfg.Setup, Idle: r.cfg.Idle,
		Total: r.cfg.Total}
}

// serve is Python's Relay.serve and relay up to the head: the Range rule (416), admission (429),
// the upstream open (cancelled by the caller leaving or the token being revoked) and the stream
// check. On any refusal everything it took is given back before it returns.
func (r *Relay) serve(ctx context.Context, e token.Entry, slots *stream.Slots, kind stream.Kind,
	ranges []string, open openFunc) (_ *Media, err error) {
	rng, err := stream.CheckRange(ranges)
	if err != nil {
		return nil, classify(ctx, err)
	}
	release, err := stream.Admit(e.Allowance(), slots)
	if err != nil {
		return nil, classify(ctx, err)
	}
	mctx, cancel := context.WithCancel(ctx)
	defer func() {
		if err != nil {
			cancel()
			release()
		}
	}()
	stop := watchRevoked(e, cancel)
	resp, oerr := open(mctx, rng)
	revoked := stop()
	switch {
	case ctx.Err() != nil:
		closeBody(resp)
		return nil, ErrLeft
	case revoked:
		closeBody(resp)
		return nil, ErrNotFound
	case oerr != nil:
		closeBody(resp)
		return nil, classify(ctx, oerr)
	case resp == nil || resp.Body == nil:
		return nil, ErrUpstream
	}
	s, err := stream.Prepare(mctx, r.streamConfig(), kind, resp, e)
	if err != nil {
		return nil, classify(ctx, err)
	}
	return &Media{s: s, cancel: cancel, release: release}, nil
}

// MP4 is the /tv/v1/media/{token} route: the token must be live and hold an MP4 URL (else 404),
// then Python's serve order applies. The caller sends Plan, copies, and always Closes.
func (r *Relay) MP4(ctx context.Context, tok string, ranges []string) (*Media, error) {
	e, ok := r.cfg.Tokens.Get(tok)
	if !ok || e.URL() == "" {
		return nil, ErrNotFound
	}
	url := e.URL()
	return r.serve(ctx, e, r.mp4Slots, stream.MP4, ranges, func(ctx context.Context, rng string) (*transport.Response, error) {
		return r.cfg.MP4.Open(ctx, transport.Request{URL: url, Range: rng})
	})
}
