package token

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAllowanceRefundOfMinusOneChangesNothing(t *testing.T) {
	a := NewAllowance()
	a.Take(100)
	a.Refund(-1)
	if a.Left() != AllowanceCap-100 {
		t.Fatalf("Left = %d", a.Left())
	}
}

func TestAllowanceLeftIsSafeAgainstConcurrentWriters(t *testing.T) {
	a := NewAllowance()
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 2000; j++ {
				a.Refund(a.Take(8))
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 2000; j++ {
				_ = a.Left()
			}
		}()
	}
	wg.Wait()
}

// fixedReader returns the same bytes forever.
type fixedReader []byte

func (f fixedReader) Read(p []byte) (int, error) { return copy(p, bytes.Repeat(f, 24)), nil }

func TestTokensUseTheURLSafeAlphabetNotStandardBase64(t *testing.T) {
	c := newClock()
	tb, _ := New(Config{Wall: c.Wall, Mono: c.Mono, Rand: fixedReader{0xfb, 0xff, 0xbe}})
	e := hold(t, tb, c, movie, mp4)
	if strings.ContainsAny(e.Token(), "+/=") || !strings.Contains(e.Token(), "-") || !strings.Contains(e.Token(), "_") {
		t.Fatalf("token %q is not unpadded URL-safe base64", e.Token())
	}
	if want := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0xfb, 0xff, 0xbe}, 8)); e.Token() != want {
		t.Fatalf("token %q want %q", e.Token(), want)
	}
}

func TestEveryRedactionPathOfEntryAndSourceIsCalledDirectly(t *testing.T) {
	_, e := issued(t)
	src := Source{URL: mp4, Expires: time.Unix(1, 0), HLS: hlsSecret}
	leak := func(s string) bool {
		for _, p := range []string{e.Token(), mp4, "SECRETQUERY", "googlevideo", hlsSecret} {
			if strings.Contains(s, p) {
				return true
			}
		}
		return false
	}
	text1, _ := e.MarshalText()
	text2, _ := src.MarshalText()
	js1, _ := e.MarshalJSON()
	js2, _ := src.MarshalJSON()
	var sb, eb bytes.Buffer
	slog.New(slog.NewTextHandler(&sb, nil)).Info("m", "src", src)
	slog.New(slog.NewTextHandler(&eb, nil)).Info("m", "e", e)
	j3, _ := json.Marshal(src)
	for name, out := range map[string]string{
		"E.String": e.String(), "E.GoString": e.GoString(), "E.MarshalText": string(text1), "E.MarshalJSON": string(js1),
		"S.String": src.String(), "S.GoString": src.GoString(), "S.MarshalText": string(text2), "S.MarshalJSON": string(js2),
		"S.LogValue": src.LogValue().String(), "E.LogValue": e.LogValue().String(), "slog S": sb.String(), "slog E": eb.String(),
		"json S": string(j3), "Sprintf E": fmt.Sprintf("%v", e), "Sprintf S": fmt.Sprintf("%v", src),
	} {
		if leak(out) {
			t.Errorf("%s leaked: %s", name, out)
		}
		if !strings.Contains(out, "redacted") {
			t.Errorf("%s = %q, want the redaction marker", name, out)
		}
	}
}

func TestSentinelErrorsAreDistinct(t *testing.T) {
	if ErrEntropy == ErrClosed || ErrEntropy.Error() == ErrClosed.Error() {
		t.Fatal("ErrEntropy and ErrClosed must be distinct")
	}
	if ErrEntropy.Error() != "token: entropy source failed" || ErrClosed.Error() != "token: table closed" {
		t.Fatalf("messages %q %q", ErrEntropy, ErrClosed)
	}
}

func TestRevokeOfALiveTokenReportsTrueOnlyOnce(t *testing.T) {
	c := newClock()
	tb := newTable(t, c)
	e := hold(t, tb, c, movie, mp4)
	if !tb.Revoke(e.Token()) || tb.Revoke(e.Token()) {
		t.Fatal("Revoke result sequence must be true then false")
	}
}
