package upstream

// T8a / F-T8-01: artwork bodies are held in memory until the TV has them. The client allocates
// a known Content-Length exactly once, and admits image bodies against a fixed byte budget: a
// caller over budget waits under its own context and the call deadline (no refusal, so the
// statuses stay Python's), and every reservation goes back on Release, on any failure and on
// cancellation.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"runtime"
	"runtime/metrics"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func cupBudgetClient(t testing.TB, tr http.RoundTripper, budget int64, timeout time.Duration) *Client {
	t.Helper()
	c, err := New(Config{BaseURL: "http://h.test", Key: func() string { return cupKey }, Transport: tr,
		ImageBudget: budget, Timeout: timeout})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// The default budget fits MemoryMax=128M with the GC's 2x heap goal and runtime headroom, and
// always admits one image at the cap.
func TestDefaultImageBudget(t *testing.T) {
	if DefaultImageBudget < ImageCap+1 || 2*DefaultImageBudget+32<<20 > 128<<20 {
		t.Fatalf("DefaultImageBudget %d", DefaultImageBudget)
	}
	c := cupClient(t, "http://h.test", &cupTransport{reply: cupFixed(cupImage(1, 1))}, nil)
	if c.imageBudget.max != DefaultImageBudget {
		t.Fatalf("default not applied: %d", c.imageBudget.max)
	}
	if _, err := New(Config{BaseURL: "http://h.test", ImageBudget: ImageCap}); err == nil {
		t.Fatal("a budget below one capped image was accepted")
	}
}

// heldImages runs n Image calls at once, each holding its body until release is closed, and
// reports the most bodies held at one time.
func heldImages(t *testing.T, c *Client, n int, release <-chan struct{}, ctx context.Context) (peak int64, errs []error) {
	t.Helper()
	var held, max atomic.Int64
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := c.Image(ctx, "/big.jpg")
			if err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
				return
			}
			h := held.Add(1)
			for {
				m := max.Load()
				if h <= m || max.CompareAndSwap(m, h) {
					break
				}
			}
			<-release
			held.Add(-1)
			resp.Release()
		}()
	}
	wg.Wait()
	return max.Load(), errs
}

// Concurrent full-cap images: never more bodies held than the budget admits; the rest wait
// (they are not refused) and all complete once bodies are released.
func TestImageBudgetBoundsHeldBodies(t *testing.T) {
	cupNoLeak(t)
	tr := &cupTransport{reply: cupFixed(cupImage(ImageCap, ImageCap))}
	c := cupBudgetClient(t, tr, 2*ImageCap+2, time.Minute)
	release := make(chan struct{})
	go func() {
		// Let waiters pile up, then release slowly so each one is admitted in turn.
		time.Sleep(100 * time.Millisecond)
		close(release)
	}()
	peak, errs := heldImages(t, c, 16, release, cupCtx())
	if len(errs) != 0 {
		t.Fatalf("waiters were refused: %v", errs)
	}
	if peak > 2 {
		t.Fatalf("held %d full-cap bodies with a budget of 2", peak)
	}
	if got := c.imageBudget.inUse(); got != 0 {
		t.Fatalf("budget not returned: %d", got)
	}
}

// Small images share the budget: many fit at once.
func TestImageBudgetAdmitsByBytes(t *testing.T) {
	tr := &cupTransport{reply: cupFixed(cupImage(1000, 1000))}
	c := cupBudgetClient(t, tr, ImageCap+1, time.Minute)
	release := make(chan struct{})
	time.AfterFunc(200*time.Millisecond, func() { close(release) })
	peak, errs := heldImages(t, c, 32, release, cupCtx())
	if len(errs) != 0 || peak != 32 {
		t.Fatalf("small images serialised: peak %d errs %v", peak, errs)
	}
}

