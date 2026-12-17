package server

import (
	"strings"
	"testing"
	"time"
)

// pairing.v2 write bucket: 6, then 429 with no upstream call; 1 back every 6 s.
func TestWriteBucket(t *testing.T) {
	w := newWriteRig(t)
	w.up.set("POST /api/v1/hidden", answer{status: 201, body: `{}`})
	w.clk.advance(60 * time.Second)
	for i := 0; i < 6; i++ {
		wantState(t, w.writeNow("/tv/v2/title/hide", `{"title":"movie:`+string(rune('1'+i))+`"}`))
	}
	wantCode(t, w.writeNow("/tv/v2/title/hide", `{"title":"movie:9"}`), "rate_limited")
	if n := len(w.up.sent()); n != 6 {
		t.Fatalf("%d upstream writes", n)
	}
	w.clk.advance(6 * time.Second)
	wantState(t, w.writeNow("/tv/v2/title/hide", `{"title":"movie:9"}`))
}

// At most one write in flight per target, and two in all.
func TestWriteInFlight(t *testing.T) {
	w := newWriteRig(t)
	hold := make(chan struct{})
	w.up.set("PUT /api/v1/metadata/movie/1/follow", answer{status: 200, body: `{"following":true}`, hold: hold})
	w.up.set("PUT /api/v1/metadata/movie/2/follow", answer{status: 200, body: `{"following":true}`, hold: hold})
	w.up.set("PUT /api/v1/metadata/movie/3/follow", answer{status: 200, body: `{"following":true}`})
	w.up.starts = make(chan string, 4)
	w.clk.advance(60 * time.Second)
	done := make(chan *resp, 2)
	go func() { done <- w.writeNow("/tv/v2/title/follow", `{"title":"movie:1","follow":true}`) }()
	<-w.up.starts
	wantCode(t, w.writeNow("/tv/v2/title/follow", `{"title":"movie:1","follow":true}`), "rate_limited")
	go func() { done <- w.writeNow("/tv/v2/title/follow", `{"title":"movie:2","follow":true}`) }()
	<-w.up.starts
	wantCode(t, w.writeNow("/tv/v2/title/follow", `{"title":"movie:3","follow":true}`), "rate_limited")
	close(hold)
	for i := 0; i < 2; i++ {
		wantState(t, <-done)
	}
	wantState(t, w.writeNow("/tv/v2/title/follow", `{"title":"movie:3","follow":true}`))
}

// An upstream reply over 16 KiB is an outage, not a success.
func TestWriteReplyCap(t *testing.T) {
	w := newWriteRig(t)
	w.up.set("POST /api/v1/hidden", answer{status: 201, body: `{"x":"` + strings.Repeat("a", 16*1024) + `"}`})
	wantCode(t, w.write("/tv/v2/title/hide", `{"title":"movie:1"}`), "upstream_unavailable")
}
