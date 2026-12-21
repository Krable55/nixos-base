package main

import (
	"context"
	"io"
	"sync/atomic"
	"time"

	"holyarrs-tv-proxy-go/internal/mediagate"
	"holyarrs-tv-proxy-go/internal/server"
	"holyarrs-tv-proxy-go/internal/upstream"
)

// mediaSetting is the media server's base URL, which the Library (library.v2) is read from. Unset
// or empty, there is no Library and the proxy is as it was. It is an environment value, not an
// argument, so serve.py's argv (and its parser parity) is unchanged. It holds no secret: the key
// is $CREDENTIALS_DIRECTORY/media-api-key, read only by server.MediaKeyReader.
const mediaSetting = "HOLYARRS_TV_MEDIA_UPSTREAM"

// wireMedia is the Library's media server, or nil if mediaSetting is unset, empty or not a base
// URL the upstream check accepts. A refused value is logged as fixed words (never the value) and
// turns off only the Library. share is the final HolyArrs client: the media client draws on its
// image budget, so the two hold no more artwork than one.
//
// Nothing here waits for the media server: the gate starts closed and startMedia's loop probes.
// The returned client sends only Gate.Key, the key the gate's last round checked; the gate's own
// rounds read the file through the reader handed to mediagate.New.
func wireMedia(env func(string) (string, bool), open func(string) (io.ReadCloser, error),
	share *upstream.Client, log server.Logger) *server.MediaServer {
	base, ok := env(mediaSetting)
	if !ok || base == "" {
		return nil
	}
	client, err := upstream.New(upstream.Config{BaseURL: base, Credential: upstream.MediaServer,
		Transport: upstreamTransport(), ShareImages: share})
	if err != nil {
		log(server.Info, mediagate.Reading{State: mediagate.Off, Reason: mediagate.ReasonNotConfigured}.String())
		return nil
	}
	gate := mediagate.New(client, server.MediaKeyReader(env, open), func(r mediagate.Reading) {
		log(server.Info, r.String()) // fixed words: "media open", "media off <reason>", "media down <reason>"
	})
	return &server.MediaServer{Client: client.WithKey(gate.Key), Gate: gate}
}

// startMedia runs the gate's probe loop until the returned stop is called; stop cancels the round
// in flight and waits for it, bounded. tick nil is time.After. With no media server it starts nothing.
func startMedia(m *server.MediaServer, tick func(time.Duration) <-chan time.Time) (stop func()) {
	if m == nil {
		return func() {}
	}
	if tick == nil {
		tick = time.After
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.Gate.Run(ctx, tick)
	}()
	var once atomic.Bool
	return func() {
		if !once.CompareAndSwap(false, true) {
			return
		}
		cancel()
		select {
		case <-done:
		case <-time.After(serveExitWait):
		}
	}
}
