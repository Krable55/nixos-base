package stream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/media/transport"
)

// Tests written against mutation survivors: each pins one boundary or branch exactly.

func TestEveryErrorHasItsStatus(t *testing.T) {
	want := map[*Error]int{
		ErrStatus: 502, ErrType: 502, ErrEncoding: 502, ErrFraming: 502, ErrLength: 502, ErrHeader: 502,
		ErrUpstream: 502, ErrSetup: 502, ErrIdle: 502, ErrTotal: 502, ErrConfig: 502,
		ErrGone: 404, ErrBudget: 429, ErrBusy: 429, ErrRange: 416,
		ErrTruncated: 0, ErrSpent: 0, ErrRevoked: 0, ErrCanceled: 0, ErrWrite: 0, ErrState: 0,
	}
	reasons := map[string]bool{}
	for e, status := range want {
		if e.Status() != status {
			t.Errorf("%s: status %d, want %d", e.Reason(), e.Status(), status)
		}
		if reasons[e.Reason()] {
			t.Errorf("reason %q used twice", e.Reason())
		}
		reasons[e.Reason()] = true
		if e.Error() != "stream: "+e.Reason() || e.Upstream() != 0 {
			t.Errorf("%q %d", e.Error(), e.Upstream())
		}
	}
	if errors.Is(ErrType, ErrStatus) || !errors.Is(&Error{reason: "type"}, ErrType) {
		t.Fatal("Is must match by reason only")
	}
}

func TestEachRedactionMethodGivesTheMarker(t *testing.T) {
	r := newRig(t, mp4(1), data("x"))
	s, err := r.prepare(MP4)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.String() != redacted || s.GoString() != redacted || fmt.Sprintf("%v|%#v|%d", s, s, s) != redacted+"|"+redacted+"|"+redacted {
		t.Fatalf("%q %q %v", s.String(), s.GoString(), s)
	}
	if v := s.LogValue(); v.Kind() != slog.KindString || v.String() != redacted {
		t.Fatalf("log %v", v)
	}
	if j, _ := json.Marshal(s); string(j) != `"`+redacted+`"` {
		t.Fatalf("json %s", j)
	}
	if b, _ := s.MarshalText(); string(b) != redacted {
		t.Fatalf("text %s", b)
	}
}

func TestZeroLengthNeedsNoAllowance(t *testing.T) {
	r := newRig(t, mp4(0))
	r.held.spend(0)
	if _, _, err := r.run(MP4); err != nil {
		t.Fatalf("%v", err)
	}
}

func TestHangUpWinsOverRevocationWhenBothEndARead(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := newRig(t, mp4(2*chunk), zeros(chunk))
	r.body.parts = append(r.body.parts, hook(func() { cancel(); r.held.table.Revoke(r.held.entry.Token()) }), fail(transport.ErrRead))
	r.body.max = chunk
	s, err := Prepare(ctx, r.cfg, MP4, r.resp, r.held.entry)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Copy(r.tv); !errors.Is(err, ErrCanceled) {
		t.Fatalf("%v", err)
	}
}

// eofBody hands out all its data together with io.EOF.
type eofBody struct{ data []byte }

func (b *eofBody) Read(p []byte) (int, error) {
	n := copy(p, b.data)
	b.data = b.data[n:]
	return n, io.EOF
}
func (b *eofBody) Close() error                    { return nil }
func (b *eofBody) SetReadDeadline(time.Time) error { return nil }

