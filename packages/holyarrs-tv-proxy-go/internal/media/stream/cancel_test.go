package stream

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/media/transport"
)

// within fails the test unless f returns within a generous real-time bound.
func within(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("did not return")
	}
}

func blocking(b *fakeBody) chan struct{} {
	b.block = make(chan struct{})
	b.blocked = make(chan struct{})
	return b.blocked
}

func TestCancelEndsABlockedRead(t *testing.T) {
	r := newRig(t, mp4(3*chunk), zeros(chunk))
	waiting := blocking(r.body)
	ctx, cancel := context.WithCancel(context.Background())
	s, err := Prepare(ctx, r.cfg, MP4, r.resp, r.held.entry)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var res Result
	within(t, func() {
		go func() { <-waiting; cancel() }()
		res, err = s.Copy(r.tv)
	})
	if !errors.Is(err, ErrCanceled) || statusOf(err) != 0 || res.Written != chunk || !r.body.isClosed() {
		t.Fatalf("%+v %v closed %v", res, err, r.body.isClosed())
	}
}

func TestRevocationEndsABlockedRead(t *testing.T) {
	r := newRig(t, mp4(3*chunk), zeros(chunk))
	waiting := blocking(r.body)
	s, err := r.prepare(MP4)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var res Result
	within(t, func() {
		go func() { <-waiting; r.held.table.Revoke(r.held.entry.Token()) }()
		res, err = s.Copy(r.tv)
	})
	if !errors.Is(err, ErrRevoked) || statusOf(err) != 0 || res.Written != chunk {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestRevocationDuringTheFirstSegmentReadIs404(t *testing.T) {
	r := newRig(t, segment("video/mp2t", -1), data("G"))
	waiting := blocking(r.body)
	var err error
	within(t, func() {
		go func() { <-waiting; r.held.table.Revoke(r.held.entry.Token()) }()
		_, err = r.prepare(Video)
	})
	if !errors.Is(err, ErrGone) || statusOf(err) != 404 || !r.body.isClosed() {
		t.Fatalf("%v", err)
	}
}

func TestCancelDuringTheFirstSegmentReadSendsNothing(t *testing.T) {
	r := newRig(t, segment("video/mp2t", -1), data("G"))
	waiting := blocking(r.body)
	ctx, cancel := context.WithCancel(context.Background())
	var err error
	within(t, func() {
		go func() { <-waiting; cancel() }()
		_, err = Prepare(ctx, r.cfg, Video, r.resp, r.held.entry)
	})
	if !errors.Is(err, ErrCanceled) || statusOf(err) != 0 || !r.body.isClosed() {
		t.Fatalf("%v", err)
	}
}

func TestACanceledCallerGetsNothing(t *testing.T) {
	r := newRig(t, mp4(3), data("abc"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Prepare(ctx, r.cfg, MP4, r.resp, r.held.entry)
	if !errors.Is(err, ErrCanceled) || statusOf(err) != 0 || !r.body.isClosed() || r.lives.count() != 0 {
		t.Fatalf("%v", err)
	}
	// A refusal still wins over the hang-up, as in Python (check runs before watch.started).
	r = newRig(t, answer(500, "Content-Type", "video/mp4"))
	if _, err := Prepare(ctx, r.cfg, MP4, r.resp, r.held.entry); !errors.Is(err, ErrStatus) {
		t.Fatalf("%v", err)
	}
}

func TestAReadThatEndsWithAHangUpIsNotWritten(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := newRig(t, mp4(2*chunk), zeros(chunk), hook(cancel), zeros(chunk))
	r.body.max = chunk
	s, err := Prepare(ctx, r.cfg, MP4, r.resp, r.held.entry)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	res, err := s.Copy(r.tv)
	if !errors.Is(err, ErrCanceled) || res.Written != chunk {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestAWriteFailureAfterAHangUpIsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := newRig(t, mp4(2*chunk), zeros(2*chunk))
	r.tv.failAt = 2
	r.tv.onWrite = func(int) { cancel() }
	s, err := Prepare(ctx, r.cfg, MP4, r.resp, r.held.entry)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = s.Copy(r.tv)
	if !errors.Is(err, ErrCanceled) {
		t.Fatalf("%v", err)
	}
}

func TestCloseDuringCopyIsSafe(t *testing.T) {
	r := newRig(t, mp4(3*chunk), zeros(chunk))
	waiting := blocking(r.body)
	s, err := r.prepare(MP4)
	if err != nil {
		t.Fatal(err)
	}
	within(t, func() {
		go func() { <-waiting; s.Close() }()
		_, err = s.Copy(r.tv)
	})
	if !errors.Is(err, ErrUpstream) {
		t.Fatalf("%v", err)
	}
	s.Close()
}

// ---------------------------------------------------------------- limits

func TestSetupBoundsTheFirstByteThenIdleBoundsEachRead(t *testing.T) {
	r := newRig(t, mp4(2*chunk), zeros(chunk), zeros(chunk))
	r.body.max = chunk
	r.cfg.Setup, r.cfg.Idle = 3*time.Second, 7*time.Second
	if _, _, err := r.run(MP4); err != nil {
		t.Fatal(err)
	}
	now := r.clock.Now()
	if len(r.body.deadlines) < 2 || !r.body.deadlines[0].Equal(now.Add(3*time.Second)) ||
		!r.body.deadlines[1].Equal(now.Add(7*time.Second)) {
		t.Fatalf("deadlines %v", r.body.deadlines)
	}
	if !r.tv.deadlines[0].Equal(now.Add(7 * time.Second)) {
		t.Fatalf("write deadline %v", r.tv.deadlines[0])
	}
}

func TestDefaultsAre20SecondsAndNoTotal(t *testing.T) {
	r := newRig(t, mp4(1), data("x"))
	if _, _, err := r.run(MP4); err != nil {
		t.Fatal(err)
	}
	if !r.body.deadlines[0].Equal(r.clock.Now().Add(20 * time.Second)) {
		t.Fatalf("deadline %v", r.body.deadlines[0])
	}
}

func TestTimeoutsAreNamedByTheLimitThatEndedThem(t *testing.T) {
	timeout := fail(transport.ErrTimeout)
	cases := []struct {
		name  string
		parts []part
		total time.Duration
		want  *Error
		wrote int64
	}{
		{"setup", []part{timeout}, 0, ErrSetup, 0},
		{"idle", []part{zeros(chunk), timeout}, 0, ErrIdle, chunk},
		{"total-first", []part{timeout}, 2 * time.Second, ErrTotal, 0},
		{"total-later", []part{zeros(chunk), timeout}, 2 * time.Second, ErrTotal, chunk},
	}
	for _, c := range cases {
		r := newRig(t, mp4(2*chunk), c.parts...)
		r.body.max = chunk
		r.cfg.Total = c.total
		_, res, err := r.run(MP4)
		if !errors.Is(err, c.want) || statusOf(err) != 0 || res.Written != c.wrote {
			t.Fatalf("%s: %+v %v", c.name, res, err)
		}
	}
	r := newRig(t, segment("video/mp2t", -1), timeout)
	if _, _, err := r.run(Video); !errors.Is(err, ErrSetup) || statusOf(err) != 502 {
		t.Fatalf("segment setup: %v", err)
	}
}

func TestTotalCapsEveryDeadlineAndStopsBetweenChunks(t *testing.T) {
	r := newRig(t, mp4(3*chunk), zeros(3*chunk))
	r.body.max = chunk
	r.cfg.Total = 30 * time.Second
	start := r.clock.Now()
	r.tv.onWrite = func(int) { r.clock.Advance(15 * time.Second) }
	_, res, err := r.run(MP4)
	if !errors.Is(err, ErrTotal) || res.Written != 2*chunk {
		t.Fatalf("%+v %v", res, err)
	}
	end := start.Add(30 * time.Second)
	for _, d := range append(append([]time.Time(nil), r.body.deadlines...), r.tv.deadlines[:2]...) {
		if d.After(end) {
			t.Fatalf("deadline %v past %v", d, end)
		}
	}
	if !r.body.deadlines[1].Equal(end) {
		t.Fatalf("second read deadline %v, want %v", r.body.deadlines[1], end)
	}
}

func TestNegativeLimitsAreRefused(t *testing.T) {
	for _, mod := range []func(*Config){func(c *Config) { c.Setup = -1 }, func(c *Config) { c.Idle = -1 },
		func(c *Config) { c.Total = -1 }} {
		r := newRig(t, mp4(1), data("x"))
		mod(&r.cfg)
		if _, err := r.prepare(MP4); !errors.Is(err, ErrConfig) {
			t.Fatalf("%v", err)
		}
	}
}

// ---------------------------------------------------------------- cleanup

func settle(t *testing.T, before int) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if runtime.NumGoroutine() <= before {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("goroutines %d, before %d", runtime.NumGoroutine(), before)
}

func TestNoGoroutineOutlivesClose(t *testing.T) {
	before := runtime.NumGoroutine()
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r := newRig(t, mp4(2*chunk), zeros(2*chunk))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s, err := Prepare(ctx, r.cfg, MP4, r.resp, r.held.entry)
			if err != nil {
				t.Error(err)
				return
			}
			if i%2 == 0 {
				s.Copy(r.tv)
			}
			s.Close()
		}(i)
	}
	wg.Wait()
	settle(t, before)
	// Refusals start nothing either.
	r := newRig(t, answer(500, "Content-Type", "video/mp4"))
	r.prepare(MP4)
	settle(t, before)
}

func TestAStreamNeverClosedByItsCallerStillStopsWatchingAtCancel(t *testing.T) {
	before := runtime.NumGoroutine()
	r := newRig(t, mp4(1), data("x"))
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := Prepare(ctx, r.cfg, MP4, r.resp, r.held.entry); err != nil {
		t.Fatal(err)
	}
	cancel()
	settle(t, before)
	if !r.body.isClosed() {
		t.Fatal("body left open after cancel")
	}
}
