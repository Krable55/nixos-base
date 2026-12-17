package source

import (
	"encoding/json"
	"errors"
	"testing"

	"holyarrs-tv-proxy-go/internal/media/token"
)

const (
	videoURL  = "https://rr3---sn-ab5l6n7s.googlevideo.com/videoplayback?sig=SENTINELSIG"
	mp4URL    = "https://rr4---sn-ab5l6n7s.googlevideo.com/videoplayback?sig=SENTINELMP4"
	goodStamp = "2027-01-15T08:00:00Z"
	goodUnix  = 1800000000
	masterURL = "/api/v1/trailer/stream/SENTINELSTREAMTOKEN/manifest.m3u8"
)

// body encodes a payload; a nil value deletes the field.
func body(t testing.TB, fields map[string]any) []byte {
	t.Helper()
	out := map[string]any{}
	for k, v := range fields {
		if v != nil {
			out[k] = v
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mp4Fields(changes map[string]any) map[string]any {
	f := map[string]any{"type": "mp4", "url": videoURL, "expires_at": goodStamp, "audio": true,
		"key": "SENTINELKEYID", "proxy_url": "/api/v1/trailer/relay?k=SENTINELRELAY"}
	for k, v := range changes {
		f[k] = v
	}
	return f
}

func hlsFields(changes map[string]any) map[string]any {
	f := map[string]any{"type": "hls", "proxy_url": masterURL, "mp4_url": mp4URL, "mp4_audio": true,
		"expires_at": goodStamp, "width": 1280, "height": 720}
	for k, v := range changes {
		f[k] = v
	}
	return f
}

func status(t testing.TB, err error) int {
	t.Helper()
	var e *token.Error
	if !errors.As(err, &e) {
		t.Fatalf("error %v is not *token.Error", err)
	}
	return e.Status
}