func TestAnEndSeenWithTheLastBytesIsNotASpentAllowance(t *testing.T) {
	r := newRig(t, mp4Unknown())
	r.resp.Body = &eofBody{data: []byte("abc")}
	r.held.spend(3)
	s, err := r.prepare(MP4)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	res, err := s.Copy(r.tv)
	if err != nil || res.Written != 3 || res.Capped {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestMoreSniffingBoundaries(t *testing.T) {
	h := head{status: 206, ctype: untyped, contentRange: "bytes 01-99/404"}
	if _, ok := segmentType(Video, h, ts); ok {
		t.Fatal("bytes 01- is a later part")
	}
	if got, ok := segmentType(Audio, head{status: 200, ctype: untyped}, []byte("ID3")); !ok || got != "audio/aac" {
		t.Fatalf("bare ID3: %q %v", got, ok)
	}
	if _, ok := segmentType(MP4, head{status: 200, ctype: untyped}, ts); ok {
		t.Fatal("an MP4 is never sniffed")
	}
}

func TestMoreRangeAndWhitespaceBoundaries(t *testing.T) {
	for _, v := range []string{"bytes:0-", "bytesx0-1", "bytes0-", "bytes=5", "bytes=007"} {
		if _, err := CheckRange([]string{v}); !errors.Is(err, ErrRange) {
			t.Fatalf("%q: %v", v, err)
		}
	}
	for _, c := range []string{"\x1cidentity\x1f", "\x1didentity\x1e", "\x0bidentity\x0c"} {
		if _, err := check(MP4, answer(200, "Content-Type", "video/mp4", "Content-Encoding", c)); err != nil {
			t.Fatalf("%q: %v", c, err)
		}
	}
	if _, err := check(MP4, answer(200, "Content-Type", "video/mp4", "Content-Encoding", "\x1bidentity")); !errors.Is(err, ErrEncoding) {
		t.Fatalf("0x1b is not space: %v", err)
	}
}

func TestSetupDefaultsToTheConfiguredIdle(t *testing.T) {
	r := newRig(t, mp4(1), data("x"))
	r.cfg.Idle = 7 * time.Second
	if _, _, err := r.run(MP4); err != nil {
		t.Fatal(err)
	}
	if !r.body.deadlines[0].Equal(r.clock.Now().Add(7 * time.Second)) {
		t.Fatalf("deadline %v", r.body.deadlines[0])
	}
}

func TestSetupLastsUntilAByteArrives(t *testing.T) {
	r := newRig(t, mp4(3), data(""), data("a"), data("bc"))
	r.cfg.Setup, r.cfg.Idle = 3*time.Second, 7*time.Second
	stutter := &stutterBody{inner: r.body, empties: map[int]int{0: 1}}
	r.resp.Body = stutter
	if _, _, err := r.run(MP4); err != nil {
		t.Fatal(err)
	}
	now := r.clock.Now()
	d := r.body.deadlines
	if len(d) != 3 || !d[0].Equal(now.Add(3*time.Second)) || !d[1].Equal(now.Add(3*time.Second)) || !d[2].Equal(now.Add(7*time.Second)) {
		t.Fatalf("deadlines %v", d)
	}
}

func TestATotalOfOneNanosecondCounts(t *testing.T) {
	r := newRig(t, mp4(1), fail(transport.ErrTimeout))
	r.cfg.Total = 1
	if _, _, err := r.run(MP4); !errors.Is(err, ErrTotal) {
		t.Fatalf("%v", err)
	}
	if !r.body.deadlines[0].Equal(r.clock.Now().Add(1)) {
		t.Fatalf("deadline %v", r.body.deadlines[0])
	}
}

// stutterBody inserts empty, error-free reads before given reads of inner.
type stutterBody struct {
	inner   *fakeBody
	empties map[int]int // read number -> empty reads before it
	n       int
}

func (b *stutterBody) Read(p []byte) (int, error) {
	if b.empties[b.n] > 0 {
		b.empties[b.n]--
		return 0, nil
	}
	b.n++
	return b.inner.Read(p)
}
func (b *stutterBody) Close() error                      { return b.inner.Close() }
func (b *stutterBody) SetReadDeadline(t time.Time) error { return b.inner.SetReadDeadline(t) }

func TestEmptyReadsAreToleratedUpTo99InARow(t *testing.T) {
	run := func(empties map[int]int) error {
		r := newRig(t, mp4(3), data("a"), data("b"), data("c"))
		r.resp.Body = &stutterBody{inner: r.body, empties: empties}
		_, _, err := r.run(MP4)
		return err
	}
	if err := run(map[int]int{0: 99, 1: 99, 2: 99}); err != nil {
		t.Fatalf("99 each, reset between: %v", err)
	}
	if err := run(map[int]int{1: 100}); !errors.Is(err, ErrUpstream) {
		t.Fatalf("100 in a row: %v", err)
	}
}

type failingDeadlineBody struct{ fakeBody }

func (b *failingDeadlineBody) SetReadDeadline(time.Time) error { return errors.New("SENTINEL closed") }

func TestAFailedReadDeadlineIsABrokenRead(t *testing.T) {
	r := newRig(t, mp4(1))
	r.resp.Body = &failingDeadlineBody{fakeBody{parts: []part{data("x")}}}
	_, _, err := r.run(MP4)
	if !errors.Is(err, ErrUpstream) {
		t.Fatalf("%v", err)
	}
}

type failingDeadlineSink struct{ sink }

func (s *failingDeadlineSink) SetWriteDeadline(time.Time) error { return errors.New("SENTINEL closed") }

func TestAFailedWriteDeadlineIsAFailedWrite(t *testing.T) {
	r := newRig(t, mp4(1), data("x"))
	s, err := r.prepare(MP4)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tv := &failingDeadlineSink{}
	if _, err := s.Copy(tv); !errors.Is(err, ErrWrite) || len(tv.writes) != 0 {
		t.Fatalf("%v writes %d", err, len(tv.writes))
	}
}

type hangUpSink struct {
	sink
	cancel func()
}

func (s *hangUpSink) Write(p []byte) (int, error) { s.cancel(); return 0, errors.New("SENTINEL reset") }

func TestAWriteThatFailsBecauseTheTVLeftIsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := newRig(t, mp4(1), data("x"))
	s, err := Prepare(ctx, r.cfg, MP4, r.resp, r.held.entry)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Copy(&hangUpSink{cancel: cancel}); !errors.Is(err, ErrCanceled) || statusOf(err) != 0 {
		t.Fatalf("%v", err)
	}
}

func TestAFailedFirstWriteStopsAtOnce(t *testing.T) {
	r := newRig(t, segment("video/mp2t", 2*chunk), zeros(2*chunk))
	r.tv.failAt = 1
	_, res, err := r.run(Video)
	reads := r.body.reads
	if !errors.Is(err, ErrWrite) || res.Written != 0 || len(r.tv.writes) != 0 || r.lives.count() != 2 {
		t.Fatalf("%+v %v writes %d lives %d reads %d", res, err, len(r.tv.writes), r.lives.count(), reads)
	}
}

func TestPrepareWithoutAResponseDoesNotPanic(t *testing.T) {
	r := newRig(t, mp4(1))
	if _, err := Prepare(context.Background(), r.cfg, MP4, nil, r.held.entry); !errors.Is(err, ErrFraming) {
		t.Fatalf("%v", err)
	}
	if _, err := Prepare(context.Background(), r.cfg, MP4, &transport.Response{Status: 200}, r.held.entry); !errors.Is(err, ErrFraming) {
		t.Fatalf("%v", err)
	}
	if _, err := Prepare(context.Background(), Config{}, MP4, nil, r.held.entry); !errors.Is(err, ErrConfig) {
		t.Fatalf("%v", err)
	}
	if strings.Contains(fmt.Sprint(r.held.entry), "SECRETURL") {
		t.Fatal("entry leaked")
	}
}
