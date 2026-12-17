package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"time"
	"unicode/utf8"

	"holyarrs-tv-proxy-go/internal/catalog"
	"holyarrs-tv-proxy-go/internal/contract"
	"holyarrs-tv-proxy-go/internal/route"
)

// pairing.v2 write rules: every TV write route (the two pairing routes and every future paired
// write) is a POST of a small strict JSON object, checked in the contract's order before any
// handler runs. Nothing a request carries reaches a header, an error body or a log line.

const (
	writeType    = "text/plain;charset=UTF-8" // what Chrome 38 XHR sends for a string body
	maxWriteBody = 2048
)

// secretPattern is the shape of a device code and a pairing token: 256 bits, base64url.
var secretPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// writeErrors is the write contracts' table: fixed codes and fixed proxy text (the catalog's, so a
// refusal here and one from a write handler read the same).
var writeErrors = catalog.WriteErrors

// pairErrors words the pair-start limit.
var pairErrors = writeErrors.With(contract.Table{
	429: {Code: "rate_limited", Message: "Too many pairing attempts. Try again shortly.", Retryable: true},
})

// closeUnread marks the connection to close when a body may still be on the wire, so none of it
// is ever read as a next request.
func closeUnread(p *reply, r *http.Request) {
	if len(r.TransferEncoding) > 0 || r.ContentLength != 0 {
		p.w.Header()["Connection"] = []string{"close"}
	}
}

// serveWrite applies write rules 1 to 6 to a TV write route, then hands the body's fields on.
func (s *Server) serveWrite(p *reply, r *http.Request, res route.Result) {
	p.noStore = true
	// 1. Method, before every guard.
	if r.Method != http.MethodPost {
		closeUnread(p, r)
		p.w.Header()["Allow"] = []string{"POST"}
		p.error(405, writeErrors)
		return
	}
	// 2. Host and Origin exactly as for reads, with the reads' answer.
	hostOK, originOK, nullOrigin := s.readGuards(r)
	p.cors = hostOK && nullOrigin && res.CORSPath
	if !hostOK || !originOK {
		closeUnread(p, r)
		p.error(403, contract.General)
		return
	}
	// 3. The raw target is exactly the route.
	if res.Status != 200 {
		closeUnread(p, r)
		p.error(400, writeErrors)
		return
	}
	// 4 and 5. Content-Type, then framing.
	if ct := r.Header["Content-Type"]; len(ct) != 1 || ct[0] != writeType {
		closeUnread(p, r)
		p.error(415, writeErrors)
		return
	}
	if len(r.TransferEncoding) > 0 || len(r.Header["Content-Length"]) != 1 || r.ContentLength < 0 {
		closeUnread(p, r)
		p.error(411, writeErrors)
		return
	}
	if r.ContentLength > maxWriteBody {
		closeUnread(p, r)
		p.error(413, writeErrors)
		return
	}
	// 6. Strict UTF-8 JSON: one object, no duplicate keys, no null.
	body, ok := readBody(p, r)
	if !ok {
		closeUnread(p, r)
		p.error(400, writeErrors)
		return
	}
	fields, ok := strictObject(body)
	if !ok {
		p.error(400, writeErrors)
		return
	}
	switch res.Kind {
	case route.KindPairStart:
		s.pairStart(p, r, fields)
	case route.KindPairPoll:
		s.pairPoll(p, fields)
	default:
		s.pairedWrite(p, r, res, fields)
	}
}

// readGuards is the reads' Host and Origin rule: an allowlisted Host on an origin-form target,
// and no Origin or exactly one "null".
func (s *Server) readGuards(r *http.Request) (hostOK, originOK, nullOrigin bool) {
	hostOK = len(r.RequestURI) > 0 && r.RequestURI[0] == '/' && s.hostAllowed(r.Host)
	origins := r.Header.Values("Origin")
	nullOrigin = len(origins) == 1 && origins[0] == "null"
	return hostOK, len(origins) == 0 || nullOrigin, nullOrigin
}

// readBody reads exactly Content-Length bytes (already bounded) under the reply's deadline.
func readBody(p *reply, r *http.Request) ([]byte, bool) {
	_ = p.rc.SetReadDeadline(p.now().Add(p.write))
	defer func() { _ = p.rc.SetReadDeadline(time.Time{}) }()
	buf := make([]byte, r.ContentLength)
	if _, err := io.ReadFull(r.Body, buf); err != nil {
		return nil, false
	}
	return buf, true
}

// strictObject decodes body as one JSON object of strict UTF-8 with no duplicate key and no
// null at any depth, and returns its top-level members undecoded.
func strictObject(body []byte) (map[string]json.RawMessage, bool) {
	if !utf8.Valid(body) || !strictValue(json.NewDecoder(bytes.NewReader(body)), true) {
		return nil, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		return nil, false
	}
	return fields, true
}