// An unknown length reserves the whole cap.
func TestImageBudgetUnknownLengthReservesCap(t *testing.T) {
	tr := &cupTransport{reply: cupFixed(cupImage(10, -1))}
	c := cupBudgetClient(t, tr, ImageCap+1, time.Minute)
	a, err := c.Image(cupCtx(), "/a")
	if err != nil || string(a.Body) != "iiiiiiiiii" {
		t.Fatalf("unknown length: %v", err)
	}
	ctx, cancel := context.WithTimeout(cupCtx(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.Image(ctx, "/b"); cupKindOf(t, err).Kind != KindTimeout {
		t.Fatalf("second unknown-length image admitted beside the first: %v", err)
	}
	a.Release()
	b, err := c.Image(cupCtx(), "/b")
	if err != nil {
		t.Fatal(err)
	}
	b.Release()
}

// A waiter leaves when its caller does, and when the call deadline passes; neither takes or
// keeps a reservation, and the body it was waiting to read is closed.
func TestImageBudgetWaitEndsWithContextAndDeadline(t *testing.T) {
	cupNoLeak(t)
	tr := &cupTransport{reply: cupFixed(cupImage(ImageCap, ImageCap))}
	c := cupBudgetClient(t, tr, ImageCap+1, 80*time.Millisecond)
	held, err := c.Image(cupCtx(), "/held")
	if err != nil {
		t.Fatal(err)
	}
	// The call deadline: KindTimeout, the status Python gives a slow upstream.
	start := time.Now()
	if _, err := c.Image(cupCtx(), "/late"); cupKindOf(t, err).Kind != KindTimeout {
		t.Fatalf("deadline: %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("waited past the deadline")
	}
	// The caller's cancellation.
	ctx, cancel := context.WithCancel(cupCtx())
	done := make(chan error, 1)
	go func() { _, err := c.Image(ctx, "/gone"); done <- err }()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if e := cupKindOf(t, err); e.Kind != KindUnavailable || !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel: %+v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiter ignored cancellation")
	}
	if got := c.imageBudget.inUse(); got != ImageCap {
		t.Fatalf("a waiter kept bytes: %d", got)
	}
	held.Release()
	held.Release() // idempotent: no double credit
	if got := c.imageBudget.inUse(); got != 0 {
		t.Fatalf("after release: %d", got)
	}
	a, err := c.Image(cupCtx(), "/a")
	if err != nil {
		t.Fatal(err)
	}
	ctx2, cancel2 := context.WithTimeout(cupCtx(), 30*time.Millisecond)
	defer cancel2()
	if _, err := c.Image(ctx2, "/b"); err == nil {
		t.Fatal("double release credited the budget twice")
	}
	a.Release()
	if !tr.allClosed() {
		t.Fatal("a body was left open")
	}
}

// Every failure after admission gives the bytes back.
func TestImageBudgetReturnedOnFailure(t *testing.T) {
	for name, r := range map[string]cupReply{
		"short": cupImage(10, ImageCap),
		"broken": func() cupReply {
			r := cupImage(0, 100)
			r.bodyOverride = func() io.ReadCloser { return io.NopCloser(&cupResetReader{n: 5}) }
			return r
		}(),
		"over": cupImage(ImageCap+1, -1),
	} {
		c := cupBudgetClient(t, &cupTransport{reply: cupFixed(r)}, ImageCap+1, time.Second)
		for range 3 {
			if _, err := c.Image(cupCtx(), "/a"); err == nil {
				t.Fatalf("%s accepted", name)
			}
		}
		if got := c.imageBudget.inUse(); got != 0 {
			t.Fatalf("%s kept %d bytes", name, got)
		}
	}
}

// JSON calls never touch the image budget.
func TestJSONIgnoresImageBudget(t *testing.T) {
	r := cupJSONReply(`{}`)
	c := cupBudgetClient(t, &cupTransport{reply: cupFixed(cupImage(ImageCap, ImageCap))}, ImageCap+1, 50*time.Millisecond)
	held, err := c.Image(cupCtx(), "/held")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	c2 := cupBudgetClient(t, &cupTransport{reply: cupFixed(r)}, ImageCap+1, time.Second)
	c2.imageBudget = c.imageBudget
	if _, err := c2.JSON(cupCtx(), "/j"); err != nil {
		t.Fatalf("json waited on the image budget: %v", err)
	}
}

// liveHeap is the bytes in live and not-yet-swept heap objects.
func liveHeap() uint64 {
	s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(s)
	return s[0].Value.Uint64()
}

// The load probe of T8 at the client: 64 concurrent 5 MiB artwork answers, each body held for
// a while as a slow TV would. Heap never grows past the budget plus slack; before the fix it
// grew to roughly 64 x 5 MiB plus ReadAll's doubling slack.
func TestImageLoadHeapIsBounded(t *testing.T) {
	if testing.Short() {
		t.Skip("load probe")
	}
	src := bytes.Repeat([]byte("p"), ImageCap) // shared source: the transport allocates nothing per call
	tr := &cupTransport{reply: func(*http.Request) cupReply {
		return cupReply{header: http.Header{"Content-Type": {"image/jpeg"}}, length: ImageCap,
			bodyOverride: func() io.ReadCloser { return io.NopCloser(bytes.NewReader(src)) }}
	}}
	c := cupBudgetClient(t, tr, DefaultImageBudget, time.Minute)
	runtime.GC()
	base := liveHeap()
	var peak atomic.Uint64
	stop := make(chan struct{})
	sampled := make(chan struct{})
	go func() {
		defer close(sampled)
		for {
			if h := liveHeap(); h > peak.Load() {
				peak.Store(h)
			}
			select {
			case <-stop:
				return
			case <-time.After(200 * time.Microsecond):
			}
		}
	}()
	for _, n := range []int{32, 64} {
		var wg sync.WaitGroup
		var fails atomic.Int64
		for range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				resp, err := c.Image(cupCtx(), "/big.jpg")
				if err != nil {
					fails.Add(1)
					return
				}
				time.Sleep(5 * time.Millisecond) // the TV reading it
				resp.Release()
			}()
		}
		wg.Wait()
		if fails.Load() != 0 {
			t.Fatalf("%d clients: %d refused", n, fails.Load())
		}
	}
	close(stop)
	<-sampled
	grow := int64(peak.Load()) - int64(base)
	t.Logf("live heap growth peak %.1f MiB (budget %.1f MiB)", float64(grow)/(1<<20), float64(DefaultImageBudget)/(1<<20))
	// Garbage not yet swept adds up to another budget's worth (GOGC=100); the bound is
	// MemoryMax=128M less 32 MiB for the runtime and the rest of the process.
	if !raceBuild && grow > 96<<20 {
		t.Fatalf("live heap grew %d bytes, budget %d", grow, DefaultImageBudget)
	}
}
