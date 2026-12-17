package upstream

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Port of test_json_cap_is_two_mebibytes: exactly the cap is fine, one over is not,
// whether or not Content-Length announces it.
func TestJSONCapIsTwoMebibytes(t *testing.T) {
	if JSONCap != 2*1024*1024 || ImageCap != 5*1024*1024 || ManifestCap != 256*1024 {
		t.Fatal("caps changed")
	}
	fits := bytes.Repeat([]byte("a"), JSONCap)
	over := append(append([]byte(nil), fits...), ' ')
	for _, announce := range []bool{true, false} {
		reply := func(b []byte) cupReply {
			r := cupJSONReply("")
			r.body = b
			r.length = -1
			if announce {
				r.length = int64(len(b))
			}
			return r
		}
		tr := &cupTransport{reply: cupFixed(reply(fits))}
		c := cupClient(t, "http://h.test", tr, nil)
		if body, err := c.JSON(cupCtx(), "/p"); err != nil || len(body) != JSONCap {
			t.Fatalf("exact cap: %d %v", len(body), err)
		}
		tr = &cupTransport{reply: cupFixed(reply(over))}
		c = cupClient(t, "http://h.test", tr, nil)
		_, err := c.JSON(cupCtx(), "/p")
		if e := cupKindOf(t, err); e.Kind != KindUnavailable {
			t.Fatalf("over cap (announce=%v): %+v", announce, e)
		}
		if !tr.allClosed() {
			t.Fatal("body not closed")
		}
	}
}

func TestAnnouncedOversizeIsRefusedWithoutReading(t *testing.T) {
	r := cupJSONReply("{}")
	r.length = JSONCap + 1
	tr := &cupTransport{reply: cupFixed(r)}
	c := cupClient(t, "http://h.test", tr, nil)
	if _, err := c.JSON(cupCtx(), "/p"); cupKindOf(t, err).Kind != KindUnavailable {
		t.Fatal("kind")
	}
	if tr.bodies[0].reads != 0 {
		t.Fatal("read a body announced over the cap")
	}
}

func TestImageAndManifestCaps(t *testing.T) {
	tr := &cupTransport{reply: cupFixed(cupReply{body: bytes.Repeat([]byte("a"), ImageCap), header: http.Header{"Content-Type": {"image/jpeg"}}, length: -1})}
	c := cupClient(t, "http://h.test", tr, nil)
	if resp, err := c.Image(cupCtx(), "/a.jpg"); err != nil || len(resp.Body) != ImageCap {
		t.Fatalf("image at cap: %v", err)
	}
	tr = &cupTransport{reply: cupFixed(cupReply{body: bytes.Repeat([]byte("a"), ImageCap+1), header: http.Header{"Content-Type": {"image/jpeg"}}, length: -1})}
	c = cupClient(t, "http://h.test", tr, nil)
	if _, err := c.Image(cupCtx(), "/a.jpg"); cupKindOf(t, err).Kind != KindUnavailable {
		t.Fatal("image over cap")
	}
	tr = &cupTransport{reply: cupFixed(cupReply{body: bytes.Repeat([]byte("a"), 10), header: http.Header{"Content-Type": {"application/vnd.apple.mpegurl"}}})}
	c = cupClient(t, "http://h.test", tr, nil)
	_, err := c.Do(cupCtx(), Request{Path: "/m", Cap: 9, Types: []string{"application/vnd.apple.mpegurl"}, SingleType: true})
	if cupKindOf(t, err).Kind != KindUnavailable {
		t.Fatal("explicit cap not honoured")
	}
}

func TestNonPositiveCapFallsBackToTheJSONCap(t *testing.T) {
	tr := &cupTransport{reply: cupFixed(cupJSONReply("{}"))}
	c := cupClient(t, "http://h.test", tr, nil)
	for _, cp := range []int64{0, -1, -1 << 62} {
		if _, err := c.Do(cupCtx(), Request{Path: "/p", Cap: cp}); err != nil {
			t.Fatalf("cap %d: %v", cp, err)
		}
	}
}

// A body that ends before the Content-Length it promised is cut short: unavailable.
func TestShortBodyIsUnavailable(t *testing.T) {
	r := cupJSONReply("{}")
	r.length = 500
	r.bodyOverride = func() io.ReadCloser {
		return io.NopCloser(io.MultiReader(strings.NewReader("{}"), cupErrReader{io.ErrUnexpectedEOF}))
	}
	tr := &cupTransport{reply: cupFixed(r)}
	c := cupClient(t, "http://h.test", tr, nil)
	_, err := c.JSON(cupCtx(), "/p")
	if e := cupKindOf(t, err); e.Kind != KindUnavailable {
		t.Fatalf("%+v", e)
	}
}

type cupErrReader struct{ err error }

func (r cupErrReader) Read([]byte) (int, error) { return 0, r.err }

