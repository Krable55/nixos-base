package source

import "strconv"

type request struct {
	track    string
	path     string
	init     bool
	playlist bool
	index    int
}

// Request is the private upstream request a local name stands for. It is an opaque, immutable
// handle: its path holds the HolyArrs stream token, so it prints, logs and encodes as a fixed
// marker. The zero Request is empty.
type Request struct {
	redacted
	open func() *request
}

var emptyRequest = &request{index: -1}

func newRequest(r request) Request { return Request{open: func() *request { return &r }} }

func (r Request) r() *request {
	if r.open == nil {
		return emptyRequest
	}
	return r.open()
}

// Path is the upstream path to GET from the configured HolyArrs origin, confined to the stream.
func (r Request) Path() string { return r.r().path }

// Track is "v" or "a"; it decides the Content-Type a segment is sent with.
func (r Request) Track() string { return r.r().track }

// Init reports that the request is for the track's EXT-X-MAP initialization segment.
func (r Request) Init() bool { return r.r().init }

// Index is the segment number within its playlist, or -1 for an initialization segment, a
// playlist or the zero Request.
func (r Request) Index() int { return r.r().index }

// Key is the local name the request answers: "v/3", "a/i" or, for a playlist, "v.m3u8".
func (r Request) Key() string {
	q := r.r()
	switch {
	case q.track == "":
		return ""
	case q.playlist:
		return q.track + ".m3u8"
	case q.init:
		return q.track + "/i"
	}
	return q.track + "/" + strconv.Itoa(q.index)
}
