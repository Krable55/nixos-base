package server

import (
	"context"
	"testing"
)

// pairing.v2 slice: Shutdown and Close forget every pairing token and any pending code.
func TestPairShutdownRevokes(t *testing.T) {
	for _, graceful := range []bool{true, false} {
		clk := &stepClock{}
		r := newRig(t, clk.edit)
		tok := r.pairToken(clk)
		pending := r.start()
		if !r.srv.pairs.Valid(tok) {
			t.Fatal("token not live before shutdown")
		}
		if graceful {
			_ = r.srv.Shutdown(context.Background())
		} else {
			_ = r.srv.Close()
		}
		if r.srv.pairs.Valid(tok) || r.srv.pairs.Len() != 0 {
			t.Fatalf("graceful=%v: token survived shutdown", graceful)
		}
		if _, err := r.srv.pairs.Nonce(pending.UserCode); err == nil {
			t.Fatalf("graceful=%v: pending code survived shutdown", graceful)
		}
	}
}
