package server

import (
	"encoding/json"
	"net/http"
	"regexp"

	"holyarrs-tv-proxy-go/internal/contract"
	"holyarrs-tv-proxy-go/internal/pair"
)

// pairing.v2 TV routes: pair/start and pair/poll. No pairing route calls upstream. Codes and
// tokens leave only in these answers' bodies and are never logged.

const (
	startBurst  = 3
	startRefill = 1.0 / 200 // tokens a second: 1 every 200 s
)

// verifyHost is the Host shape the contract's verification_uri allows.
var verifyHost = regexp.MustCompile(`^[a-z0-9.-]{1,63}(:[0-9]{1,5})?$`)

type pairStarted struct {
	SchemaVersion           int    `json:"schema_version"`
	UserCode                string `json:"user_code"`
	DeviceCode              string `json:"device_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// pairStart answers POST /tv/v2/pair/start; body {}.
func (s *Server) pairStart(p *reply, r *http.Request, fields map[string]json.RawMessage) {
	if len(fields) != 0 {
		p.error(400, writeErrors)
		return
	}
	if !s.startLimit.Take() {
		p.error(429, pairErrors)
		return
	}
	// r.Host passed the allowlist; it must also fit the contract's URI shape.
	if !verifyHost.MatchString(r.Host) {
		s.log(Error, "internal error: host")
		p.error(500, writeErrors)
		return
	}
	st, err := s.pairs.Start()
	if err != nil {
		s.log(Error, "internal error: entropy")
		p.error(500, writeErrors)
		return
	}
	uri := "http://" + r.Host + "/pair"
	body, err := contract.Encode(pairStarted{SchemaVersion: 2, UserCode: st.UserCode, DeviceCode: st.DeviceCode,
		VerificationURI: uri, VerificationURIComplete: uri + "?code=" + st.UserCode,
		ExpiresIn: int(pair.CodeLifetime.Seconds()), Interval: int(pair.Interval.Seconds())})
	if err != nil {
		p.error(500, writeErrors)
		return
	}
	p.json(200, body)
}

type pairPolled struct {
	SchemaVersion int    `json:"schema_version"`
	Status        string `json:"status"`
	PairingToken  string `json:"pairing_token,omitempty"`
}

// pairPoll answers POST /tv/v2/pair/poll; body {"device_code"}. The store holds each device
// code to one poll per pair.Interval (slow_down). An approved code is consumed here: the token is
// minted and returned once, and any later poll of that code is expired. A lost race for the
// consume answers expired too.
func (s *Server) pairPoll(p *reply, fields map[string]json.RawMessage) {
	device, ok := onlyString(fields, "device_code", secretPattern)
	if !ok {
		p.error(400, writeErrors)
		return
	}
	out := pairPolled{SchemaVersion: 2, Status: s.pairs.Poll(device).String()}
	if out.Status == pair.Approved.String() {
		if tok, ok := s.pairs.Consume(device); ok {
			out.PairingToken = tok
		} else {
			out.Status = pair.Expired.String()
		}
	}
	body, err := contract.Encode(out)
	if err != nil {
		p.error(500, writeErrors)
		return
	}
	p.json(200, body)
}