// A body that stops short without any read error but with a Content-Length still owed.
func TestContentLengthStillOwedIsUnavailable(t *testing.T) {
	r := cupJSONReply("{}")
	r.length = 500 // the transport promised 500, delivered 2, and reports a clean EOF
	tr := &cupTransport{reply: cupFixed(r)}
	c := cupClient(t, "http://h.test", tr, nil)
	if _, err := c.JSON(cupCtx(), "/p"); cupKindOf(t, err).Kind != KindUnavailable {
		t.Fatal("a short body with a clean EOF must not be accepted")
	}
}

// ---- timeout and cancellation ----

func TestTimeoutBoundsTheWholeExchange(t *testing.T) {
	cupNoLeak(t)
	tr := &cupTransport{reply: cupFixed(cupReply{block: true})}
	c, err := New(Config{BaseURL: "http://h.test", Key: func() string { return cupKey }, Transport: tr, Timeout: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	_, err = c.JSON(cupCtx(), "/p")
	if e := cupKindOf(t, err); e.Kind != KindTimeout {
		t.Fatalf("%+v", e)
	}
	if time.Since(started) > time.Second {
		t.Fatal("did not stop at the deadline")
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		t.Fatal("a timeout of the upstream call must not look like a caller's context error")
	}
}

// The body read counts against the same deadline as the headers.
func TestSlowBodyTimesOut(t *testing.T) {
	cupNoLeak(t)
	r := cupJSONReply("")
	r.bodyOverride = func() io.ReadCloser { return newCupHang() }
	tr := &cupTransport{reply: cupFixed(r)}
	c, _ := New(Config{BaseURL: "http://h.test", Key: func() string { return cupKey }, Transport: tr, Timeout: 50 * time.Millisecond})
	started := time.Now()
	_, err := c.JSON(cupCtx(), "/p")
	if cupKindOf(t, err).Kind != KindTimeout {
		t.Fatalf("%v", err)
	}
	if time.Since(started) > time.Second {
		t.Fatal("slow body outlived the deadline")
	}
}

// cupHang blocks in Read until Close, like a socket that went quiet.
type cupHang struct {
	closed chan struct{}
	once   atomic.Bool
}

func newCupHang() *cupHang { return &cupHang{closed: make(chan struct{})} }
func (h *cupHang) Read([]byte) (int, error) {
	<-h.closed
	return 0, errors.New("closed")
}
func (h *cupHang) Close() error {
	if h.once.CompareAndSwap(false, true) {
		close(h.closed)
	}
	return nil
}

func TestCallerCancellationIsNotATimeout(t *testing.T) {
	cupNoLeak(t)
	tr := &cupTransport{reply: cupFixed(cupReply{block: true})}
	c := cupClient(t, "http://h.test", tr, nil)
	ctx, cancel := context.WithCancel(cupCtx())
	time.AfterFunc(20*time.Millisecond, cancel)
	_, err := c.JSON(ctx, "/p")
	if e := cupKindOf(t, err); e.Kind != KindUnavailable {
		t.Fatalf("%+v", e)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatal("caller cancellation must be visible through errors.Is")
	}
}

func TestAlreadyCancelledContextMakesNoRequest(t *testing.T) {
	tr := &cupTransport{reply: cupFixed(cupJSONReply("{}"))}
	c := cupClient(t, "http://h.test", tr, nil)
	ctx, cancel := context.WithCancel(cupCtx())
	cancel()
	_, err := c.JSON(ctx, "/p")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	if len(tr.Requests()) != 0 {
		t.Fatal("a cancelled caller must not reach the upstream")
	}
}

func TestParentDeadlineShorterThanTheClientTimeoutIsATimeout(t *testing.T) {
	tr := &cupTransport{reply: cupFixed(cupReply{block: true})}
	c := cupClient(t, "http://h.test", tr, nil)
	ctx, cancel := context.WithTimeout(cupCtx(), 30*time.Millisecond)
	defer cancel()
	_, err := c.JSON(ctx, "/p")
	if cupKindOf(t, err).Kind != KindTimeout {
		t.Fatalf("%v", err)
	}
}

func TestPerRequestTimeoutOverridesTheDefault(t *testing.T) {
	tr := &cupTransport{reply: cupFixed(cupReply{block: true})}
	c := cupClient(t, "http://h.test", tr, nil)
	started := time.Now()
	_, err := c.Do(cupCtx(), Request{Path: "/m", Timeout: 40 * time.Millisecond})
	if cupKindOf(t, err).Kind != KindTimeout || time.Since(started) > time.Second {
		t.Fatalf("%v after %v", err, time.Since(started))
	}
}

func TestDefaultTimeoutIsFiveSeconds(t *testing.T) {
	c := cupClient(t, "http://h.test", &cupTransport{reply: cupFixed(cupJSONReply("{}"))}, nil)
	if c.Timeout() != 5*time.Second {
		t.Fatalf("%v", c.Timeout())
	}
}
