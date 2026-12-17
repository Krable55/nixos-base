package server

import (
	"errors"
	"html"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"

	"holyarrs-tv-proxy-go/internal/pair"
	"holyarrs-tv-proxy-go/internal/route"
)

// pairing.v2 phone routes: GET /pair?code= (the approval page) and POST /pair/approve (its form).
// They answer only allowlisted Hosts and peers on the local network, always with fixed HTML and
// headers that forbid framing, caching, referrers and every subresource. The page carries the
// user code and a single-use nonce, never a device code or token.

const (
	htmlType     = "text/html; charset=utf-8"
	formType     = "application/x-www-form-urlencoded" // what a browser form posts
	maxFormBody  = 256
	phoneBurst   = 10
	phoneRefill  = 10.0 / 60 // tokens a second: 10 a minute
	phonePolicy  = "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"
	phoneRestart = "Start pairing again on the TV."
)

// phoneText is the fixed sentence of each phone refusal.
var phoneText = map[int]string{
	400: "This pairing link is not valid. " + phoneRestart,
	403: "This request is not allowed.",
	404: "This code has expired or is not valid. " + phoneRestart,
	405: "This request is not allowed.",
	411: "This request is not allowed.",
	413: "This request is not allowed.",
	415: "This request is not allowed.",
	429: "Too many tries. Wait a minute and try again.",
	500: "Something went wrong. " + phoneRestart,
}

// localPeer reports whether a remote address is a loopback, private or link-local IP. Anything
// that does not parse as IP:port is refused.
func localPeer(remote string) bool {
	ap, err := netip.ParseAddrPort(remote)
	if err != nil {
		return false
	}
	a := ap.Addr().Unmap()
	return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast()
}

// htmlPage is the fixed page shell around already-safe inner HTML.
func htmlPage(inner string) []byte {
	return []byte(`<!DOCTYPE html><html><head><meta charset="utf-8">` +
		`<meta name="viewport" content="width=device-width,initial-scale=1">` +
		`<title>HolyArrs TV pairing</title>` +
		`<style>body{font:18px sans-serif;margin:2em auto;max-width:28em;padding:0 1em}` +
		`button{font-size:1.1em;margin:.5em .5em 0 0;padding:.6em 1.4em}code{font-size:1.6em;letter-spacing:.15em}</style>` +
		`</head><body>` + inner + `</body></html>`)
}

func (p *reply) phoneText(status int) {
	t, ok := phoneText[status]
	if !ok {
		status, t = 500, phoneText[500]
	}
	p.send(status, htmlType, htmlPage("<p>"+html.EscapeString(t)+"</p>"))
}

// servePhone applies the phone routes' guards, in order: method, Host and Origin, local peer,
// exact target, then the route.
func (s *Server) servePhone(p *reply, r *http.Request, res route.Result) {
	p.noStore, p.phone = true, true
	want := http.MethodGet
	if res.Post {
		want = http.MethodPost
	}
	if r.Method != want {
		closeUnread(p, r)
		p.w.Header()["Allow"] = []string{want}
		p.phoneText(405)
		return
	}
	hostOK := len(r.RequestURI) > 0 && r.RequestURI[0] == '/' && s.hostAllowed(r.Host)
	origins := r.Header.Values("Origin")
	originOK := len(origins) == 0 || len(origins) == 1 && origins[0] == "http://"+r.Host
	if !hostOK || !originOK || !localPeer(r.RemoteAddr) {
		closeUnread(p, r)
		p.phoneText(403)
		return
	}
	if res.Status != 200 {
		closeUnread(p, r)
		p.phoneText(400)
		return
	}
	if res.Kind == route.KindPairApprove {
		s.pairApprove(p, r)
		return
	}
	if len(r.TransferEncoding) > 0 || r.ContentLength != 0 {
		closeUnread(p, r)
		p.phoneText(400)
		return
	}
	s.pairPage(p, res.Args[0])
}

