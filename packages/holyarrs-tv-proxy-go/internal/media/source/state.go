package source

import (
	"regexp"
	"strconv"

	"holyarrs-tv-proxy-go/internal/hls"
)

// track numbers
const (
	video = iota
	audio
)

type playlist struct {
	text     string
	segments []string
	init     string
	hasInit  bool
}

// state is never changed once published: WithPlaylist builds a new one.
type state struct {
	token  string
	choice hls.Choice
	master string    // the local master playlist, rendered once at offer time
	paths  [2]string // upstream media playlist paths; "" when the title has no such track
	lists  [2]*playlist
}

// State is one title's chosen renditions: private upstream paths and the playlists read so far.
// It is an opaque, immutable handle, safe to share between goroutines and to store as a token
// Source's HLS value. A nil *State is a title without HLS.
type State struct {
	redacted
	open func() *state
}

func (s *State) s() *state {
	if s == nil || s.open == nil {
		return nil
	}
	return s.open()
}

func newState(st state) *State { return &State{open: func() *state { return &st }} }

func trackIndex(track string) (int, bool) {
	switch track {
	case "v":
		return video, true
	case "a":
		return audio, true
	}
	return 0, false
}

// reasonOf carries the fixed reason of an hls refusal over; nothing else is ever passed on.
func reasonOf(err error) error {
	if r, ok := err.(*hls.Refused); ok {
		return refuse(r.Reason)
	}
	return refuse("playlist")
}

// OfferHLS reads the master playlist fetched from path, which must be the one followable
// manifest shape, and chooses the rendition pair to play. It refuses a master with no usable
// variant and any rendition reference that is not plain and inside the stream.
func OfferHLS(path string, body []byte) (*State, error) {
	m := masterPattern.FindStringSubmatch(path)
	if m == nil {
		return nil, refuse("master")
	}
	choice, ok := hls.Select(body)
	if !ok {
		return nil, refuse("no usable variant")
	}
	st := state{token: m[1], choice: choice}
	var err error
	if st.master, err = hls.Master(choice); err != nil {
		return nil, reasonOf(err)
	}
	if st.paths[video], err = hls.Resolve(path, choice.Video, st.token); err != nil {
		return nil, reasonOf(err)
	}
	if choice.SeparateAudio {
		if st.paths[audio], err = hls.Resolve(path, choice.AudioURI, st.token); err != nil {
			return nil, reasonOf(err)
		}
	}
	return newState(st), nil
}

// Width and Height are the chosen variant's size in pixels; zero for a nil state.
func (s *State) Width() int {
	if st := s.s(); st != nil {
		return st.choice.Width
	}
	return 0
}

// Height is the chosen variant's height in pixels.
func (s *State) Height() int {
	if st := s.s(); st != nil {
		return st.choice.Height
	}
	return 0
}

// Audio reports whether the chosen variant has sound. Selection demands an AAC codec, so it is
// true for every state OfferHLS returns, as in the Python Choice.
func (s *State) Audio() bool { return s.s() != nil }

// SeparateAudio reports whether the sound is a rendition of its own, read as track "a".
func (s *State) SeparateAudio() bool { return s.s() != nil && s.s().paths[audio] != "" }

// Master is the master playlist the TV gets: local names only.
func (s *State) Master() ([]byte, error) {
	st := s.s()
	if st == nil {
		return nil, refuse("state")
	}
	return []byte(st.master), nil
}

// WithPlaylist reads the VOD media playlist fetched from the track's path and returns a new
// State that holds it; s itself is unchanged. A track is read once: a second read is refused.
func (s *State) WithPlaylist(track string, body []byte) (*State, error) {
	st := s.s()
	if st == nil {
		return nil, refuse("state")
	}
	i, ok := trackIndex(track)
	if !ok || st.paths[i] == "" {
		return nil, refuse("track")
	}
	if st.lists[i] != nil {
		return nil, refuse("loaded")
	}
	read, err := hls.Media(body, st.paths[i], st.token, track)
	if err != nil {
		return nil, reasonOf(err)
	}
	next := *st // hls.Media built read.Segments fresh: nothing else holds it
	next.lists[i] = &playlist{text: read.Text, segments: read.Segments, init: read.Init, hasInit: read.HasInit}
	return newState(next), nil
}

// SegmentKeys are the local names of the track's initialization segment (first, if any) and
// segments, in order; nil until the track's playlist has been read.
func (s *State) SegmentKeys(track string) []string {
	st := s.s()
	i, ok := trackIndex(track)
	if st == nil || !ok || st.lists[i] == nil {
		return nil
	}
	var keys []string
	if st.lists[i].hasInit {
		keys = append(keys, track+"/i")
	}
	for n := range st.lists[i].segments {
		keys = append(keys, track+"/"+strconv.Itoa(n))
	}
	return keys
}

// Kind says what a local name asks for.
type Kind int

const (
	// Master: Body is the master playlist.
	Master Kind = iota + 1
	// Playlist: Body is a media playlist already read.
	Playlist
	// LoadPlaylist: the media playlist has not been read; fetch Fetch, then WithPlaylist.
	LoadPlaylist
	// Segment: relay the upstream response for Fetch; Track decides the type sent.
	Segment
)

// Action is what to do for one local name.
type Action struct {
	Kind  Kind
	Track string
	Body  []byte  // Master, Playlist
	Fetch Request // LoadPlaylist, Segment
}

// The only local names that exist: the master, the media playlists and up to 9999 segments.
var namePattern = regexp.MustCompile(`\A(?:(m)\.m3u8|([va])\.m3u8|([va])/(i|0|[1-9][0-9]{0,3}))\z`)

// Route resolves a local name under a token's HLS path. Anything it does not hold, including a
// nil state, a track the title lacks, a playlist not yet read, a missing init segment and a
// segment past the end, is ErrNotFound.
func (s *State) Route(name string) (Action, error) {
	st := s.s()
	m := namePattern.FindStringSubmatch(name)
	if st == nil || m == nil {
		return Action{}, ErrNotFound
	}
	if m[1] != "" {
		return Action{Kind: Master, Body: []byte(st.master)}, nil
	}
	track := m[2] + m[3]
	i, _ := trackIndex(track)
	if st.paths[i] == "" {
		return Action{}, ErrNotFound
	}
	list := st.lists[i]
	if m[2] != "" { // a playlist
		if list == nil {
			return Action{Kind: LoadPlaylist, Track: track,
				Fetch: newRequest(request{track: track, path: st.paths[i], playlist: true, index: -1})}, nil
		}
		return Action{Kind: Playlist, Track: track, Body: []byte(list.text)}, nil
	}
	if list == nil {
		return Action{}, ErrNotFound
	}
	if m[4] == "i" {
		if !list.hasInit {
			return Action{}, ErrNotFound
		}
		return Action{Kind: Segment, Track: track,
			Fetch: newRequest(request{track: track, path: list.init, init: true, index: -1})}, nil
	}
	n, _ := strconv.Atoi(m[4])
	if n >= len(list.segments) {
		return Action{}, ErrNotFound
	}
	return Action{Kind: Segment, Track: track,
		Fetch: newRequest(request{track: track, path: list.segments[n], index: n})}, nil
}
