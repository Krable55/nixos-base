package relay

import (
	"bytes"
	"context"
	"io"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/media/transport"
)

// settled waits for the goroutine count to fall back to base (the leak check: goleak is not a
// module dependency, so this counts goroutines directly).
func settled(t testing.TB, base int) {
	t.Helper()
	for i := 0; i < 2000; i++ {
		if runtime.NumGoroutine() <= base {
			return
		}
		time.Sleep(time.Millisecond)
	}
	buf := make([]byte, 1<<16)
	n := runtime.Stack(buf, true)
	t.Fatalf("goroutines: %d > %d\n%s", runtime.NumGoroutine(), base, buf[:n])
}

// blockingMP4 answers with a body that hands out first and then blocks until closed.
func blockingMP4(f *fixture, first string) (*body, chan struct{}) {
	b := newBody([]byte(first))
	b.block, b.blocked = make(chan struct{}), make(chan struct{})
	blocked := b.blocked
	f.mp4.respond = func(context.Context, string, string) (*transport.Response, error) {
		return response(200, map[string]string{"Content-Type": "video/mp4"}, b), nil
	}
	return b, blocked
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func copyInBackground(m *Media) chan error {
	done := make(chan error, 1)
	go func() { _, err := m.Copy(&syncBuffer{}); done <- err }()
	return done
}

func waitErr(t testing.TB, done chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("copy never returned")
	}
	return nil
}

func TestCopyEndsWhenTheTVLeaves(t *testing.T) {
	base := runtime.NumGoroutine()
	f := newFixture(t)
	r := f.relay()
	tok := f.issued(r)
	b, blocked := blockingMP4(f, "head")
	ctx, cancel := context.WithCancel(context.Background())
	m, err := r.MP4(ctx, tok, nil)
	if err != nil {
		t.Fatal(err)
	}
	done := copyInBackground(m)
	recv(t, blocked)
	cancel()
	err = waitErr(t, done)
	if err == nil || statusOf(t, err) != 0 {
		t.Fatalf("got %v", err)
	}
	m.Close()
	if !b.isClosed() || r.mp4Slots.InUse() != 0 {
		t.Fatal("released")
	}
	settled(t, base)
}

func TestCopyEndsWhenTheTokenIsRevoked(t *testing.T) {
	base := runtime.NumGoroutine()
	f := newFixture(t)
	r := f.relay()
	tok := f.issued(r)
	b, blocked := blockingMP4(f, "head")
	m, err := r.MP4(context.Background(), tok, nil)
	if err != nil {
		t.Fatal(err)
	}
	done := copyInBackground(m)
	recv(t, blocked)
	// A new title replaces the token, as the TV moving on does.
	if _, err := r.ResolveV1(context.Background(), "show:2", loader(previewBody(t, mp4Fields(nil)), nil)); err != nil {
		t.Fatal(err)
	}
	if err := waitErr(t, done); err == nil || statusOf(t, err) != 0 {
		t.Fatalf("got %v", err)
	}
	m.Close()
	if !b.isClosed() {
		t.Fatal("body closed")
	}
	settled(t, base)
}

func TestCloseDuringCopy(t *testing.T) {
	base := runtime.NumGoroutine()
	f := newFixture(t)
	r := f.relay()
	tok := f.issued(r)
	_, blocked := blockingMP4(f, "")
	m, err := r.MP4(context.Background(), tok, nil)
	if err != nil {
		t.Fatal(err)
	}
	done := copyInBackground(m)
	recv(t, blocked)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() { defer wg.Done(); m.Close() }()
	}
	wg.Wait()
	if err := waitErr(t, done); err == nil || statusOf(t, err) != 0 {
		t.Fatalf("got %v", err)
	}
	if r.mp4Slots.InUse() != 0 {
		t.Fatal("slot released once")
	}
	settled(t, base)
}

// The token's expiry, seen through Live, ends a stream between chunks.
func TestCopyEndsAtExpiry(t *testing.T) {
	f := newFixture(t)
	r := f.relay()
	tok := f.issued(r)
	payload := strings.Repeat("x", 200<<10)
	b := newBody([]byte(payload))
	f.mp4.respond = func(context.Context, string, string) (*transport.Response, error) {
		return response(200, map[string]string{"Content-Type": "video/mp4", "Content-Length": "204800"}, b), nil
	}
	m, err := r.MP4(context.Background(), tok, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	w := writerFunc(func(p []byte) (int, error) { f.clock.Advance(time.Hour); return len(p), nil })
	res, err := m.Copy(w)
	if err == nil || statusOf(t, err) != 0 || res.Written >= int64(len(payload)) {
		t.Fatalf("got %+v %v", res, err)
	}
}

type writerFunc func([]byte) (int, error)

func (w writerFunc) Write(p []byte) (int, error) { return w(p) }

// Many mixed requests, refused and served, leave no goroutine, slot or open body behind.
func TestNoLeaksUnderChurn(t *testing.T) {
	base := runtime.NumGoroutine()
	f := newFixture(t)
	r := f.relay()
	tok := f.hlsToken(r)
	var mu sync.Mutex
	var bodies []*body
	answer := func(ctx context.Context, _, _ string) (*transport.Response, error) {
		b := newBody([]byte("G" + strings.Repeat("\x00", 4000)))
		mu.Lock()
		bodies = append(bodies, b)
		mu.Unlock()
		return response(200, map[string]string{"Content-Type": "video/mp2t", "Content-Length": "4001"}, b), nil
	}
	f.mp4.respond, f.segs.respond = answer, answer
	var wg sync.WaitGroup
	for i := range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			names := []string{"m.m3u8", "v.m3u8", "a.m3u8", "v/0", "a/1", "v/99", "zz"}
			a, err := r.HLS(ctx, tok, names[i%len(names)], nil)
			if err == nil && a.Media != nil {
				if i%3 == 0 {
					cancel()
				}
				_, _ = a.Media.Copy(io.Discard)
				a.Media.Close()
			}
			if m, err := r.MP4(ctx, tok, nil); err == nil {
				_, _ = m.Copy(io.Discard)
				m.Close()
			}
		}()
	}
	wg.Wait()
	if r.mp4Slots.InUse()+r.segSlots.InUse()+r.manifestSlots.InUse() != 0 {
		t.Fatal("slots held")
	}
	mu.Lock()
	for i, b := range bodies {
		if !b.isClosed() {
			t.Errorf("body %d open", i)
		}
	}
	mu.Unlock()
	settled(t, base)
}
