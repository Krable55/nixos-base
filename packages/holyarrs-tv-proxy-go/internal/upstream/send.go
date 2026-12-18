package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

// Write-call limits (pairing.v2 / actions.v2: writes are bounded and never retried).
const (
	SendTimeout  = 8 * time.Second
	SendBodyCap  = 16 * 1024
	SendReplyCap = 16 * 1024
	// SendPlanReplyCap bounds a reply read as a plan (SendRequest.Plan): a title delete's plan lists
	// every held or kept file, about 330 bytes an episode, so this is room for over 10 000 episodes.
	SendPlanReplyCap = 4 << 20
	// maxTitleID is the largest integer a JSON number carries exactly (2^53 - 1).
	maxTitleID = 1<<53 - 1
)

// WriteKey is the write credential. It is a distinct type so the read key of Config can never
// be passed where a write is made: Send takes only a WriteKey and never calls Config.Key.
type WriteKey struct{ key func() string }

// NewWriteKey wraps the function returning the write API key; it is called once per Send so a
// rotated key is picked up.
func NewWriteKey(key func() string) WriteKey { return WriteKey{key: key} }

// String and GoString keep the key function out of any log line.
func (WriteKey) String() string   { return "upstream.WriteKey{}" }
func (WriteKey) GoString() string { return "upstream.WriteKey{}" }

// SendClass is the fixed class of an upstream write answer. Mapping it to a TV error code is
// the caller's job (pairing.v2, actions.v2, request.v2, releases.v2).
type SendClass string

const (
	SendOK          SendClass = "ok"           // 200, 201, 202, 204
	SendBadRequest  SendClass = "bad_request"  // 400
	SendAuth        SendClass = "auth"         // 401, 403
	SendNotFound    SendClass = "not_found"    // 404
	SendConflict    SendClass = "conflict"     // 409
	SendRateLimited SendClass = "rate_limited" // 429
	SendUnavailable SendClass = "unavailable"  // anything else, redirects included
)

// writeMethods are the methods Send makes; GET stays with Do.
var writeMethods = map[string]bool{
	http.MethodPost: true, http.MethodPut: true, http.MethodPatch: true, http.MethodDelete: true,
}

// SendRequest is one write, sent exactly as given.
type SendRequest struct {
	// Method is POST, PUT, PATCH or DELETE.
	Method string
	// Path is an absolute path with an optional raw query, joined to the base URL's path; it
	// cannot leave the configured origin.
	Path string
	// Body is sent verbatim as application/json; empty means no body. At most SendBodyCap bytes.
	Body []byte
	// Timeout shortens SendTimeout when positive; it never lengthens it.
	Timeout time.Duration
	// Plan reads the reply as a stream of at most SendPlanReplyCap bytes instead of buffering at
	// most SendReplyCap: for a title delete, whose answer (200 or 409) is a plan naming every file.
	// Only the stable keys are kept, as for any reply; no file entry is held in memory.
	Plan bool
}

// SendResult is an upstream answer reduced to its status and the stable extra keys
// (pairing.v2: codes come from the status plus needs_force, title_id, health and part only).
// It holds no upstream text: free-text keys are reported as present or not, never by value.
type SendResult struct {
	Status     int
	Class      SendClass
	NeedsForce bool  // "needs_force": true
	Ready      bool  // "ready": true
	TitleID    int64 // "title_id" as a positive exact integer; 0 when HasTitleID is false
	HasTitleID bool
	HasHealth  bool // "health" present and not null
	HasReason  bool // "reason" present and not null
	HasPart    bool // "part" present and not null
	HasFiles   bool // "files" present and not null

	// 200 answer keys the write contracts read (actions.v2, request.v2, releases.v2).
	HeldAny      bool       // delete plan "held" is a non-empty array
	KeptAny      bool       // delete plan "kept" is a non-empty array
	Joined       bool       // ask "joined": true
	Already      bool       // ask "already": true
	SourceOff    bool       // "source_off": true
	OK           bool       // pause/resume "ok": true
	Following    bool       // follow "following": true
	HasFollowing bool       // follow "following" is a boolean
	Sending      bool       // Choice "sending": true
	HasNotSent   bool       // Choice "not_sent" present and not null (its text is never read)
	State        SendState  // "state", allowlisted; empty otherwise
	Action       SendAction // decide "action", allowlisted; empty otherwise

	// Delete plan "active_downloads" as a plain non-negative exact integer; 0 when
	// HasActiveDownloads is false.
	ActiveDownloads    int64
	HasActiveDownloads bool
}

