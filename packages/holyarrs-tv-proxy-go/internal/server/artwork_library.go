package server

import (
	"errors"
	"net/http"
	"strings"

	"holyarrs-tv-proxy-go/internal/contract"
	"holyarrs-tv-proxy-go/internal/mediagate"
	"holyarrs-tv-proxy-go/internal/upstream"
	"holyarrs-tv-proxy-go/internal/views"
)

// libraryArtImages are the media server's image of each /img/l/ size: the route admits no other.
var libraryArtImages = map[string]string{
	views.LibraryPoster:   "/Images/Primary?tag={tag}&maxWidth=342",
	views.LibraryBackdrop: "/Images/Backdrop/0?tag={tag}&maxWidth=1280",
}

// libraryArtwork answers /img/l/{size}/{id}/{tag} (library.v2 art path) from the media server.
//
// The gate is asked first: closed, it answers as the Library does, with no call. The call is made with
// the gate's key, the one its round checked, so a key swapped in since is never sent. A refusal drops
// the Library, then closes the gate, through the catalog. Its body draws on
// the image budget the media client shares with HolyArrs'. Nothing of the media server reaches the TV
// but the image and its type, and the log holds the error kind only.
func (s *Server) libraryArtwork(p *reply, r *http.Request, size, id, tag string) {
	m := s.cfg.MediaServer
	var gate *mediagate.Gate
	if m != nil {
		gate = m.Gate
	}
	if reading := gate.Current(); reading.State != mediagate.Open {
		if reading.State == mediagate.Down {
			p.error(503, contract.Library)
		} else {
			p.error(404, contract.Library)
		}
		return
	}
	image, ok := libraryArtImages[size]
	if !ok {
		p.error(404, contract.Library)
		return
	}
	// The route admits only [A-Za-z0-9_-] in a tag and lower-case hex in an id: neither needs escaping.
	path := "/Items/" + id + strings.Replace(image, "{tag}", tag, 1)
	resp, err := m.Client.WithKey(gate.Key).Image(r.Context(), path)
	defer resp.Release()
	if err != nil {
		kind := upstream.KindUnavailable
		var ue *upstream.Error
		if errors.As(err, &ue) {
			kind = ue.Kind
		}
		s.log(Warning, "upstream library artwork: "+string(kind))
		switch kind {
		case upstream.KindAuth:
			s.cat.LibraryRefused() // drops the Library before the gate closes
			p.error(403, contract.Library)
		case upstream.KindNotFound:
			p.error(404, contract.Library)
		default:
			p.error(503, contract.Library)
		}
		return
	}
	p.send(200, resp.MediaType, resp.Body)
}
