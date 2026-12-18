// Package server is the HTTP shell of the proxy: a frozen net/http server that routes the raw
// request target, applies Python's method, Host, Origin and framing guards in Python's order,
// and answers from the catalog (JSON views), the upstream client (artwork) and the media relay
// (previews, MP4 and HLS). It owns the token table, relay and catalog it builds, and tears them
// down on Shutdown or Close. Nothing a request carries ever reaches a response header or a log.
package server

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"holyarrs-tv-proxy-go/internal/cache"
	"holyarrs-tv-proxy-go/internal/catalog"
	"holyarrs-tv-proxy-go/internal/idmap"
	"holyarrs-tv-proxy-go/internal/media/relay"
	"holyarrs-tv-proxy-go/internal/media/token"
	"holyarrs-tv-proxy-go/internal/media/transport"
	"holyarrs-tv-proxy-go/internal/pair"
	"holyarrs-tv-proxy-go/internal/ratelimit"
	"holyarrs-tv-proxy-go/internal/upstream"
	"holyarrs-tv-proxy-go/internal/views"
)

// Level is a log level; its meaning is shared with catalog.Level.
type Level uint8

const (
	Info Level = iota
	Warning
	Error
)

// Logger receives "<words>" built only from fixed words and numbers.
type Logger func(level Level, msg string)

// Clock injects time. Wall must be real wall time in production: stream and reply deadlines
// on sockets are taken from it.
type Clock struct {
	Wall      func() time.Time
	Mono      func() time.Duration
	AfterFunc func(time.Duration, func()) (stop func() bool)
}

// Timeouts: zero fields mean the defaults. Tests shorten them; production never sets them.
type Timeouts struct {
	ReadHeader time.Duration // 10 s (Python Handler.timeout)
	Idle       time.Duration // 10 s keep-alive wait
	ReplyWrite time.Duration // 10 s deadline for writing one non-media reply
	MediaWrite time.Duration // 20 s media head write; Copy sets its own per-chunk deadlines
	Drain      time.Duration // 9 s Shutdown grace before force close: the 8 s write deadline plus 1 s
	ResolveV2  time.Duration // 3.5 s preview v2 whole resolve (RESOLVE_DEADLINE)
	Manifest   time.Duration // 2 s playlist read (MANIFEST_TIMEOUT)
}

const (
	MaxHeaderBytes = 64 << 10 // request line + headers
	MaxConns       = 64       // accepted connections at once
	PreviewBodyCap = 64 << 10 // media.BODY_CAP
)

// Config wires the server.
type Config struct {
	Upstream   *upstream.Client
	Media      relay.Opener
	Segments   func(ctx context.Context, path, rangeValue string) (*transport.Response, error)
	Key        func() string
	Clock      Clock
	Rand       io.Reader
	Log        Logger
	AllowHosts []string
	Timeouts   Timeouts

	// Writes is writes.enable (pairing.v2). Off (the default), the write-rollout reads answer as
	// if absent and Downloads is the read-only page.
	Writes bool
	// Allowed is the capability probe reading by upstream-map.v2 entry key; nil allows nothing.
	Allowed func(entry string) bool

	// MediaServer is the media server the Library (library.v2) is read from; nil means not configured,
	// and every Library target is a 404. It is unrelated to Media, the preview relay's opener.
	//
	// Build its Client from this Config's final Upstream (upstream.Config.ShareImages), never from one
	// that is replaced later: nothing here can tell whether the two share one image budget.
	MediaServer *MediaServer
}

// MediaServer is the media server's client and the gate asked before each of its calls.
type MediaServer = catalog.MediaServer

// DownloadScope is the id-map scope of every dl- handle: a download id is global upstream.
const DownloadScope = catalog.DownloadScope

// ErrConfig reports an incomplete Config.
var ErrConfig = errors.New("server: incomplete config")

