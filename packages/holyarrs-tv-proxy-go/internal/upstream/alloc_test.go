package upstream

// T8a / F-T8-01: a known Content-Length is allocated once and exactly; short, long and broken
// bodies keep their old verdicts.

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"testing"
)

func cupImage(n int, length int64) cupReply {
	return cupReply{body: bytes.Repeat([]byte("i"), n), header: http.Header{"Content-Type": {"image/jpeg"}}, length: length}
}

// A known Content-Length is read into one exact allocation: no doubling growth, no slack.
func TestKnownLengthIsAllocatedExactly(t *testing.T) {
	for _, n := range []int{0, 1, 4096, ImageCap - 1, ImageCap} {
		tr := &cupTransport{reply: cupFixed(cupImage(n, int64(n)))}
		resp, err := cupClient(t, "http://h.test", tr, nil).Image(cupCtx(), "/a.jpg")
		if err != nil || len(resp.Body) != n || cap(resp.Body) != n {
			t.Fatalf("image n=%d: len %d cap %d err %v", n, len(resp.Body), cap(resp.Body), err)
		}
	}
	r := cupJSONReply("")
	r.body = bytes.Repeat([]byte("j"), JSONCap)
	r.length = JSONCap
	body, err := cupClient(t, "http://h.test", &cupTransport{reply: cupFixed(r)}, nil).JSON(cupCtx(), "/p")
	if err != nil || len(body) != JSONCap || cap(body) != JSONCap {
		t.Fatalf("json: len %d cap %d err %v", len(body), cap(body), err)
	}
}

// Content-Length still owed is a short answer, and bytes past it are not read into the body.
func TestKnownLengthShortAndLongBodies(t *testing.T) {
	short := cupImage(100, 200)
	tr := &cupTransport{reply: cupFixed(short)}
	if _, err := cupClient(t, "http://h.test", tr, nil).Image(cupCtx(), "/a"); cupKindOf(t, err).Kind != KindUnavailable {
		t.Fatal("short body accepted")
	}
	if !tr.allClosed() {
		t.Fatal("body not closed")
	}
	long := cupImage(300, 200) // a body longer than it claims is refused, as before
	tr = &cupTransport{reply: cupFixed(long)}
	if _, err := cupClient(t, "http://h.test", tr, nil).Image(cupCtx(), "/a"); cupKindOf(t, err).Kind != KindUnavailable {
		t.Fatal("long body accepted")
	}
	failing := cupImage(0, 50)
	failing.bodyOverride = func() io.ReadCloser { return io.NopCloser(&cupResetReader{n: 10}) }
	if _, err := cupClient(t, "http://h.test", &cupTransport{reply: cupFixed(failing)}, nil).Image(cupCtx(), "/a"); cupKindOf(t, err).Kind != KindUnavailable {
		t.Fatal("read error accepted")
	}
}

type cupResetReader struct{ n int }

func (r *cupResetReader) Read(p []byte) (int, error) {
	if r.n == 0 {
		return 0, errors.New("reset")
	}
	k := min(r.n, len(p))
	for i := range p[:k] {
		p[i] = 'e'
	}
	r.n -= k
	return k, nil
}
