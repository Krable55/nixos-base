package server

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"holyarrs-tv-proxy-go/internal/contract"
	"holyarrs-tv-proxy-go/internal/media/relay"
	"holyarrs-tv-proxy-go/internal/route"
	"holyarrs-tv-proxy-go/internal/upstream"
)

// ServeHTTP is the request pipeline, in Python's order (plan §5).
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handlers.add()
	defer s.handlers.done()
	p := newReply(w, r, s.tm.ReplyWrite, time.Now)
	defer s.recoverPanic(p)
	// The raw target, never r.URL (which is decoded and cleaned). Classifying is pure, so doing
	// it first changes no read answer; it picks the pairing routes' own rules.
	raw := r.RequestURI
	res := classify(raw)
	switch {
	case res.Phone:
		s.servePhone(p, r, res)
		return
	case res.Post:
		s.serveWrite(p, r, res)
		return
	}
	// 1. Only GET, before every guard (Python: no do_<method> is 405 before the Host check).
	if r.Method != http.MethodGet {
		p.error(405, contract.General)
		return
	}
	// 2. Flags from the target.
	p.noStore = res.NoStore
	hostOK := strings.HasPrefix(raw, "/") && s.hostAllowed(r.Host)
	origins := r.Header.Values("Origin")
	nullOrigin := len(origins) == 1 && origins[0] == "null"
	p.cors = hostOK && nullOrigin && res.CORSPath
	// 3. Host and Origin guards.
	if !hostOK || !(len(origins) == 0 || nullOrigin) {
		p.error(403, contract.General)
		return
	}
	// 4. Any query on a preview, media or HLS path, or under /tv/v2/new/: answered before
	// the framing refusals.
	if res.Status == 404 && strings.Contains(raw, "?") {
		p.error(404, notFoundTable(res))
		return
	}
	// 5. Refusals: a query that names nothing, a body of any kind.
	te := len(r.TransferEncoding) > 0
	cl := r.Header["Content-Length"]
	body := !(cl == nil || len(cl) == 1 && cl[0] == "0")
	if res.Status == 400 || te || body {
		if te || body {
			// Nothing of that body may be read as a next request.
			w.Header()["Connection"] = []string{"close"}
		}
		p.error(400, contract.General)
		return
	}
	// 6. No route.
	if res.Status == 404 {
		p.error(404, notFoundTable(res))
		return
	}
	s.dispatch(p, r, res)
}

// classify is route.Classify; a test may route a fake write kind through it.
var classify = route.Classify

// recoverPanic turns a panic into 500 with the current flags, or into an abort once a head is
// out. An abort (http.ErrAbortHandler) passes through untouched.
func (s *Server) recoverPanic(p *reply) {
	v := recover()
	if v == nil {
		return
	}
	if v == http.ErrAbortHandler {
		panic(v)
	}
	s.log(Error, "internal error: panic")
	if p.answered {
		abort()
	}
	p.error(500, contract.General)
}

func notFoundTable(res route.Result) contract.Table {
	if res.PreviewShape {
		return contract.Preview
	}
	return contract.General
}

type health struct {
	Status string `json:"status"`
	Ready  bool   `json:"ready"`
}

// dispatch answers a routed request.
func (s *Server) dispatch(p *reply, r *http.Request, res route.Result) {
	switch res.Kind {
	case route.KindHealth:
		body, err := contract.Encode(health{Status: "ok", Ready: s.cfg.Key() != ""})
		if err != nil {
			p.error(500, contract.General)
			return
		}
		p.json(200, body)
	case route.KindHome, route.KindHomePage, route.KindBrowse, route.KindSection, route.KindNew,
		route.KindNewPage, route.KindDownloads, route.KindSearch, route.KindTitle, route.KindSeason,
		route.KindHomeV1, route.KindRequest, route.KindReleases, route.KindTitleActions:
		// The catalog detaches the request context itself: flights outlive the TV.
		a := s.cat.Answer(r.Context(), res)
		p.noStore = p.noStore || a.NoStore
		if a.Status == 200 {
			p.json(200, a.Body)
			return
		}
		p.error(a.Status, a.Errors)
	case route.KindPreviewV1:
		s.preview(p, 1, res.Args[0], res.Args[1])
	case route.KindPreviewV2:
		s.preview(p, 2, res.Args[0], res.Args[1])
	case route.KindMedia:
		// The request context ends the open and the copy when the TV leaves.
		m, err := s.relay.MP4(r.Context(), res.Args[0], r.Header.Values("Range"))
		if err != nil {
			s.mediaRefused(p, "media", err)
			return
		}
		s.media(p, "media", m)
	case route.KindHLS:
		a, err := s.relay.HLS(r.Context(), res.Args[0], res.Args[1], r.Header.Values("Range"))
		switch {
		case err != nil:
			s.mediaRefused(p, "hls seg", err)
		case a.Media != nil:
			s.media(p, "hls seg", a.Media)
		default:
			p.send(200, relay.PlaylistType, a.Playlist)
		}
	case route.KindArtworkTMDB:
		s.artwork(p, r, "/api/v1/artwork/tmdb/"+res.Args[0]+"/"+res.Args[1])
	case route.KindArtworkCache:
		s.artwork(p, r, "/api/v1/artwork/"+res.Args[0])
	case route.KindLibrary, route.KindLibraryItem, route.KindArtworkLibrary:
		// No media server can be configured yet, so there is no Library. U6 and U8 replace this.
		p.error(404, notFoundTable(res))
	default:
		s.log(Error, "internal error: kind")
		p.error(500, contract.General)
	}
}

// artwork is Python's Handler.image: the request context ends the call when the TV leaves.
// Over the client's image budget the call waits (under that context and the call deadline)
// instead of refusing; the body's bytes go back once it is written or the write fails.
func (s *Server) artwork(p *reply, r *http.Request, path string) {
	resp, err := s.up.Image(r.Context(), path)
	defer resp.Release()
	if err != nil {
		kind := upstream.KindUnavailable
		var ue *upstream.Error
		if errors.As(err, &ue) {
			kind = ue.Kind
		}
		s.log(Warning, "upstream artwork: "+string(kind))
		if kind == upstream.KindNotFound {
			p.error(404, contract.General)
		} else {
			p.error(503, contract.General)
		}
		return
	}
	p.send(200, resp.MediaType, resp.Body)
}
