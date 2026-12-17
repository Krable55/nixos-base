package stream

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"holyarrs-tv-proxy-go/internal/media/transport"
)

// answer builds a final upstream answer the way transport hands it over: the header map as
// received and ContentLength/Chunked as net/http framed it.
func answer(status int, pairs ...string) *transport.Response {
	h := map[string][]string{}
	length, chunked := int64(-1), false
	for i := 0; i+1 < len(pairs); i += 2 {
		h[pairs[i]] = append(h[pairs[i]], pairs[i+1])
	}
	if v := h["Content-Length"]; len(v) == 1 {
		if n, err := strconv.ParseInt(v[0], 10, 64); err == nil {
			length = n
		}
	}
	if v := h["Transfer-Encoding"]; len(v) == 1 && strings.EqualFold(strings.TrimSpace(v[0]), "chunked") {
		chunked, length = true, -1
	}
	return &transport.Response{Status: status, Header: h, ContentLength: length, Chunked: chunked,
		Body: &fakeBody{}}
}

const mib = 1 << 20

func TestCheckStatusIsOnly200Or206(t *testing.T) {
	for _, status := range []int{201, 204, 304, 403, 404, 416, 429, 500, 503} {
		_, err := check(MP4, answer(status, "Content-Type", "video/mp4", "Content-Length", "12"))
		if !errors.Is(err, ErrStatus) {
			t.Fatalf("status %d: %v", status, err)
		}
		var se *Error
		if !errors.As(err, &se) || se.Upstream() != status || se.Status() != 502 {
			t.Fatalf("status %d: %#v", status, err)
		}
	}
	for _, status := range []int{200, 206} {
		if _, err := check(MP4, answer(status, "Content-Type", "video/mp4", "Content-Length", "12")); err != nil {
			t.Fatalf("status %d: %v", status, err)
		}
	}
}

func TestCheckMP4TypesAreVideoOnly(t *testing.T) {
	bad := [][]string{{}, {"video"}, {"text/html"}, {"application/octet-stream"}, {"audio/mp4"},
		{"video/mp4", "text/html"}, {"video/mp4/x"}, {"video/mp4", "video/mp4"}, {" ; video/mp4"}}
	for _, types := range bad {
		var pairs []string
		for _, v := range types {
			pairs = append(pairs, "Content-Type", v)
		}
		if _, err := check(MP4, answer(200, append(pairs, "Content-Length", "12")...)); !errors.Is(err, ErrType) {
			t.Fatalf("%q: %v", types, err)
		}
	}
	for _, v := range []string{"Video/WebM; x=1", "video/mp4", " VIDEO/x ", "video/", "\xa0video/mp4\x85"} {
		if _, err := check(MP4, answer(200, "Content-Type", v)); err != nil {
			t.Fatalf("%q: %v", v, err)
		}
	}
}

func TestCheckSegmentTypes(t *testing.T) {
	for _, v := range []string{"application/octet-stream", "video/mp2t", "video/mp4", "video/iso.segment",
		"audio/mp4", "audio/aac", "Audio/AAC; codecs=x", " video/MP2T "} {
		for _, kind := range []Kind{Video, Audio} {
			if _, err := check(kind, answer(200, "Content-Type", v)); err != nil {
				t.Fatalf("%q: %v", v, err)
			}
		}
	}
	for _, v := range []string{"text/html", "application/vnd.apple.mpegurl", "video/webm", "audio/mpeg", "video",
		"application/json", "video/mp2t/x"} {
		if _, err := check(Video, answer(200, "Content-Type", v)); !errors.Is(err, ErrType) {
			t.Fatalf("%q: %v", v, err)
		}
	}
}

func TestCheckIdentityEncodingOnly(t *testing.T) {
	for _, codings := range [][]string{{"gzip"}, {"br"}, {"identity, gzip"}, {"identity", "gzip"}, {""}} {
		pairs := []string{"Content-Type", "video/mp4", "Content-Length", "12"}
		for _, c := range codings {
			pairs = append(pairs, "Content-Encoding", c)
		}
		if _, err := check(MP4, answer(200, pairs...)); !errors.Is(err, ErrEncoding) {
			t.Fatalf("%q: %v", codings, err)
		}
	}
	for _, c := range []string{"Identity", " identity\t", "IDENTITY\xa0"} {
		if _, err := check(MP4, answer(200, "Content-Type", "video/mp4", "Content-Encoding", c)); err != nil {
			t.Fatalf("%q: %v", c, err)
		}
	}
}

func TestCheckFraming(t *testing.T) {
	bad := [][]string{
		{"Transfer-Encoding", "gzip"},
		{"Transfer-Encoding", "chunked", "Transfer-Encoding", "chunked"},
		{"Transfer-Encoding", "gzip, chunked"},
		{"Content-Length", "12", "Content-Length", "13"},
		{"Content-Length", "12", "Content-Length", "12"},
		{"Content-Length", "12", "Transfer-Encoding", "chunked"},
	}
	for _, extra := range bad {
		if _, err := check(MP4, answer(200, append([]string{"Content-Type", "video/mp4"}, extra...)...)); !errors.Is(err, ErrFraming) {
			t.Fatalf("%q: %v", extra, err)
		}
	}
	h, err := check(MP4, answer(200, "Content-Type", "video/mp4", "Transfer-Encoding", " Chunked "))
	if err != nil || h.length != -1 {
		t.Fatalf("chunked: %+v %v", h, err)
	}
}

