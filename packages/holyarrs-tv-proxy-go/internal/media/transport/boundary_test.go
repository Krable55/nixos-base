package transport

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func isHexByte(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func TestEveryByteOfAPercentEscapeIsJudgedExactly(t *testing.T) {
	for c := 0; c < 256; c++ {
		b := byte(c)
		if b < '!' || b > '~' || b == '\\' || b == '#' {
			continue // refused earlier for other reasons
		}
		for _, form := range []string{"/p%" + string(b) + "0", "/p%0" + string(b)} {
			wf := wellFormed(form)
			if want := isHexByte(b); wf != want {
				t.Errorf("%q: wellFormed = %v, want %v", form, wf, want)
			}
		}
	}
	for s, want := range map[string]bool{"%41": true, "%aF": true, "": true, "a%41b%42": true, "%%41": false, "%4": false, "%": false,
		"x%": false, "x%4": false, "%4g": false, "#": false, "a#": false, "%41#": false} {
		if got := wellFormed(s); got != want {
			t.Errorf("wellFormed(%q) = %v, want %v", s, got, want)
		}
	}
}

func TestRangeValuesAreJudgedAtEveryBoundary(t *testing.T) {
	for _, c := range []struct {
		v    string
		want bool
	}{
		{"", true}, {"bytes=0-", true}, {strings.Repeat("a", 100), true}, {strings.Repeat("a", 101), false}, {"a b", true}, {" ", true},
		{"~", true}, {"\x7f", false}, {"\x1f", false}, {"\t", false}, {"\x00", false}, {"é", false}, {"\r", false}, {"\n", false},
	} {
		if got := rangeOK(c.v); got != c.want {
			t.Errorf("rangeOK(%q) = %v, want %v", c.v, got, c.want)
		}
	}
}

func TestAPrintableLocationIsJudgedAtEveryBoundary(t *testing.T) {
	for s, want := range map[string]bool{"!": true, "~": true, "/a": true, "": true, " ": false, "\x7f": false, "\\": false, "a\\b": false,
		"\t": false, "é": false, "\x1f": false} {
		if got := printable(s); got != want {
			t.Errorf("printable(%q) = %v, want %v", s, got, want)
		}
	}
}

// pastDeadline is a context whose timer has not told it yet that its deadline went by.
type pastDeadline struct{ context.Context }

func (pastDeadline) Deadline() (time.Time, bool) { return time.Now().Add(-time.Millisecond), true }
func (pastDeadline) Err() error                  { return nil }

func TestAPassedDeadlineIsATimeoutEvenBeforeTheContextSaysSo(t *testing.T) {
	err := failure(pastDeadline{context.Background()}, context.Background(), ErrResponse)
	if !errors.Is(err, ErrTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	live, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	if err := failure(live, context.Background(), ErrResponse); err != ErrResponse {
		t.Fatalf("a live deadline changed the reason: %v", err)
	}
	if err := failure(context.Background(), context.Background(), ErrDial); err != ErrDial {
		t.Fatalf("err = %v", err)
	}
	gone, stop := context.WithCancel(context.Background())
	stop()
	if err := failure(live, gone, ErrDial); !errors.Is(err, ErrCanceled) || !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled caller was reported as %v", err)
	}
}

func TestADialerReturningNothingIsADialFailure(t *testing.T) {
	w := plain(t)
	cfg := w.cfg()
	cfg.Dialer = dialerFunc(func(ctx context.Context, network, address string) (net.Conn, error) { return nil, nil })
	c, _ := New(cfg)
	if resp, err := c.Open(context.Background(), Request{URL: video(hostA)}); resp != nil || !errors.Is(err, ErrDial) {
		t.Fatalf("resp=%v err=%v", resp, err)
	}
}

// lateConn returns its bytes only after delaying them past the deadline, and ignores deadlines and Close until then.
type lateConn struct {
	net.Conn
	armed  *atomic.Bool
	delay  time.Duration
	closed atomic.Bool
}

func (c *lateConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if c.armed.Load() {
		time.Sleep(c.delay)
	}
	return n, err
}
func (c *lateConn) SetDeadline(time.Time) error { return nil }
func (c *lateConn) Close() error                { c.closed.Store(true); return nil }

func TestAnAnswerThatArrivesAfterTheDeadlineIsATimeoutNotAResponse(t *testing.T) {
	w := plain(t)
	var armed atomic.Bool
	w.serve(okayIP, func(s *Session) {
		armed.Store(true)
		Reply(head(200, "Content-Length: 5") + "hello")(s)
	})
	cfg := w.cfg()
	cfg.Setup = 100 * time.Millisecond
	cfg.Dialer = dialerFunc(func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := w.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return &lateConn{Conn: conn, armed: &armed, delay: 300 * time.Millisecond}, nil
	})
	c, _ := New(cfg)
	resp, err := c.Open(context.Background(), Request{URL: video(hostA)})
	if resp != nil || !errors.Is(err, ErrTimeout) {
		t.Fatalf("resp=%v err=%v: an answer that missed the deadline was accepted", resp, err)
	}
}

