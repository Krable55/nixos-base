package upstream

// G1-01: a panic while an admitted image body is being read is contained as an outage, and
// gives its image-budget reservation back: it must not shrink the budget for good.

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"time"
)

type panicBody struct{}

func (panicBody) Read([]byte) (int, error) { panic("body read") }
func (panicBody) Close() error             { return nil }

type closePanicBody struct{ io.Reader }

func (closePanicBody) Close() error { panic("body close") }

func TestPanicDuringImageBodyReadReleasesBudget(t *testing.T) {
	for _, length := range []int64{1000, -1} {
		r := cupImage(0, length)
		r.bodyOverride = func() io.ReadCloser { return panicBody{} }
		c := cupBudgetClient(t, &cupTransport{reply: cupFixed(r)}, ImageCap+1, time.Second)
		resp, err := c.Image(cupCtx(), "/a.jpg")
		var e *Error
		if resp != nil || !errors.As(err, &e) || e.Kind != KindUnavailable {
			t.Fatalf("length %d: resp=%v err=%v, want contained KindUnavailable", length, resp, err)
		}
		if got := c.imageBudget.inUse(); got != 0 {
			t.Fatalf("length %d: %d budget bytes still held after a contained panic", length, got)
		}
	}
}

func TestPanicDuringImageBodyCloseReleasesBudget(t *testing.T) {
	for _, length := range []int64{1000, -1} {
		r := cupImage(0, length)
		r.bodyOverride = func() io.ReadCloser {
			return closePanicBody{Reader: bytes.NewReader(make([]byte, 1000))}
		}
		c := cupBudgetClient(t, &cupTransport{reply: cupFixed(r)}, ImageCap+1, time.Second)
		resp, err := c.Image(cupCtx(), "/a.jpg")
		var e *Error
		if resp != nil || !errors.As(err, &e) || e.Kind != KindUnavailable {
			t.Fatalf("length %d: resp=%v err=%v, want contained KindUnavailable", length, resp, err)
		}
		if got := c.imageBudget.inUse(); got != 0 {
			t.Fatalf("length %d: %d budget bytes still held after a contained close panic", length, got)
		}
	}
}
