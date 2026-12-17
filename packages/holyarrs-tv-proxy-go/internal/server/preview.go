package server

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"holyarrs-tv-proxy-go/internal/contract"
	"holyarrs-tv-proxy-go/internal/media/relay"
	"holyarrs-tv-proxy-go/internal/upstream"
)

// manifestTypes are Python's MANIFEST_TYPES.
var manifestTypes = []string{"application/vnd.apple.mpegurl", "application/x-mpegurl", "audio/mpegurl"}

// masterKey marks a playlist read made while offering a v2 preview (Python logs it as
// "hls master"; a later media playlist read is "hls playlist").
type masterKey struct{}

// playlist is Python's read_manifest, the relay's Config.Playlist.
func (s *Server) playlist(ctx context.Context, path string) ([]byte, error) {
	resp, err := s.up.Do(ctx, upstream.Request{Path: path, Cap: upstream.ManifestCap, Accept: manifestTypes[0],
		Types: manifestTypes, SingleType: true, Timeout: s.tm.Manifest})
	if err != nil {
		label := "upstream hls playlist: "
		if ctx.Value(masterKey{}) != nil {
			label = "upstream hls master: "
		}
		s.log(Warning, label+string(kindOf(err)))
		return nil, err
	}
	return resp.Body, nil
}

// logMaster is Python's media.offer_hls log line, from fixed words only (Python's choice line
// also names the dimensions and codec; they are left out).
func (s *Server) logMaster(e relay.MasterEvent) {
	switch e.Outcome {
	case relay.MasterSelected:
		s.log(Info, "hls: master selected "+map[bool]string{true: "audio", false: "silent"}[e.Audio])
	case relay.MasterUnusable:
		s.log(Warning, "hls: no usable variant")
	case relay.MasterRefused:
		s.log(Warning, "hls: master refused: "+e.Reason)
	}
}

func kindOf(err error) upstream.Kind {
	var ue *upstream.Error
	if errors.As(err, &ue) && ue.Kind != "" {
		return ue.Kind
	}
	return upstream.KindUnavailable
}

type v1Object struct {
	URL       string `json:"url"`
	ExpiresIn int64  `json:"expires_in"`
	Audio     bool   `json:"audio"`
}

type v2Source struct {
	Type   string `json:"type"`
	URL    string `json:"url"`
	Audio  bool   `json:"audio"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

type v2Object struct {
	ExpiresIn int64      `json:"expires_in"`
	Sources   []v2Source `json:"sources"`
}

type previewBody struct {
	SchemaVersion int `json:"schema_version"`
	Preview       any `json:"preview"`
}

// preview is Python's Handler.preview. The context is detached from the TV (Python completes
// the resolve, and so the token table, even after the TV leaves) but ends at Shutdown.
func (s *Server) preview(p *reply, version int, kind, number string) {
	ctx := s.base
	timeout := upstream.DefaultTimeout
	if version == 2 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.tm.ResolveV2)
		defer cancel()
		timeout = min(timeout, s.tm.ResolveV2)
		ctx = context.WithValue(ctx, masterKey{}, true)
	}
	var mu sync.Mutex
	var upKind upstream.Kind
	load := func(ctx context.Context) ([]byte, error) {
		resp, err := s.up.Do(ctx, upstream.Request{Path: "/api/v1/trailer/" + kind + "/" + number,
			Cap: PreviewBodyCap, Timeout: timeout})
		if err != nil {
			mu.Lock()
			upKind = kindOf(err)
			mu.Unlock()
			return nil, err
		}
		return resp.Body, nil
	}
	title := kind + ":" + number
	var obj any
	var err error
	if version == 1 {
		var v relay.V1
		v, err = s.relay.ResolveV1(ctx, title, load)
		obj = v1Object{URL: v.URL, ExpiresIn: v.ExpiresIn, Audio: v.Audio}
	} else {
		var v relay.V2
		v, err = s.relay.OfferV2(ctx, title, load)
		o := v2Object{ExpiresIn: v.ExpiresIn, Sources: []v2Source{}}
		for _, src := range v.Sources {
			o.Sources = append(o.Sources, v2Source{Type: src.Type, URL: src.URL, Audio: src.Audio, Width: src.Width, Height: src.Height})
		}
		obj = o
	}
	if err != nil {
		status := 500
		var re *relay.Error
		if errors.As(err, &re) {
			status = re.Status()
		}
		mu.Lock()
		word := string(upKind)
		mu.Unlock()
		if status == 0 && s.base.Err() == nil {
			// Not Shutdown, so the v2 resolve deadline ended it: Python's fetch timeout.
			status = 503
			if word == "" {
				word = string(upstream.KindTimeout)
			}
		}
		switch status {
		case 404, 503:
			if word == "" {
				word = map[int]string{404: "not_found", 503: "unavailable"}[status]
			}
			s.log(Warning, "upstream preview: "+word)
			p.error(status, contract.Preview)
		case 0:
			panic(http.ErrAbortHandler)
		default:
			s.log(Error, "internal error: preview")
			p.error(500, contract.General)
		}
		return
	}
	body, err := contract.Encode(previewBody{SchemaVersion: version, Preview: obj})
	if err != nil {
		s.log(Error, "internal error: encode")
		p.error(500, contract.General)
		return
	}
	p.json(200, body)
}