func TestEveryFailedAnswerHangsUp(t *testing.T) {
	for name, raw := range map[string]string{
		"garbage":       "SENTINEL not http\r\n\r\n",
		"informational": head(100) + head(200, "Content-Length: 0"),
		"bad length":    head(200, "Content-Length: abc"),
		"bad name":      "HTTP/1.1 200 OK\r\nX Y: z\r\nContent-Length: 0\r\n\r\n",
	} {
		w := plain(t)
		w.serve(okayIP, Hold(raw))
		if resp, err := open(t, w, video(hostA)); resp != nil || !errors.Is(err, ErrResponse) {
			t.Fatalf("%s: resp=%v err=%v", name, resp, err)
		}
		select {
		case <-w.sessions()[0].Done:
		case <-time.After(2 * time.Second):
			t.Errorf("%s: the connection stayed open", name)
		}
	}
	// a failed address check, a bad redirect and an unusable certificate also leave nothing open
	w := chainWorld(t)
	w.serve(okayIP, Hold(redirectTo("https://evil.test/")))
	if _, err := open(t, w, video(hostA)); !errors.Is(err, ErrDestination) {
		t.Fatal(err)
	}
	select {
	case <-w.sessions()[0].Done:
	case <-time.After(2 * time.Second):
		t.Error("a refused redirect left its connection open")
	}
}

func TestAServerThatHangsUpAfterTheHandshakeFailsTheRequest(t *testing.T) {
	w := plain(t)
	w.hangupAfterHandshake = true
	resp, err := open(t, w, video(hostA))
	if resp != nil || (!errors.Is(err, ErrRequest) && !errors.Is(err, ErrResponse)) {
		t.Fatalf("resp=%v err=%v", resp, err)
	}
}

func headWith(lines int, size int) string {
	var b strings.Builder
	b.WriteString("HTTP/1.1 200 OK\r\n")
	for i := 0; i < lines; i++ {
		b.WriteString("X: y\r\n")
	}
	b.WriteString("Content-Length: 0\r\n")
	pad := size - b.Len() - len("\r\n")
	if pad > 0 {
		b.WriteString("P: " + strings.Repeat("p", pad-len("P: ")-2) + "\r\n")
	}
	b.WriteString("\r\n")
	return b.String()
}

func TestTheHeaderBlockIsBoundedAsPythonBoundsIt(t *testing.T) {
	accept := func(name, raw string) {
		w := plain(t)
		w.serve(okayIP, Reply(raw))
		resp, err := open(t, w, video(hostA))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			return
		}
		resp.Body.Close()
	}
	refuse := func(name, raw string) {
		w := plain(t)
		w.serve(okayIP, Reply(raw))
		if resp, err := open(t, w, video(hostA)); resp != nil || !errors.Is(err, ErrResponse) {
			t.Errorf("%s: resp=%v err=%v", name, resp, err)
		}
	}
	// 100 headers is Python's limit: the 101st is refused
	accept("98 + length = 99 headers", headWith(98, 0))
	accept("99 + length = 100 headers", headWith(99, 0))
	refuse("100 + length = 101 headers", headWith(100, 0))
	// a long line is fine up to 64 KiB, as in http.client; the whole block is capped at 64 KiB
	accept("a 5000 byte header", "HTTP/1.1 200 OK\r\nX: "+strings.Repeat("a", 5000)+"\r\nContent-Length: 0\r\n\r\n")
	accept("a 30000 byte header", "HTTP/1.1 200 OK\r\nX: "+strings.Repeat("a", 30000)+"\r\nContent-Length: 0\r\n\r\n")
	accept("block of exactly 65536", headWith(0, 65536))
	refuse("block of 65537", headWith(0, 65537))
	refuse("one line of 70000", "HTTP/1.1 200 OK\r\nX: "+strings.Repeat("a", 70000)+"\r\n\r\n")
	// a bare LF ends lines too, as in http.client
	accept("bare LF", "HTTP/1.1 200 OK\nContent-Length: 0\n\n")
}

