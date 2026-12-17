package server

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"holyarrs-tv-proxy-go/internal/contract"
	"holyarrs-tv-proxy-go/internal/media/relay"
	"holyarrs-tv-proxy-go/internal/media/stream"
)

// abort ends the connection without a clean end of the answer: net/http closes it, writes no
// chunk terminator and logs nothing.
func abort() { panic(http.ErrAbortHandler) }

// mediaRefused answers a relay refusal that came before any head (plan §6).
func (s *Server) mediaRefused(p *reply, label string, err error) {
	status, reason := 500, "internal"
	var re *relay.Error
	if errors.As(err, &re) {
		status, reason = re.Status(), re.Reason()
	}
	switch status {
	case 0:
		s.log(Info, label+": client left")
		abort()
	case 502:
		// A playlist failure was logged by the reader (Python's "upstream hls playlist").
		if !errors.Is(err, relay.ErrPlaylist) {
			s.log(Warning, "upstream "+label+": "+reason)
		}
	case 404, 416, 429:
	default:
		s.log(Error, "internal error: media")
		status = 500
	}
	p.error(status, contract.General)
}

// mediaWriter flushes every chunk to the wire and lets the stream set per-chunk deadlines.
type mediaWriter struct {
	w  http.ResponseWriter
	rc *http.ResponseController
}

func (m mediaWriter) Write(b []byte) (int, error) {
	n, err := m.w.Write(b)
	if err == nil {
		err = m.rc.Flush()
	}
	return n, err
}

func (m mediaWriter) SetWriteDeadline(t time.Time) error { return m.rc.SetWriteDeadline(t) }

// media writes a prepared answer: the plan's head, then the copy. Media.Close always runs.
// A copy that fails aborts the connection: Known framing then ends short of Content-Length,
// CloseDelimited framing ends with the close (indistinguishable from the end; R10 TV gate).
func (s *Server) media(p *reply, label string, m *relay.Media) {
	defer m.Close()
	plan := m.Plan()
	s.log(Info, label+": "+strconv.Itoa(plan.Status))
	h := p.w.Header()
	for _, kv := range plan.Header() {
		h[kv[0]] = []string{kv[1]}
	}
	if plan.Mode != stream.Known {
		// net/http then sends neither chunking nor a length, and closes after the body.
		h["Transfer-Encoding"] = []string{"identity"}
	}
	h["Date"] = nil
	p.answered = true
	_ = p.rc.SetWriteDeadline(time.Now().Add(s.tm.MediaWrite))
	p.w.WriteHeader(plan.Status)
	if err := p.rc.Flush(); err != nil {
		s.log(Info, label+" stream ended: write")
		abort()
	}
	if _, err := m.Copy(mediaWriter{p.w, p.rc}); err != nil {
		reason := "copy"
		var re *relay.Error
		if errors.As(err, &re) {
			reason = re.Reason()
		}
		s.log(Info, label+" stream ended: "+reason)
		abort()
	}
}
