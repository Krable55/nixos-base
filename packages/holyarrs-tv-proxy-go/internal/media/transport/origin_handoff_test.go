package transport_test

import (
	"testing"

	"holyarrs-tv-proxy-go/internal/media/relay"
	"holyarrs-tv-proxy-go/internal/media/transport"
)

// H1: (*transport.HLSOrigin).Open has exactly the type of relay.Config.Segments.
func TestHLSOriginOpenIsTheRelaySegmentOpener(t *testing.T) {
	var o *transport.HLSOrigin
	cfg := relay.Config{Segments: o.Open}
	if cfg.Segments == nil {
		t.Fatal("method value lost")
	}
}
