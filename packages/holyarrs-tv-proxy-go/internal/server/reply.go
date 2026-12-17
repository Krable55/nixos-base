package server

import (
	"net/http"
	"strconv"
	"time"

	"holyarrs-tv-proxy-go/internal/contract"
)

const jsonType = "application/json; charset=utf-8"

// reply is one answer in the making: Python's Handler flags plus the answered guard. No header
// value it sends ever comes from the request.
type reply struct {
	w        http.ResponseWriter
	r        *http.Request
	rc       *http.ResponseController
	write    time.Duration
	now      func() time.Time
	answered bool // a head is on its way: nothing else may be written as a new answer
	cors     bool
	noStore  bool
	phone    bool // a pairing.v2 phone page: no framing, referrer or subresource
}

func newReply(w http.ResponseWriter, r *http.Request, write time.Duration, now func() time.Time) *reply {
	return &reply{w: w, r: r, rc: http.NewResponseController(w), write: write, now: now}
}

// head writes status with Content-Type, the security and flag headers and, when length >= 0,
// Content-Length. Date is suppressed: Python sends none.
func (p *reply) head(status int, ctype string, length int64) {
	p.answered = true
	h := p.w.Header()
	h["Content-Type"] = []string{ctype}
	if length >= 0 {
		h["Content-Length"] = []string{strconv.FormatInt(length, 10)}
	}
	h["X-Content-Type-Options"] = []string{"nosniff"}
	p.flagHeaders(h)
	h["Date"] = nil
	p.w.WriteHeader(status)
}

func (p *reply) flagHeaders(h http.Header) {
	if p.noStore {
		h["Cache-Control"] = []string{"no-store"}
	}
	if p.phone {
		h["Content-Security-Policy"] = []string{phonePolicy}
		h["X-Frame-Options"] = []string{"DENY"}
		h["Referrer-Policy"] = []string{"no-referrer"}
	}
	if p.cors {
		h["Access-Control-Allow-Origin"] = []string{"null"}
		h["Vary"] = []string{"Origin"}
	}
}

// send is Python's Handler.reply.
func (p *reply) send(status int, ctype string, body []byte) {
	if p.answered {
		return
	}
	_ = p.rc.SetWriteDeadline(p.now().Add(p.write))
	p.head(status, ctype, int64(len(body)))
	_, _ = p.w.Write(body) // net/http drops it for HEAD and keeps Content-Length

}

func (p *reply) json(status int, body []byte) { p.send(status, jsonType, body) }

// error is Python's reply_error with the given wording table.
func (p *reply) error(status int, t contract.Table) {
	body, ok := t.Body(status)
	if !ok {
		status, body = 500, mustBody(contract.General, 500)
	}
	p.json(status, body)
}

func mustBody(t contract.Table, status int) []byte {
	b, ok := t.Body(status)
	if !ok {
		panic("server: no error body")
	}
	return b
}