// pairPage answers GET /pair?code=: the code and one form with a fresh nonce bound to it.
func (s *Server) pairPage(p *reply, user string) {
	if !s.pageLimit.Take() {
		p.phoneText(429)
		return
	}
	n, err := s.pairs.Nonce(user)
	switch {
	case errors.Is(err, pair.ErrRefused):
		p.phoneText(404)
		return
	case err != nil:
		s.log(Error, "internal error: entropy")
		p.phoneText(500)
		return
	}
	// user matched the route's [B-Z]{8} and n is base64url: escaping changes nothing, defensively.
	u, nv := html.EscapeString(user), html.EscapeString(n)
	p.send(200, htmlType, htmlPage(`<h1>Pair a TV</h1><p>Check the TV shows this code:</p><p><code>`+u+`</code></p>`+
		`<form method="post" action="/pair/approve">`+
		`<input type="hidden" name="code" value="`+u+`">`+
		`<input type="hidden" name="nonce" value="`+nv+`">`+
		`<button type="submit" name="decision" value="approve">Allow</button>`+
		`<button type="submit" name="decision" value="deny">Deny</button>`+
		`</form><p>Allowing lets that TV make changes in HolyArrs.</p>`))
}

// pairApprove answers POST /pair/approve: framing, the attempt limit, a strict form of exactly
// code, nonce and decision, then the store's decision. Any refusal changes nothing.
func (s *Server) pairApprove(p *reply, r *http.Request) {
	if ct := r.Header["Content-Type"]; len(ct) != 1 || ct[0] != formType {
		closeUnread(p, r)
		p.phoneText(415)
		return
	}
	if len(r.TransferEncoding) > 0 || len(r.Header["Content-Length"]) != 1 || r.ContentLength < 0 {
		closeUnread(p, r)
		p.phoneText(411)
		return
	}
	if r.ContentLength > maxFormBody {
		closeUnread(p, r)
		p.phoneText(413)
		return
	}
	if !s.approveLimit.Take() {
		closeUnread(p, r)
		p.phoneText(429)
		return
	}
	body, ok := readBody(p, r)
	if !ok {
		closeUnread(p, r)
		p.phoneText(400)
		return
	}
	user, n, approve, ok := parseDecision(body)
	if !ok {
		p.phoneText(400)
		return
	}
	if err := s.pairs.Decide(user, n, approve); err != nil {
		p.phoneText(403)
		return
	}
	if approve {
		s.log(Info, "pair: approved")
		p.send(200, htmlType, htmlPage("<h1>TV paired</h1><p>You can close this page. The TV finishes on its own.</p>"))
		return
	}
	s.log(Info, "pair: denied")
	p.send(200, htmlType, htmlPage("<h1>Pairing denied</h1><p>You can close this page.</p>"))
}

var (
	formChars   = regexp.MustCompile(`^[A-Za-z0-9_&=-]{1,256}$`) // no escapes, no '+', no ';'
	userPattern = regexp.MustCompile(`^[BCDFGHJKLMNPQRSTVWXZ]{8}$`)
)

// parseDecision reads a form of exactly code, nonce and decision, once each, with no escapes.
func parseDecision(body []byte) (user, n string, approve, ok bool) {
	if !formChars.Match(body) {
		return "", "", false, false
	}
	v, err := url.ParseQuery(string(body))
	if err != nil || len(v) != 3 || len(v["code"]) != 1 || len(v["nonce"]) != 1 || len(v["decision"]) != 1 {
		return "", "", false, false
	}
	user, n = v["code"][0], v["nonce"][0]
	if !userPattern.MatchString(user) || !secretPattern.MatchString(n) {
		return "", "", false, false
	}
	switch v["decision"][0] {
	case "approve":
		return user, n, true, true
	case "deny":
		return user, n, false, true
	}
	return "", "", false, false
}