// Server is the proxy's HTTP server.
type Server struct {
	cfg      Config
	tm       Timeouts
	up       *upstream.Client
	tokens   *token.Table
	relay    *relay.Relay
	cat      *catalog.Catalog
	pairs    *pair.Store
	ids      *idmap.Map      // the one process-local dl-/rl-/op- handle map, shared by reads and writes
	groupKey views.GroupKeys // releases.v2 group_key, keyed per start
	log      Logger
	hs       *http.Server
	mu       sync.Mutex
	allowed  map[string]bool
	base     context.Context
	stop     context.CancelFunc

	serving, closed bool
	maxConns        int
	downOnce        sync.Once
	downErr         error
	handlers        inflight

	startLimit   *ratelimit.Bucket // pair/start (pairing.v2)
	pageLimit    *ratelimit.Bucket // GET /pair
	approveLimit *ratelimit.Bucket // POST /pair/approve, across all codes
}

// New builds the token table, relay and catalog; it starts no goroutine and does no I/O.
func New(cfg Config) (*Server, error) {
	c := cfg.Clock
	if cfg.Upstream == nil || cfg.Media == nil || cfg.Segments == nil || cfg.Key == nil || cfg.Log == nil ||
		c.Wall == nil || c.Mono == nil || c.AfterFunc == nil || !cfg.Timeouts.valid() {
		return nil, ErrConfig
	}
	rnd := cfg.Rand
	if rnd == nil {
		rnd = rand.Reader
	}
	// Per-start keys: search and title labels and release-group keys differ on every start and say
	// nothing (download ids now come from the id map, which draws its own key).
	var keys [3][32]byte
	for i := range keys {
		if _, err := io.ReadFull(rnd, keys[i][:]); err != nil {
			return nil, ErrConfig
		}
	}
	tm := cfg.Timeouts.withDefaults()
	tokens, err := token.New(token.Config{Wall: c.Wall, Mono: c.Mono, Rand: rnd})
	if err != nil {
		return nil, ErrConfig
	}
	// Pairing tokens live only in this process, under the injected clock and entropy, with the
	// store's 30-day and 32-token defaults.
	pairs, err := pair.New(pair.Config{Now: c.Mono, Rand: rnd})
	if err != nil {
		tokens.Close()
		return nil, ErrConfig
	}
	// Opaque dl-/rl-/op- handles: one map per process, under the injected clock and entropy, with
	// the map's one-hour and 4096-entry defaults. Reads put; later writes resolve.
	ids, err := idmap.New(idmap.Config{Now: c.Mono, Rand: rnd})
	if err != nil {
		tokens.Close()
		return nil, ErrConfig
	}
	s := &Server{cfg: cfg, tm: tm, up: cfg.Upstream, tokens: tokens, pairs: pairs, ids: ids, log: cfg.Log, maxConns: MaxConns,
		groupKey:     views.NewGroupKeys(keys[2][:]),
		startLimit:   ratelimit.NewBucket(startBurst, startRefill, c.Mono),
		pageLimit:    ratelimit.NewBucket(phoneBurst, phoneRefill, c.Mono),
		approveLimit: ratelimit.NewBucket(phoneBurst, phoneRefill, c.Mono)}
	s.relay, err = relay.New(relay.Config{Tokens: tokens, MP4: cfg.Media, Segments: cfg.Segments,
		Playlist: s.playlist, Now: c.Wall, ManifestTimeout: tm.Manifest, Master: s.logMaster})
	if err != nil {
		tokens.Close()
		return nil, ErrConfig
	}
	s.cat, err = catalog.New(catalog.Config{
		Upstream:    cfg.Upstream,
		Clock:       cache.Clock{Mono: c.Mono, Wall: c.Wall, AfterFunc: c.AfterFunc},
		Log:         func(l catalog.Level, msg string) { cfg.Log(Level(l), msg) },
		SearchLabel: views.NewSearchLabeler(keys[0][:]),
		TitleLabel:  views.NewTitleLabeler(keys[1][:]),
		DownloadIDs: s.downloadID,
		Writes:      cfg.Writes,
		Allowed:     cfg.Allowed,
		IDs:         ids,
		GroupKey:    s.groupKey,
		WriteKey:    upstream.NewWriteKey(cfg.Key),
		Media:       cfg.MediaServer,
	})
	if err != nil {
		tokens.Close()
		return nil, ErrConfig
	}
	s.base, s.stop = context.WithCancel(context.Background())
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	s.hs = &http.Server{
		Handler:                      s,
		Protocols:                    &protocols,
		TLSNextProto:                 map[string]func(*http.Server, *tls.Conn, http.Handler){},
		DisableGeneralOptionsHandler: true,
		ReadHeaderTimeout:            tm.ReadHeader,
		IdleTimeout:                  tm.Idle,
		MaxHeaderBytes:               MaxHeaderBytes,
		ErrorLog:                     log.New(sanitiser{cfg.Log}, "", 0),
	}
	return s, nil
}

