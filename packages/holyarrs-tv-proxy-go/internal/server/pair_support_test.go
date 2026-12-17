package server

import (
	"encoding/json"
	"regexp"
	"strconv"
	"sync/atomic"
	"time"
)

// pairing.v2 test support: the write-contract error bodies, a steppable monotonic clock and raw
// POST builders.

const textPlain = "text/plain;charset=UTF-8"

var (
	writeErr = map[int]string{
		400: errorBody("bad_request", "The request is not allowed.", false),
		401: errorBody("unpaired", "Pair this TV to make changes.", false),
		404: errorBody("not_found", "Not found.", false),
		405: errorBody("method_not_allowed", "Only POST is allowed.", false),
		411: errorBody("length_required", "The request needs a length.", false),
		413: errorBody("payload_too_large", "The request is too large.", false),
		415: errorBody("unsupported_media_type", "The request type is not allowed.", false),
		429: errorBody("rate_limited", "Too many changes. Try again shortly.", true),
		500: errorBody("internal", "The proxy failed.", false),
	}
	pairErr = func() map[int]string {
		m := map[int]string{}
		for k, v := range writeErr {
			m[k] = v
		}
		m[429] = errorBody("rate_limited", "Too many pairing attempts. Try again shortly.", true)
		return m
	}()

	userCodeRe = regexp.MustCompile(`^[BCDFGHJKLMNPQRSTVWXZ]{8}$`)
	secretRe   = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
)

// stepClock is realClock with a monotonic offset a test can advance.
type stepClock struct{ off atomic.Int64 }

func (c *stepClock) advance(d time.Duration) { c.off.Add(int64(d)) }

func (c *stepClock) edit(cfg *Config) {
	mono := cfg.Clock.Mono
	cfg.Clock.Mono = func() time.Duration { return mono() + time.Duration(c.off.Load()) }
}

// post is a raw POST of body to target on the rig's Host with the given Content-Type
// ("" for none) and extra header lines.
func (r *rig) post(target, ctype, body string, extra ...string) *resp {
	r.t.Helper()
	h := []string{"Content-Length: " + strconv.Itoa(len(body))}
	if ctype != "" {
		h = append(h, "Content-Type: "+ctype)
	}
	raw := r.request("POST", target, append(h, extra...)...) + body
	return r.send(raw, "POST")
}

type started struct {
	SchemaVersion           int    `json:"schema_version"`
	UserCode                string `json:"user_code"`
	DeviceCode              string `json:"device_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// start runs pair/start and decodes its answer.
func (r *rig) start() started {
	r.t.Helper()
	got := r.post("/tv/v2/pair/start", textPlain, "{}", "Origin: null")
	if got.status != 200 {
		r.t.Fatalf("pair/start: %d %q", got.status, got.body)
	}
	var s started
	if err := json.Unmarshal(got.body, &s); err != nil {
		r.t.Fatal(err)
	}
	return s
}

type polled struct {
	status int
	Status string `json:"status"`
	Token  string `json:"pairing_token"`
	keys   map[string]any
}

func (r *rig) poll(device string) polled {
	r.t.Helper()
	got := r.post("/tv/v2/pair/poll", textPlain, `{"device_code":"`+device+`"}`, "Origin: null")
	var p polled
	p.status = got.status
	if got.status == 200 {
		if err := json.Unmarshal(got.body, &p); err != nil {
			r.t.Fatal(err)
		}
		_ = json.Unmarshal(got.body, &p.keys)
		if got.header.Get("Cache-Control") != "no-store" {
			r.t.Fatalf("poll answer without no-store: %q", got.head)
		}
	}
	return p
}
