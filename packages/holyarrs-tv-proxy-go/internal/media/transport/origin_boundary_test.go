package transport

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"
)

// Boundary tests added for mutants that survived the first mutation run (see
// .swarm/evidence/T6o/mutation-log.txt). Each pins an exact edge of an accepted alphabet or limit.

func label(n int, c byte) string { return strings.Repeat(string(c), n) }

func TestHLSOriginHostLimitsAreExact(t *testing.T) {
	host253 := label(63, 'a') + "." + label(63, 'b') + "." + label(63, 'c') + "." + label(61, 'd') // 253 bytes
	host254 := label(63, 'a') + "." + label(63, 'b') + "." + label(63, 'c') + "." + label(62, 'd') // 254 bytes
	accept := []string{"http://" + host253 + "/", "http://" + label(63, 'x') + ".test/", "http://AZaz09-_.test/", "http://origin.test:65535/"}
	refuse := []string{"http://" + host254 + "/", "http://" + label(64, 'x') + ".test/", "http://origin.test:65536/"}
	for _, b := range accept {
		if _, err := NewHLSOrigin(HLSOriginConfig{BaseURL: b, Key: fixedKey("k"), Dial: (&oDial{}).dial}); err != nil {
			t.Errorf("accept %d-byte %q: %v", len(b), b[:20], err)
		}
	}
	for _, b := range refuse {
		if _, err := NewHLSOrigin(HLSOriginConfig{BaseURL: b, Key: fixedKey("k"), Dial: (&oDial{}).dial}); !errors.Is(err, ErrDestination) {
			t.Errorf("refuse %d-byte %q: %v", len(b), b[:20], err)
		}
	}
}

func TestHLSOriginPathAlphabetAndLengthEdgesAreAccepted(t *testing.T) {
	m := &memOrigin{answer: "HTTP/1.1 204 No Content\r\n\r\n"}
	base2048 := "/" + label(2047, 'b')
	if _, err := NewHLSOrigin(HLSOriginConfig{BaseURL: "http://o.test" + base2048, Key: fixedKey("k"), Dial: m.dial}); err != nil {
		t.Errorf("2048-byte base path: %v", err)
	}
	o, err := NewHLSOrigin(HLSOriginConfig{BaseURL: "http://o.test", Key: fixedKey("!" + label(254, 'k') + "~"), Dial: m.dial})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/AZaz09._~-", "/" + label(2047, 'p')} {
		resp, err := o.Open(context.Background(), p, "")
		if err != nil {
			t.Errorf("path %q (len %d): %v", p[:min(len(p), 16)], len(p), err)
			continue
		}
		resp.Body.Close()
	}
	m.wg.Wait()
	if len(m.reqs) != 2 || !strings.Contains(m.reqs[0], "X-Api-Key: !"+label(254, 'k')+"~\r\n") {
		t.Fatalf("256-byte key with '!' and '~' not sent: %d requests", len(m.reqs))
	}
}

func TestHLSOriginMarshalTextIsTheMarker(t *testing.T) {
	o, _ := mustOrigin(t, "http://sentinel.test", nil)
	b, err := o.MarshalText()
	if err != nil || string(b) != "[redacted]" {
		t.Fatalf("MarshalText %q %v", b, err)
	}
	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, nil)).Info("x", "o", o)
	if !strings.Contains(buf.String(), "o=[redacted]") {
		t.Fatalf("slog text: %s", buf.String())
	}
}

func TestHLSOriginDialSeesTheSetupDeadline(t *testing.T) {
	o, d := fastOrigin(t, "http://origin.test", nil, 200*time.Millisecond)
	var dl time.Time
	var had bool
	d.hook = func(ctx context.Context) (net.Conn, error) {
		dl, had = ctx.Deadline()
		return nil, errors.New("stop")
	}
	start := time.Now()
	o.Open(context.Background(), oPath, "")
	if !had || dl.Sub(start) > 250*time.Millisecond || dl.Before(start) {
		t.Fatalf("dial context deadline %v (set %v), want about start+200ms", dl.Sub(start), had)
	}
}

func TestHLSOriginAPassedCallerDeadlineIsCancelledNotTimeout(t *testing.T) {
	parent := pastDeadline{context.Background()}
	setup, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	err := originFailure(setup, parent, ErrDial)
	if !errors.Is(err, ErrCanceled) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v", err)
	}
	if err := originFailure(setup, context.Background(), ErrDial); !errors.Is(err, ErrDial) {
		t.Fatalf("live caller: %v", err)
	}
}

func TestHLSOriginAFailedRequestWriteIsARequestError(t *testing.T) {
	o, d := mustOrigin(t, "http://origin.test", nil)
	d.hook = func(context.Context) (net.Conn, error) {
		a, b := net.Pipe()
		b.Close()
		return a, nil
	}
	resp, err := o.Open(context.Background(), oPath, "")
	if resp != nil || !errors.Is(err, ErrRequest) || err.Error() != "request" {
		t.Fatalf("%v %v", resp, err)
	}
}