// Serve runs the frozen http.Server on l until Shutdown or Close.
func (s *Server) Serve(l net.Listener) error {
	_, port, err := net.SplitHostPort(l.Addr().String())
	if err != nil {
		_ = l.Close()
		return ErrConfig
	}
	allowed := map[string]bool{"127.0.0.1:" + port: true, "localhost:" + port: true}
	for _, h := range s.cfg.AllowHosts {
		allowed[h] = true
	}
	s.mu.Lock()
	switch {
	case s.closed:
		s.mu.Unlock()
		_ = l.Close()
		return http.ErrServerClosed
	case s.serving:
		s.mu.Unlock()
		_ = l.Close()
		return ErrServing
	}
	s.serving, s.allowed = true, allowed
	s.mu.Unlock()
	return s.hs.Serve(newLimitListener(l, s.maxConns))
}

// ErrServing reports a second Serve on one Server.
var ErrServing = errors.New("server: already serving")

func (s *Server) hostAllowed(host string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.allowed[host]
}

// Shutdown stops accepting, closes idle keep-alives and waits up to Drain (or ctx) for
// replies in flight; then it force-closes every connection, ends previews, closes the token
// table (streams end through their watchers), the catalog and the upstream client, and
// waits for every handler. It is idempotent: later calls (and Close) return the first
// result at once. Every pairing token and pending code is forgotten. The error is ctx's
// when the caller's deadline ended the drain, else nil.
func (s *Server) Shutdown(ctx context.Context) error { return s.down(ctx, true) }

// Close force-closes every connection at once, then tears down as Shutdown does.
func (s *Server) Close() error { return s.down(context.Background(), false) }

func (s *Server) down(ctx context.Context, graceful bool) error {
	s.downOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		s.log(Info, "shutting down")
		var err error
		if graceful {
			dctx, cancel := context.WithTimeout(ctx, s.tm.Drain)
			err = s.hs.Shutdown(dctx)
			cancel()
		}
		if !graceful || err != nil {
			_ = s.hs.Close()
		}
		s.stop()
		s.pairs.RevokeAll() // no write may pass the token check once teardown starts
		s.tokens.Close()
		s.cat.Close()
		s.handlers.wait(s.tm.Drain)
		s.up.Close()
		if m := s.cfg.MediaServer; m != nil {
			m.Client.Close()
		}
		if graceful && err != nil && ctx.Err() != nil {
			s.downErr = ctx.Err()
		}
	})
	return s.downErr
}

// inflight counts running handlers so teardown can wait for them.
type inflight struct {
	mu   sync.Mutex
	n    int
	idle chan struct{} // closed when n drops to 0 while someone waits
}

func (f *inflight) add() { f.mu.Lock(); f.n++; f.mu.Unlock() }

func (f *inflight) done() {
	f.mu.Lock()
	f.n--
	if f.n == 0 && f.idle != nil {
		close(f.idle)
		f.idle = nil
	}
	f.mu.Unlock()
}

// wait returns when no handler runs, or after limit.
func (f *inflight) wait(limit time.Duration) {
	f.mu.Lock()
	if f.n == 0 {
		f.mu.Unlock()
		return
	}
	if f.idle == nil {
		f.idle = make(chan struct{})
	}
	idle := f.idle
	f.mu.Unlock()
	t := time.NewTimer(limit)
	defer t.Stop()
	select {
	case <-idle:
	case <-t.C:
	}
}

// downloadID is a row's dl- handle in the shared id map; "" (the row is left out) only if the map
// refuses the id, which a parsed row's positive id never is short of a digest collision.
func (s *Server) downloadID(number int64) string {
	h, err := s.ids.Put(idmap.Target{Kind: idmap.Download, ID: number, Scope: DownloadScope})
	if err != nil {
		return ""
	}
	return h
}