func TestCheckFramingMustAgreeWithTransport(t *testing.T) {
	r := answer(200, "Content-Type", "video/mp4", "Content-Length", "12")
	r.ContentLength = 13
	if _, err := check(MP4, r); !errors.Is(err, ErrFraming) {
		t.Fatalf("length mismatch: %v", err)
	}
	r = answer(200, "Content-Type", "video/mp4")
	r.Chunked = true
	if _, err := check(MP4, r); !errors.Is(err, ErrFraming) {
		t.Fatalf("chunked mismatch: %v", err)
	}
	r = answer(200, "Content-Type", "video/mp4", "Transfer-Encoding", "chunked")
	r.Chunked = false
	if _, err := check(MP4, r); !errors.Is(err, ErrFraming) {
		t.Fatalf("chunked mismatch: %v", err)
	}
	r = answer(200, "Content-Type", "video/mp4")
	r.ContentLength = 5
	if _, err := check(MP4, r); !errors.Is(err, ErrFraming) {
		t.Fatalf("invented length: %v", err)
	}
	r = answer(200, "Content-Type", "video/mp4")
	r.Body = nil
	if _, err := check(MP4, r); !errors.Is(err, ErrFraming) {
		t.Fatalf("nil body: %v", err)
	}
	if _, err := check(MP4, nil); !errors.Is(err, ErrFraming) {
		t.Fatalf("nil response: %v", err)
	}
}

func TestCheckLengths(t *testing.T) {
	for _, v := range []string{"-1", "abc", "1_0", "+1", "", " 12", "12 ", "1e3", "0x10", "１",
		strconv.Itoa(64*mib + 1), strings.Repeat("9", 13), strings.Repeat("9", 30)} {
		r := answer(200, "Content-Type", "video/mp4", "Content-Length", v)
		if _, err := check(MP4, r); !errors.Is(err, ErrLength) {
			t.Fatalf("%q: %v", v, err)
		}
	}
	for v, want := range map[string]int64{"0": 0, "007": 7, strconv.Itoa(64 * mib): 64 * mib} {
		h, err := check(MP4, answer(200, "Content-Type", "video/mp4", "Content-Length", v))
		if err != nil || h.length != want {
			t.Fatalf("%q: %+v %v", v, h, err)
		}
	}
	if _, err := check(Video, answer(200, "Content-Type", "video/mp2t", "Content-Length", strconv.Itoa(16*mib+1))); !errors.Is(err, ErrLength) {
		t.Fatalf("segment cap: %v", err)
	}
	if _, err := check(Audio, answer(200, "Content-Type", "audio/aac", "Content-Length", strconv.Itoa(16*mib))); err != nil {
		t.Fatalf("segment cap exact: %v", err)
	}
}

func TestCheckPassedHeaders(t *testing.T) {
	for _, name := range []string{"Content-Range", "Accept-Ranges"} {
		for _, values := range [][]string{{"a\r\n b"}, {"a", "b"}, {strings.Repeat("x", 101)}, {"\xe9"}, {""}, {"a\tb"}, {"\x7f"}} {
			pairs := []string{"Content-Type", "video/mp4"}
			for _, v := range values {
				pairs = append(pairs, name, v)
			}
			if _, err := check(MP4, answer(200, pairs...)); !errors.Is(err, ErrHeader) {
				t.Fatalf("%s %q: %v", name, values, err)
			}
		}
	}
	h, err := check(MP4, answer(206, "Content-Type", "video/mp4", "Content-Range", "bytes 0-1/2",
		"Accept-Ranges", strings.Repeat("~", 100)))
	if err != nil || h.contentRange != "bytes 0-1/2" || h.acceptRanges != strings.Repeat("~", 100) {
		t.Fatalf("passed: %+v %v", h, err)
	}
}

func TestCheckNamesAreCaseInsensitive(t *testing.T) {
	r := answer(200, "content-type", "video/mp4", "CONTENT-TYPE", "video/mp4")
	if _, err := check(MP4, r); !errors.Is(err, ErrType) {
		t.Fatalf("two types under different cases: %v", err)
	}
	r = answer(200, "content-type", "video/mp4", "content-encoding", "gzip")
	if _, err := check(MP4, r); !errors.Is(err, ErrEncoding) {
		t.Fatalf("lower-case encoding: %v", err)
	}
}

func TestCheckOrderMatchesPython(t *testing.T) {
	// Python checks status, type, encoding, framing, length, then the passed headers.
	all := []string{"Content-Encoding", "gzip", "Content-Length", "x", "Content-Length", "y", "Accept-Ranges", ""}
	if _, err := check(MP4, answer(500, all...)); !errors.Is(err, ErrStatus) {
		t.Fatal(err)
	}
	if _, err := check(MP4, answer(200, all...)); !errors.Is(err, ErrType) {
		t.Fatal(err)
	}
	all = append(all, "Content-Type", "video/mp4")
	if _, err := check(MP4, answer(200, all...)); !errors.Is(err, ErrEncoding) {
		t.Fatal(err)
	}
	if _, err := check(MP4, answer(200, all[2:]...)); !errors.Is(err, ErrFraming) {
		t.Fatal(err)
	}
	if _, err := check(MP4, answer(200, all[4:]...)); !errors.Is(err, ErrLength) {
		t.Fatal(err)
	}
	if _, err := check(MP4, answer(200, "Content-Type", "video/mp4", "Content-Length", "x", "Accept-Ranges", "")); !errors.Is(err, ErrLength) {
		t.Fatal(err)
	}
}