// SendState is an allowlisted upstream "state" value.
type SendState string

const SendStateCleaned SendState = "cleaned"

// SendAction is an allowlisted upstream decide "action" value.
type SendAction string

const (
	SendActionStop   SendAction = "stop"
	SendActionSearch SendAction = "search"
)

// Send makes one write request to the configured HolyArrs origin with the write key. It never
// follows a redirect, never retries, sends at most SendBodyCap bytes, reads at most
// SendReplyCap bytes and ends within SendTimeout (or the caller's earlier deadline). Writes go to
// HolyArrs only: a client of any other credential refuses without reading a key or sending.
//
// Any HTTP answer yields a result whatever its status. An error (*Error only) means there was
// no usable answer: a refused request, a transport failure, a timeout, a cancelled caller
// (errors.Is(err, context.Canceled)), or a body over the cap, cut short or encoded.
func (c *Client) Send(ctx context.Context, cred WriteKey, r SendRequest) (res *SendResult, err error) {
	defer func() {
		if recover() != nil { // a transport or key function that panics is an outage, and says nothing
			res, err = nil, fail(KindUnavailable)
		}
	}()
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil, c.ended(ctx, nil)
	}
	if c.credential != HolyArrs || !writeMethods[r.Method] || len(r.Body) > SendBodyCap {
		return nil, fail(KindUnavailable)
	}
	target, ok := c.target(r.Path)
	if !ok {
		return nil, fail(KindUnavailable)
	}
	if cred.key == nil {
		return nil, fail(KindUnavailable)
	}
	secret := cred.key()
	if !c.credential.Accepts(secret) {
		return nil, fail(KindUnavailable)
	}
	timeout := SendTimeout
	if r.Timeout > 0 && r.Timeout < timeout {
		timeout = r.Timeout
	}
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var body io.Reader
	if len(r.Body) > 0 {
		body = bytes.NewReader(append([]byte(nil), r.Body...))
	}
	req, rerr := http.NewRequestWithContext(dctx, r.Method, target.String(), body)
	if rerr != nil {
		return nil, fail(KindUnavailable)
	}
	// This package owns the header set, as in Do.
	req.Header = http.Header{"Accept": {jsonAccept}, "User-Agent": {UserAgent}}
	c.credential.authorize(req.Header, secret)
	if body != nil {
		req.Header.Set("Content-Type", jsonAccept)
	}
	req.Host = target.Host
	req.GetBody = nil // nothing may resend it

	resp, derr := c.http.Do(req)
	if derr != nil {
		return nil, c.ended(ctx, dctx) // the error itself holds the URL: it is dropped
	}
	defer resp.Body.Close()
	stop := context.AfterFunc(dctx, func() { resp.Body.Close() })
	defer stop()

	for _, enc := range resp.Header.Values("Content-Encoding") {
		if enc != "identity" {
			return nil, fail(KindUnavailable)
		}
	}
	out := &SendResult{Status: resp.StatusCode, Class: sendClass(resp.StatusCode)}
	if r.Plan {
		if err := out.planExtras(resp.Body, resp.ContentLength); err != nil {
			if err == errUnusable {
				return nil, fail(KindUnavailable)
			}
			return nil, c.ended(ctx, dctx)
		}
		if dctx.Err() != nil {
			return nil, c.ended(ctx, dctx)
		}
		return out, nil
	}
	if resp.ContentLength > SendReplyCap {
		return nil, fail(KindUnavailable)
	}
	raw, over, berr := readBody(resp.Body, resp.ContentLength, SendReplyCap, false)
	if berr != nil || dctx.Err() != nil {
		return nil, c.ended(ctx, dctx)
	}
	if over || len(raw) > SendReplyCap || (resp.ContentLength >= 0 && int64(len(raw)) != resp.ContentLength) {
		return nil, fail(KindUnavailable)
	}
	out.extras(raw)
	return out, nil
}