// strictValue walks one whole JSON text token by token; top demands an object and nothing after.
func strictValue(dec *json.Decoder, top bool) bool {
	tok, err := dec.Token()
	if err != nil || tok == nil {
		return false
	}
	d, isDelim := tok.(json.Delim)
	if top && d != '{' {
		return false
	}
	if isDelim {
		switch d {
		case '{':
			seen := map[string]bool{}
			for dec.More() {
				k, err := dec.Token()
				key, isKey := k.(string)
				if err != nil || !isKey || seen[key] {
					return false
				}
				seen[key] = true
				if !strictValue(dec, false) {
					return false
				}
			}
		case '[':
			for dec.More() {
				if !strictValue(dec, false) {
					return false
				}
			}
		default:
			return false
		}
		if _, err := dec.Token(); err != nil { // the closing delimiter
			return false
		}
	}
	if top {
		_, err := dec.Token()
		return err == io.EOF
	}
	return true
}

// onlyString is the single member key of fields as a string matching re.
func onlyString(fields map[string]json.RawMessage, key string, re *regexp.Regexp) (string, bool) {
	raw, ok := fields[key]
	if !ok || len(fields) != 1 {
		return "", false
	}
	var v string
	if json.Unmarshal(raw, &v) != nil || !re.MatchString(v) {
		return "", false
	}
	return v, true
}

// writeRoute is one paired write: the exact body key sets it takes besides pairing_token (any one
// of shapes), and its handler, which sees neither the token nor any request that failed rules 1
// to 8.
type writeRoute struct {
	shapes [][]string
	handle func(s *Server, p *reply, r *http.Request, res route.Result, fields map[string]json.RawMessage)
}

// pairedWrites holds every paired write route by kind (actions.v2, request.v2, releases.v2). A Post
// route that is not pairing and has no entry answers 404 once its token passes.
var pairedWrites = map[route.Kind]writeRoute{
	route.KindDownloadAction: {shapes: [][]string{{"id", "action"}}, handle: (*Server).catalogWrite},
	route.KindRequestWrite: {shapes: [][]string{
		{"mode", "title", "folder", "rules"},
		{"mode", "title", "folder", "rules", "seasons", "new_seasons", "order", "details"},
		{"mode", "title"},
		{"mode", "title", "scope"},
	}, handle: (*Server).catalogWrite},
	route.KindReleaseSearch: {shapes: [][]string{{"scope"}}, handle: (*Server).catalogWrite},
	route.KindReleasePick:   {shapes: [][]string{{"release"}}, handle: (*Server).catalogWrite},
	route.KindReleaseNever:  {shapes: [][]string{{"release"}}, handle: (*Server).catalogWrite},
	route.KindReleaseBlock:  {shapes: [][]string{{"release"}}, handle: (*Server).catalogWrite},
	route.KindTitleFollow:   {shapes: [][]string{{"title", "follow"}}, handle: (*Server).catalogWrite},
	route.KindTitleHide:     {shapes: [][]string{{"title"}}, handle: (*Server).catalogWrite},
	route.KindTitleDelete:   {shapes: [][]string{{"title"}}, handle: (*Server).catalogWrite},
}

// catalogWrite hands a checked write to the catalog. The request context is detached there: a
// write the TV stops waiting for still completes within the upstream write timeout.
func (s *Server) catalogWrite(p *reply, r *http.Request, res route.Result, fields map[string]json.RawMessage) {
	a := s.cat.Write(r.Context(), res.Kind, fields)
	if a.Status == 200 {
		p.json(200, a.Body)
		return
	}
	p.error(a.Status, a.Errors)
}

// pairedWrite is where every TV write route other than pairing lands, so the token check runs
// before any write handler can.
func (s *Server) pairedWrite(p *reply, r *http.Request, res route.Result, fields map[string]json.RawMessage) {
	wr, known := pairedWrites[res.Kind]
	// 6. Exactly one of the route's key sets (pairing_token may be missing: that is rule 7's).
	if known && !anyShape(fields, wr.shapes) {
		p.error(400, writeErrors)
		return
	}
	// 7. A live pairing token, compared in constant time by the store.
	if !s.paired(fields) {
		p.error(401, writeErrors)
		return
	}
	delete(fields, tokenKey)
	// 8. Writes off, or a write route with no handler, looks absent.
	if !known || !s.cfg.Writes {
		p.error(404, writeErrors)
		return
	}
	wr.handle(s, p, r, res, fields)
}

func anyShape(fields map[string]json.RawMessage, shapes [][]string) bool {
	for _, keys := range shapes {
		if exactKeys(fields, keys) {
			return true
		}
	}
	return false
}

const tokenKey = "pairing_token"

// exactKeys: every member of fields is pairing_token or one of keys, and every key is present.
func exactKeys(fields map[string]json.RawMessage, keys []string) bool {
	n := len(fields)
	if _, ok := fields[tokenKey]; ok {
		n--
	}
	if n != len(keys) {
		return false
	}
	for _, k := range keys {
		if _, ok := fields[k]; !ok || k == tokenKey {
			return false
		}
	}
	return true
}

// paired reports whether fields carry a live pairing token. Only its public shape is checked
// before the store's constant-time comparison; any other value fails closed.
func (s *Server) paired(fields map[string]json.RawMessage) bool {
	raw, ok := fields[tokenKey]
	if !ok {
		return false
	}
	var tok string
	if json.Unmarshal(raw, &tok) != nil || !secretPattern.MatchString(tok) {
		return false
	}
	return s.pairs.Valid(tok)
}
