package server

import (
	"testing"
	"time"
)

// decide approves or denies the pending code through the store, as the phone form would.
func (r *rig) decide(user string, approve bool) {
	r.t.Helper()
	n, err := r.srv.pairs.Nonce(user)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := r.srv.pairs.Decide(user, n, approve); err != nil {
		r.t.Fatal(err)
	}
}

func wantPoll(t *testing.T, p polled, status string) {
	t.Helper()
	if p.status != 200 || p.Status != status || len(p.keys) != 2 || p.keys["schema_version"] != float64(2) {
		t.Fatalf("poll = %d %+v, want %q", p.status, p.keys, status)
	}
}

// pairing.v2 slice: pending until decided, slow_down under the 5 s interval per device code,
// the token exactly once on approval, then expired.
func TestPairPollApproved(t *testing.T) {
	clk := &stepClock{}
	r := newRig(t, clk.edit)
	s := r.start()
	wantPoll(t, r.poll(s.DeviceCode), "slow_down") // the start itself counts as the last poll
	clk.advance(5 * time.Second)
	wantPoll(t, r.poll(s.DeviceCode), "pending")
	clk.advance(4 * time.Second)
	wantPoll(t, r.poll(s.DeviceCode), "slow_down")
	clk.advance(5 * time.Second)
	r.decide(s.UserCode, true)
	p := r.poll(s.DeviceCode)
	if p.status != 200 || p.Status != "approved" || !secretRe.MatchString(p.Token) || len(p.keys) != 3 {
		t.Fatalf("approved poll = %+v", p)
	}
	if !r.srv.pairs.Valid(p.Token) {
		t.Fatal("handed-out token is not live")
	}
	clk.advance(5 * time.Second)
	wantPoll(t, r.poll(s.DeviceCode), "expired")
	checkLogs(t, r.log.all(), p.Token, s.DeviceCode, s.UserCode)
}

func TestPairPollDeniedAndUnknown(t *testing.T) {
	clk := &stepClock{}
	r := newRig(t, clk.edit)
	s := r.start()
	clk.advance(5 * time.Second)
	r.decide(s.UserCode, false)
	wantPoll(t, r.poll(s.DeviceCode), "denied")
	if r.srv.pairs.Len() != 0 {
		t.Fatal("deny minted a token")
	}
	wantPoll(t, r.poll("Zm9vYmFyLWRldmljZS1jb2RlLWV4YW1wbGUtMDEyMzQ"), "expired")
	// A new start replaces the pending code: the old device code is expired.
	s2 := r.start()
	wantPoll(t, r.poll(s.DeviceCode), "expired")
	clk.advance(601 * time.Second)
	wantPoll(t, r.poll(s2.DeviceCode), "expired")
}
