package stream

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strconv"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/media/token"
	"holyarrs-tv-proxy-go/internal/media/transport"
)

// rig is one relay attempt: an answer, a live token, a scripted Live, a clock and a TV sink.
type rig struct {
	t     *testing.T
	held  held
	lives *lives
	clock *clock
	body  *fakeBody
	resp  *transport.Response
	tv    *sink
	cfg   Config
}

func newRig(t *testing.T, resp *transport.Response, parts ...part) *rig {
	t.Helper()
	body := resp.Body.(*fakeBody)
	body.parts = parts
	r := &rig{t: t, held: newHeld(t), lives: &lives{}, clock: newTestClock(), body: body, resp: resp, tv: &sink{}}
	r.cfg = Config{Now: r.clock.Now, Live: r.lives.Live}
	return r
}

func (r *rig) prepare(kind Kind) (*Stream, error) {
	return Prepare(context.Background(), r.cfg, kind, r.resp, r.held.entry)
}

// run prepares and copies, and always closes.
func (r *rig) run(kind Kind) (Plan, Result, error) {
	r.t.Helper()
	s, err := r.prepare(kind)
	if err != nil {
		if !r.body.isClosed() {
			r.t.Fatal("a refused answer's body was left open")
		}
		return Plan{}, Result{}, err
	}
	defer s.Close()
	res, err := s.Copy(r.tv)
	return s.Plan(), res, err
}

func (r *rig) left() int64 { return r.held.entry.Allowance().Left() }

func mp4(length int) *transport.Response {
	return answer(200, "Content-Type", "video/mp4", "Content-Length", strconv.Itoa(length))
}

func mp4Unknown() *transport.Response { return answer(200, "Content-Type", "video/mp4") }

func statusOf(err error) int {
	var e *Error
	if errors.As(err, &e) {
		return e.Status()
	}
	return -1
}

func TestFullResponseWithExactPlan(t *testing.T) {
	r := newRig(t, mp4(7), data("MP4DATA"))
	before := r.left()
	plan, res, err := r.run(MP4)
	if err != nil || res != (Result{Written: 7}) || string(r.tv.body()) != "MP4DATA" {
		t.Fatalf("%+v %v %q", res, err, r.tv.body())
	}
	if plan != (Plan{Status: 200, ContentType: "video/mp4", Length: 7, Mode: Known}) {
		t.Fatalf("plan %+v", plan)
	}
	if before-r.left() != 7 || !r.body.isClosed() {
		t.Fatalf("charged %d, closed %v", before-r.left(), r.body.isClosed())
	}
}

func TestStreamsIn64KiBChunksWith20SecondIdleBothWays(t *testing.T) {
	r := newRig(t, mp4(mib), zeros(mib))
	r.body.max = 1000 // upstream reads split small; chunks are still filled to 64 KiB
	_, res, err := r.run(MP4)
	if err != nil || res.Written != mib {
		t.Fatalf("%+v %v", res, err)
	}
	sizes := r.tv.sizes()
	if len(sizes) != 16 {
		t.Fatalf("writes %v", sizes)
	}
	for _, n := range sizes {
		if n != 64<<10 {
			t.Fatalf("writes %v", sizes)
		}
	}
	want := r.clock.Now().Add(20 * time.Second)
	for _, d := range append(append([]time.Time(nil), r.body.deadlines...), r.tv.deadlines[:16]...) {
		if !d.Equal(want) {
			t.Fatalf("deadline %v, want %v", d, want)
		}
	}
	if len(r.body.deadlines) < 16 {
		t.Fatalf("read deadlines %d", len(r.body.deadlines))
	}
	if last := r.tv.deadlines[len(r.tv.deadlines)-1]; !last.IsZero() {
		t.Fatalf("write deadline left set: %v", last)
	}
}