func sendClass(status int) SendClass {
	switch status {
	case 200, 201, 202, 204:
		return SendOK
	case 400:
		return SendBadRequest
	case 401, 403:
		return SendAuth
	case 404:
		return SendNotFound
	case 409:
		return SendConflict
	case 429:
		return SendRateLimited
	}
	return SendUnavailable
}

// extras reads the stable keys of a JSON object body; anything else leaves them unset. Values
// of free-text keys are looked at only to tell null from present and are not kept.
func (s *SendResult) extras(raw []byte) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return
	}
	s.extrasOf(obj)
	s.HeldAny, s.KeptAny = nonEmptyArray(obj["held"]), nonEmptyArray(obj["kept"])
}

// extrasOf sets every stable key but held and kept from the members of one JSON object.
func (s *SendResult) extrasOf(obj map[string]json.RawMessage) {
	present := func(k string) bool { v, ok := obj[k]; return ok && string(v) != "null" }
	s.NeedsForce = string(obj["needs_force"]) == "true"
	s.Ready = string(obj["ready"]) == "true"
	s.HasHealth, s.HasReason, s.HasPart, s.HasFiles = present("health"), present("reason"), present("part"), present("files")
	if id, ok := titleID(obj["title_id"]); ok {
		s.TitleID, s.HasTitleID = id, true
	}
	isTrue := func(k string) bool { return string(obj[k]) == "true" }
	s.Joined, s.Already, s.OK, s.Sending = isTrue("joined"), isTrue("already"), isTrue("ok"), isTrue("sending")
	s.SourceOff = isTrue("source_off")
	s.HasNotSent = present("not_sent")
	if f := string(obj["following"]); f == "true" || f == "false" {
		s.Following, s.HasFollowing = f == "true", true
	}
	if enumString(obj["state"], string(SendStateCleaned)) {
		s.State = SendStateCleaned
	}
	if v, ok := enumOf(obj["action"], string(SendActionStop), string(SendActionSearch)); ok {
		s.Action = SendAction(v)
	}
	if v := obj["active_downloads"]; string(v) == "0" {
		s.ActiveDownloads, s.HasActiveDownloads = 0, true
	} else if n, ok := titleID(v); ok {
		s.ActiveDownloads, s.HasActiveDownloads = n, true
	}
}

// nonEmptyArray reports a JSON array with at least one element; its elements are not kept.
func nonEmptyArray(v json.RawMessage) bool {
	var a []json.RawMessage
	return len(v) > 0 && v[0] == '[' && json.Unmarshal(v, &a) == nil && len(a) > 0
}

func enumString(v json.RawMessage, want string) bool {
	_, ok := enumOf(v, want)
	return ok
}

// enumOf returns the JSON string v only when it is exactly one of allowed.
func enumOf(v json.RawMessage, allowed ...string) (string, bool) {
	var s string
	if len(v) == 0 || v[0] != '"' || json.Unmarshal(v, &s) != nil {
		return "", false
	}
	for _, a := range allowed {
		if s == a {
			return a, true
		}
	}
	return "", false
}

// titleID accepts only a plain positive decimal integer that a JSON number carries exactly.
func titleID(v json.RawMessage) (int64, bool) {
	if len(v) == 0 || len(v) > 16 || v[0] < '1' || v[0] > '9' {
		return 0, false
	}
	var n int64
	for _, ch := range v {
		if ch < '0' || ch > '9' {
			return 0, false
		}
		n = n*10 + int64(ch-'0')
	}
	if n > maxTitleID {
		return 0, false
	}
	return n, true
}