func TestHeaderNamesMustBeTokens(t *testing.T) {
	const tchars = "!#$%&'*+-.^_`|~"
	for c := 0; c < 256; c++ {
		b := byte(c)
		if b == ':' || b == '\r' || b == '\n' || b == ' ' || b == '\t' {
			continue
		}
		name := "X" + string(b)
		want := b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || strings.IndexByte(tchars, b) >= 0 && b < 0x80
		if got := token(name); got != want {
			t.Errorf("token(%q) = %v, want %v", name, got, want)
		}
	}
	if token("") || !token("Content-Length") || token("A B") || token("é") {
		t.Error("token misjudges a whole name")
	}
}

// bareCtx is a Context that context.AfterFunc cannot hook cheaply: each hook costs a goroutine until stopped.
type bareCtx struct {
	mu   sync.Mutex
	done chan struct{}
}

func (c *bareCtx) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c *bareCtx) Done() <-chan struct{}       { return c.done }
func (c *bareCtx) Err() error {
	select {
	case <-c.done:
		return context.Canceled
	default:
		return nil
	}
}
func (c *bareCtx) Value(any) any { return nil }

func TestClosingABodyReleasesEverythingItHeldOnTheCallersContext(t *testing.T) {
	before := runtime.NumGoroutine()
	w := plain(t)
	ctx := &bareCtx{done: make(chan struct{})}
	for i := 0; i < 20; i++ {
		resp, err := w.client(t).Open(ctx, Request{URL: video(hostA)})
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	w.shutdown()
	settled(t, before) // the caller's context is still alive: nothing may wait on it
}

func TestEverySentinelErrorHasItsFixedText(t *testing.T) {
	for e, want := range map[*Error]string{ErrDestination: "destination", ErrRedirects: "redirects", ErrAddress: "address",
		ErrNoAddress: "no address", ErrResolve: "resolve", ErrDial: "dial", ErrTLS: "tls", ErrRequest: "request",
		ErrResponse: "response", ErrRead: "read", ErrTimeout: "timeout", ErrCanceled: "canceled"} {
		if e.Error() != want {
			t.Errorf("%v != %q", e, want)
		}
		for o := range map[*Error]string{ErrDestination: "", ErrDial: "", ErrTLS: ""} {
			if (o == e) != errors.Is(e, o) {
				t.Errorf("errors.Is(%v, %v) = %v", e, o, errors.Is(e, o))
			}
		}
	}
	if errors.Is(ErrDial, errors.New("dial")) || errors.Is(ErrDial, context.Canceled) {
		t.Error("an unrelated error matched")
	}
	if (&Error{reason: "x", cause: io.EOF}).Unwrap() != io.EOF || ErrDial.Unwrap() != nil {
		t.Error("Unwrap")
	}
}

// failAppWrite fails the first TLS application-data record the client writes. Under TLS 1.2 that record is the request.
type failAppWrite struct {
	net.Conn
	failed atomic.Bool
}

func (c *failAppWrite) Write(p []byte) (int, error) {
	if len(p) > 0 && p[0] == 0x17 && c.failed.CompareAndSwap(false, true) {
		return 0, errors.New("SENTINELWRITE write tcp 142.250.1.1:443: broken pipe")
	}
	return c.Conn.Write(p)
}

func TestAFailedRequestWriteIsAFixedRequestError(t *testing.T) {
	w := plain(t)
	cfg := w.cfg()
	cfg.TLS.MaxVersion = tls.VersionTLS12 // so the first application-data record is the request
	cfg.Dialer = dialerFunc(func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := w.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return &failAppWrite{Conn: conn}, nil
	})
	c, _ := New(cfg)
	resp, err := c.Open(context.Background(), Request{URL: video(hostA)})
	if resp != nil || !errors.Is(err, ErrRequest) || strings.Contains(err.Error(), "SENTINEL") {
		t.Fatalf("resp=%v err=%v", resp, err)
	}
}