func TestExactly64MiBIsServed(t *testing.T) {
	r := newRig(t, mp4(64*mib), zeros(64*mib))
	_, res, err := r.run(MP4)
	if err != nil || res != (Result{Written: 64 * mib}) {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestABodyWithoutALengthIsCutAt64MiB(t *testing.T) {
	r := newRig(t, mp4Unknown(), zeros(64*mib), data("over"))
	plan, res, err := r.run(MP4)
	if err != nil || res != (Result{Written: 64 * mib, Capped: true}) || plan.Mode != CloseDelimited || plan.Length != -1 {
		t.Fatalf("%+v %+v %v", plan, res, err)
	}
	if r.body.isClosed() != true {
		t.Fatal("body left open")
	}
}

func TestAnUnknownLengthEndsAtEOF(t *testing.T) {
	r := newRig(t, mp4Unknown(), data("abc"), data("de"))
	_, res, err := r.run(MP4)
	if err != nil || res != (Result{Written: 5}) || string(r.tv.body()) != "abcde" {
		t.Fatalf("%+v %v %q", res, err, r.tv.body())
	}
}

func TestChunkedIsCopiedWithoutALength(t *testing.T) {
	resp := answer(200, "Content-Type", "video/mp4", "Transfer-Encoding", "chunked")
	r := newRig(t, resp, data("MP4"), data("DATA"))
	plan, res, err := r.run(MP4)
	if err != nil || res.Written != 7 || plan.Mode != CloseDelimited {
		t.Fatalf("%+v %+v %v", plan, res, err)
	}
}

func TestZeroLengthIsComplete(t *testing.T) {
	r := newRig(t, mp4(0))
	plan, res, err := r.run(MP4)
	if err != nil || res != (Result{}) || plan.Length != 0 || plan.Mode != Known || r.body.reads != 0 {
		t.Fatalf("%+v %+v %v reads %d", plan, res, err, r.body.reads)
	}
}

func TestAnnouncedLengthBeyondTheAllowanceIs429BeforeAnyRead(t *testing.T) {
	r := newRig(t, mp4(2*mib), zeros(2*mib))
	r.held.spend(mib)
	_, _, err := r.run(MP4)
	if !errors.Is(err, ErrBudget) || statusOf(err) != 429 || r.body.reads != 0 || r.left() != mib {
		t.Fatalf("%v reads %d left %d", err, r.body.reads, r.left())
	}
	r = newRig(t, mp4(mib), zeros(mib))
	r.held.spend(mib)
	if _, res, err := r.run(MP4); err != nil || res.Written != mib || r.left() != 0 {
		t.Fatalf("exact allowance: %+v %v", res, err)
	}
}

func TestAnUnannouncedBodyIsCutWhereTheAllowanceEnds(t *testing.T) {
	r := newRig(t, mp4Unknown(), zeros(2*mib))
	r.held.spend(mib)
	_, res, err := r.run(MP4)
	if !errors.Is(err, ErrSpent) || statusOf(err) != 0 || res.Written != mib || r.left() != 0 {
		t.Fatalf("%+v %v left %d", res, err, r.left())
	}
}

func TestOnlyBytesReceivedAreCounted(t *testing.T) {
	r := newRig(t, mp4(64*mib), data("cut short"), fail(io.ErrUnexpectedEOF))
	before := r.left()
	_, res, err := r.run(MP4)
	if !errors.Is(err, ErrTruncated) || statusOf(err) != 0 || res.Written != 9 || string(r.tv.body()) != "cut short" {
		t.Fatalf("%+v %v %q", res, err, r.tv.body())
	}
	if before-r.left() != 9 {
		t.Fatalf("charged %d", before-r.left())
	}
}

func TestAShortKnownBodyEndingInEOFIsTruncated(t *testing.T) {
	r := newRig(t, mp4(100), data("short"))
	_, res, err := r.run(MP4)
	if !errors.Is(err, ErrTruncated) || res.Written != 5 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestABrokenReadDropsItsPartialChunkButChargesIt(t *testing.T) {
	r := newRig(t, mp4(2*chunk), zeros(chunk), data("part"), fail(transport.ErrRead))
	before := r.left()
	_, res, err := r.run(MP4)
	if !errors.Is(err, ErrUpstream) || statusOf(err) != 0 || res.Written != chunk {
		t.Fatalf("%+v %v", res, err)
	}
	if before-r.left() != chunk+4 {
		t.Fatalf("charged %d", before-r.left())
	}
	if err.Error() != "stream: upstream" {
		t.Fatalf("error text %q", err)
	}
}

func TestAChunkedBodyCutShortIsABrokenRead(t *testing.T) {
	resp := answer(200, "Content-Type", "video/mp4", "Transfer-Encoding", "chunked")
	r := newRig(t, resp, data("abc"), fail(io.ErrUnexpectedEOF))
	_, res, err := r.run(MP4)
	if !errors.Is(err, ErrUpstream) || res.Written != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	r = newRig(t, mp4Unknown(), data("abc"), fail(io.ErrUnexpectedEOF))
	if _, res, err := r.run(MP4); !errors.Is(err, ErrUpstream) || res.Written != 0 {
		t.Fatalf("close-delimited: %+v %v", res, err)
	}
}

func TestABodyThatNeverProgressesIsBroken(t *testing.T) {
	r := newRig(t, mp4(10))
	stuck := &stuckBody{}
	r.resp.Body = stuck
	s, err := r.prepare(MP4)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Copy(r.tv); !errors.Is(err, ErrUpstream) || stuck.reads > 1000 {
		t.Fatalf("%v after %d reads", err, stuck.reads)
	}
	s.Close()
	if !stuck.closed {
		t.Fatal("not closed")
	}
}

type stuckBody struct {
	closed bool
	reads  int
}

func (s *stuckBody) Read([]byte) (int, error)        { s.reads++; return 0, nil }
func (s *stuckBody) Close() error                    { s.closed = true; return nil }
func (s *stuckBody) SetReadDeadline(time.Time) error { return nil }

func TestLiveIsAskedBeforeAndAfterEveryChunk(t *testing.T) {
	r := newRig(t, mp4(2*chunk), zeros(2*chunk))
	if _, _, err := r.run(MP4); err != nil {
		t.Fatal(err)
	}
	// answer() once, then (before take, after read) for each of two chunks.
	if r.lives.count() != 5 {
		t.Fatalf("live calls %d", r.lives.count())
	}
}

func TestADeadTokenIs404BeforeAnyRead(t *testing.T) {
	r := newRig(t, mp4(7), data("MP4DATA"))
	r.lives.script = []bool{false}
	_, _, err := r.run(MP4)
	if !errors.Is(err, ErrGone) || statusOf(err) != 404 || r.body.reads != 0 {
		t.Fatalf("%v reads %d", err, r.body.reads)
	}
}

func TestExpiryOrRevocationStopsAStreamBeforeTheNextChunk(t *testing.T) {
	// Alive for answer(), chunk 1 before and after; dead before chunk 2.
	r := newRig(t, mp4(3*chunk), zeros(3*chunk))
	r.lives.script = []bool{true, true, true, false}
	before := r.left()
	_, res, err := r.run(MP4)
	if !errors.Is(err, ErrRevoked) || statusOf(err) != 0 || res.Written != chunk || before-r.left() != chunk {
		t.Fatalf("%+v %v charged %d", res, err, before-r.left())
	}
	// Dead after the read: the chunk is charged (it was received) but never written.
	r = newRig(t, mp4(3*chunk), zeros(3*chunk))
	r.lives.script = []bool{true, true, false}
	before = r.left()
	_, res, err = r.run(MP4)
	if !errors.Is(err, ErrRevoked) || res.Written != 0 || before-r.left() != chunk {
		t.Fatalf("after read: %+v %v charged %d", res, err, before-r.left())
	}
}

func TestAWriteFailureEndsTheCopy(t *testing.T) {
	r := newRig(t, mp4(2*chunk), zeros(2*chunk))
	r.tv.failAt = 2
	_, res, err := r.run(MP4)
	if !errors.Is(err, ErrWrite) || statusOf(err) != 0 || res.Written != chunk {
		t.Fatalf("%+v %v", res, err)
	}
	if err.Error() != "stream: write" {
		t.Fatalf("text %q", err)
	}
	r = newRig(t, mp4(2*chunk), zeros(2*chunk))
	r.tv.failAt, r.tv.short = 1, true
	if _, res, err := r.run(MP4); !errors.Is(err, ErrWrite) || res.Written != 0 {
		t.Fatalf("short write: %+v %v", res, err)
	}
}

func TestCopyRunsOnce(t *testing.T) {
	r := newRig(t, mp4(3), data("abc"))
	s, err := r.prepare(MP4)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Copy(r.tv); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Copy(r.tv); !errors.Is(err, ErrState) {
		t.Fatalf("second copy: %v", err)
	}
	s.Close()
	s.Close()
	if r.body.closes == 0 {
		t.Fatal("not closed")
	}
}

func TestCopyAfterCloseDoesNothing(t *testing.T) {
	r := newRig(t, mp4(3), data("abc"))
	s, err := r.prepare(MP4)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if res, err := s.Copy(r.tv); !errors.Is(err, ErrState) || res.Written != 0 || r.body.reads != 0 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestARefusedAnswerIsClosedAndCostsNothing(t *testing.T) {
	r := newRig(t, answer(403, "Content-Type", "video/mp4", "Content-Length", "12"), data("SENTINELBODY"))
	before := r.left()
	_, _, err := r.run(MP4)
	if !errors.Is(err, ErrStatus) || r.body.reads != 0 || r.left() != before || r.lives.count() != 0 {
		t.Fatalf("%v reads %d", err, r.body.reads)
	}
}

func TestConfigIsRequired(t *testing.T) {
	r := newRig(t, mp4(3), data("abc"))
	for _, cfg := range []Config{{}, {Now: r.clock.Now}, {Live: r.lives.Live}} {
		r.body.closed = false
		_, err := Prepare(context.Background(), cfg, MP4, r.resp, r.held.entry)
		if !errors.Is(err, ErrConfig) || !r.body.isClosed() {
			t.Fatalf("%+v: %v", cfg, err)
		}
	}
	r.body.closed = false
	if _, err := Prepare(context.Background(), r.cfg, Kind(0), r.resp, r.held.entry); !errors.Is(err, ErrConfig) || !r.body.isClosed() {
		t.Fatalf("kind 0: %v", err)
	}
	if _, err := Prepare(context.Background(), r.cfg, MP4, r.resp, token.Entry{}); !errors.Is(err, ErrConfig) {
		t.Fatalf("zero entry: %v", err)
	}
}

const chunk = 64 << 10

// ---------------------------------------------------------------- segments

func segment(ctype string, length int) *transport.Response {
	if length < 0 {
		return answer(200, "Content-Type", ctype)
	}
	return answer(200, "Content-Type", ctype, "Content-Length", strconv.Itoa(length))
}

func TestSegmentTypeIsChosenFromTheFirstChunk(t *testing.T) {
	r := newRig(t, segment(untyped, len(ts)), bytesPart(ts[:10]), bytesPart(ts[10:]))
	before := r.left()
	plan, res, err := r.run(Video)
	if err != nil || plan.ContentType != "video/mp2t" || res.Written != int64(len(ts)) || !bytes.Equal(r.tv.body(), ts) {
		t.Fatalf("%+v %+v %v", plan, res, err)
	}
	if before-r.left() != int64(len(ts)) {
		t.Fatalf("charged %d", before-r.left())
	}
	if sizes := r.tv.sizes(); len(sizes) != 1 {
		t.Fatalf("the first chunk is one write: %v", sizes)
	}
	// answer(): live before the first read and after it; copy: left is 0, no more calls.
	if r.lives.count() != 2 {
		t.Fatalf("live calls %d", r.lives.count())
	}
}

func TestAnUnidentifiableSegmentIs502BeforeTheHead(t *testing.T) {
	r := newRig(t, segment(untyped, -1), data("<html>nothing"))
	_, _, err := r.run(Video)
	if !errors.Is(err, ErrType) || statusOf(err) != 502 {
		t.Fatalf("%v", err)
	}
	r = newRig(t, segment(untyped, -1))
	if _, _, err := r.run(Audio); !errors.Is(err, ErrType) {
		t.Fatalf("empty: %v", err)
	}
}

func TestATokenThatDiesDuringTheFirstReadIs404(t *testing.T) {
	r := newRig(t, segment("video/mp2t", len(ts)), bytesPart(ts))
	r.lives.script = []bool{true, false}
	before := r.left()
	_, _, err := r.run(Video)
	if !errors.Is(err, ErrGone) || statusOf(err) != 404 || before-r.left() != int64(len(ts)) {
		t.Fatalf("%v charged %d", err, before-r.left())
	}
}

func TestAFailedFirstReadIs502(t *testing.T) {
	r := newRig(t, segment("video/mp2t", 100), data("G"), fail(transport.ErrRead))
	_, _, err := r.run(Video)
	if !errors.Is(err, ErrUpstream) || statusOf(err) != 502 {
		t.Fatalf("%v", err)
	}
}

func TestASegmentWithoutALengthIsCappedAt16MiB(t *testing.T) {
	r := newRig(t, segment("video/mp2t", -1), zeros(16*mib), data("over"))
	plan, res, err := r.run(Video)
	if err != nil || res != (Result{Written: 16 * mib, Capped: true}) || plan.Mode != CloseDelimited {
		t.Fatalf("%+v %+v %v", plan, res, err)
	}
}

func TestASegmentWithAKnownLengthReadsOnFromTheFirstChunk(t *testing.T) {
	r := newRig(t, segment("video/mp2t", 3*chunk), zeros(3*chunk))
	plan, res, err := r.run(Video)
	if err != nil || res.Written != 3*chunk || plan.Length != 3*chunk {
		t.Fatalf("%+v %+v %v", plan, res, err)
	}
	if sizes := r.tv.sizes(); len(sizes) != 3 {
		t.Fatalf("writes %v", sizes)
	}
}

func TestASegmentRangeIsPassedThrough(t *testing.T) {
	resp := answer(206, "Content-Type", untyped, "Content-Range", "bytes 0-99/404", "Content-Length", "100")
	r := newRig(t, resp, bytesPart(append(ts, ts...)[:100]))
	plan, _, err := r.run(Video)
	if err != nil || plan.Status != 206 || plan.ContentRange != "bytes 0-99/404" {
		t.Fatalf("%+v %v", plan, err)
	}
}

func TestTheAllowanceIsSharedAndChargedPerSegment(t *testing.T) {
	r := newRig(t, segment("video/mp2t", len(ts)), bytesPart(ts))
	r.held.spend(int64(len(ts)) + 10)
	if _, _, err := r.run(Video); err != nil || r.left() != 10 {
		t.Fatalf("%v left %d", err, r.left())
	}
	r2 := newRig(t, segment("video/mp2t", len(ts)), bytesPart(ts))
	r2.held = r.held
	if _, _, err := r2.run(Video); !errors.Is(err, ErrBudget) {
		t.Fatalf("%v", err)
	}
}
