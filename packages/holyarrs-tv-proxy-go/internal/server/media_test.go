package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/media/stream"
	"holyarrs-tv-proxy-go/internal/media/transport"
)

// Slice 6: the MP4 write — Known, CloseDelimited and Capped framing, abort after a partial
// stream, status 0 before the head, refusals before the head (G4–G6).

// mp4Token resolves a v1 preview and returns its media token.
func (r *rig) mp4Token() string {
	r.t.Helper()
	r.up.set(trailerPath, answer{status: 200, body: mp4Trailer(r.t)})
	got := r.get("/tv/v1/preview/movie:603")
	var v previewV1
	if got.status != 200 || json.Unmarshal(got.body, &v) != nil {
		r.t.Fatalf("preview %d %q", got.status, got.body)
	}
	return strings.TrimPrefix(v.Preview.URL, "/tv/v1/media/")
}

func payload(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte('a' + i%26)
	}
	return string(b)
}

func (r *rig) serveMP4(fn func(rng string) (*transport.Response, error)) {
	r.mp4.mu.Lock()
	r.mp4.respond = func(_ context.Context, _, rng string) (*transport.Response, error) { return fn(rng) }
	r.mp4.mu.Unlock()
}

const knownNames = "Content-Type Content-Length Accept-Ranges Cache-Control X-Content-Type-Options"

// G4: a Known full copy leaves the connection reusable.
func TestMP4Known(t *testing.T) {
	r := newRig(t)
	tok := r.mp4Token()
	var b *body
	data := payload(100000)
	r.serveMP4(func(string) (*transport.Response, error) {
		b = newBody([]byte(data))
		return mediaResponse(200, map[string]string{"Content-Type": "video/mp4", "Content-Length": strconv.Itoa(len(data)),
			"Accept-Ranges": "bytes"}, b), nil
	})
	c := r.dial()
	br := bufio.NewReader(c)
	io.WriteString(c, r.request("GET", "/tv/v1/media/"+tok, "Origin: null"))
	got := readResp(t, br, "GET")
	if got.status != 200 || string(got.body) != data || got.header.Get("Content-Type") != "video/mp4" ||
		got.header.Get("Cache-Control") != "no-store" || got.header.Get("Accept-Ranges") != "bytes" {
		t.Fatalf("media %d %q len %d", got.status, got.head, len(got.body))
	}
	wantNames(t, "known", got, knownNames)
	io.WriteString(c, r.request("GET", "/healthz"))
	if again := readResp(t, br, "GET"); again.status != 200 {
		t.Fatalf("connection not reusable: %d", again.status)
	}
	waitClosed(t, b)
	if !r.log.has("INFO media: 200") {
		t.Fatalf("logs %q", r.log.all())
	}
}

func waitClosed(t *testing.T, b *body) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !b.isClosed() {
		if time.Now().After(deadline) {
			t.Fatal("upstream body not closed")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestMP4Range(t *testing.T) {
	r := newRig(t)
	tok := r.mp4Token()
	r.serveMP4(func(rng string) (*transport.Response, error) {
		return mediaResponse(206, map[string]string{"Content-Type": "video/mp4", "Content-Length": "10",
			"Content-Range": "bytes 0-9/100"}, newBody([]byte("0123456789"))), nil
	})
	got := r.get("/tv/v1/media/"+tok, "Range: bytes=0-9")
	if got.status != 206 || string(got.body) != "0123456789" || got.header.Get("Content-Range") != "bytes 0-9/100" {
		t.Fatalf("range %d %q %q", got.status, got.head, got.body)
	}
	wantNames(t, "range", got, "Content-Type Content-Length Content-Range Cache-Control X-Content-Type-Options")
	calls := r.mp4.list()
	if len(calls) != 1 || calls[0][1] != "bytes=0-9" || calls[0][0] != videoURL {
		t.Fatalf("opened %q", calls)
	}
	// Refused before any open: a bad range, two ranges.
	wantError(t, r.get("/tv/v1/media/"+tok, "Range: bytes=9-0"), 416, general)
	wantError(t, r.get("/tv/v1/media/"+tok, "Range: bytes=0-1", "Range: bytes=2-3"), 416, general)
	if len(r.mp4.list()) != 1 {
		t.Fatal("a refused range reached the opener")
	}
}

// G4: CloseDelimited has no Content-Length and no Transfer-Encoding on the wire, says
// Connection: close, and EOF follows the body. A tiny body too.
func TestMP4CloseDelimited(t *testing.T) {
	r := newRig(t)
	tok := r.mp4Token()
	for _, n := range []int{10, 70000} {
		data := payload(n)
		r.serveMP4(func(string) (*transport.Response, error) {
			return mediaResponse(200, map[string]string{"Content-Type": "video/mp4"}, newBody([]byte(data))), nil
		})
		all := string(r.rawAll(r.request("GET", "/tv/v1/media/"+tok)))
		head, rest, ok := strings.Cut(all, "\r\n\r\n")
		if !ok || rest != data {
			t.Fatalf("%d: head %q body len %d", n, head, len(rest))
		}
		lower := strings.ToLower(head)
		if strings.Contains(lower, "content-length") || strings.Contains(lower, "transfer-encoding") ||
			!strings.Contains(head, "\r\nConnection: close") || strings.Contains(lower, "date:") {
			t.Fatalf("%d: head %q", n, head)
		}
		names := headerNames(head)
		if strings.Join(sortedCopy(names), " ") != "Cache-Control Connection Content-Type X-Content-Type-Options" {
			t.Fatalf("%d: names %q", n, names)
		}
	}
}

// G4: an unannounced length stops at exactly the cap.
func TestMP4Capped(t *testing.T) {
	r := newRig(t)
	tok := r.mp4Token()
	var b *body
	r.serveMP4(func(string) (*transport.Response, error) {
		b = newBody(make([]byte, stream.ResponseCap+5000))
		return mediaResponse(200, map[string]string{"Content-Type": "video/mp4"}, b), nil
	})
	c := r.dial()
	io.WriteString(c, r.request("GET", "/tv/v1/media/"+tok))
	br := bufio.NewReader(c)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}
	n, _ := io.Copy(io.Discard, br)
	if n != stream.ResponseCap {
		t.Fatalf("copied %d, want exactly %d", n, stream.ResponseCap)
	}
	waitClosed(t, b)
}

// G5: upstream fails after N bytes: the TV reads N < Content-Length bytes then EOF, never a
// chunk terminator, and the ErrorLog stays empty.
func TestMP4Abort(t *testing.T) {
	r := newRig(t)
	tok := r.mp4Token()
	var b *body
	r.serveMP4(func(string) (*transport.Response, error) {
		b = newBody([]byte(payload(stream.Chunk + 400)))
		b.failErr = transport.ErrRead
		return mediaResponse(200, map[string]string{"Content-Type": "video/mp4", "Content-Length": "200000"}, b), nil
	})
	c := r.dial()
	io.WriteString(c, r.request("GET", "/tv/v1/media/"+tok)+r.request("GET", "/healthz"))
	all, _ := io.ReadAll(c)
	head, rest, _ := strings.Cut(string(all), "\r\n\r\n")
	if !strings.Contains(head, "Content-Length: 200000") || len(rest) < stream.Chunk || len(rest) >= 200000 ||
		!strings.HasPrefix(payload(stream.Chunk+400), rest) {
		t.Fatalf("head %q, %d body bytes", head, len(rest))
	}
	if strings.Contains(rest, "0\r\n\r\n") || strings.Count(string(all), "HTTP/1.1") != 1 {
		t.Fatal("chunk terminator or a reused connection after an abort")
	}
	waitClosed(t, b)
	waitLog(t, r, "INFO media stream ended: upstream")
	for _, l := range r.log.all() {
		if strings.Contains(l, "connection error") || strings.HasPrefix(l, "ERROR") {
			t.Fatalf("unexpected log %q", l)
		}
	}
}

func waitLog(t *testing.T, r *rig, line string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !r.log.has(line) {
		if time.Now().After(deadline) {
			t.Fatalf("no log %q in %q", line, r.log.all())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// G6: the TV leaving before the head gives zero bytes, never an empty 200.
func TestMP4StatusZero(t *testing.T) {
	r := newRig(t)
	tok := r.mp4Token()
	opened := make(chan struct{}, 1)
	r.serveMP4(func(string) (*transport.Response, error) {
		opened <- struct{}{}
		time.Sleep(300 * time.Millisecond) // the open outlives the TV
		return mediaResponse(200, map[string]string{"Content-Type": "video/mp4", "Content-Length": "3"}, newBody([]byte("abc"))), nil
	})
	c := r.dial()
	io.WriteString(c, r.request("GET", "/tv/v1/media/"+tok))
	<-opened
	c.(*net.TCPConn).CloseWrite()
	all, _ := io.ReadAll(c)
	if len(all) != 0 {
		t.Fatalf("wire got %q", all)
	}
	waitLog(t, r, "INFO media: client left")
}

func TestMP4Refusals(t *testing.T) {
	r := newRig(t)
	wantError(t, r.get("/tv/v1/media/"+strings.Repeat("a", 32)), 404, general)
	tok := r.mp4Token()
	r.serveMP4(func(string) (*transport.Response, error) { return nil, transport.ErrDial })
	got := r.get("/tv/v1/media/" + tok)
	wantError(t, got, 502, general)
	if got.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("502 without no-store: %v", got.header)
	}
	waitLog(t, r, "WARNING upstream media: dial")
	// A redirect is refused by the stream check: 502.
	r.serveMP4(func(string) (*transport.Response, error) {
		return mediaResponse(302, map[string]string{"Location": "https://x/"}, newBody(nil)), nil
	})
	wantError(t, r.get("/tv/v1/media/"+tok), 502, general)
	// Every stream slot taken: 429.
	release := make(chan struct{})
	defer close(release)
	r.serveMP4(func(string) (*transport.Response, error) {
		b := newBody(nil)
		b.block = make(chan struct{})
		go func() { <-release; b.Close() }()
		return mediaResponse(200, map[string]string{"Content-Type": "video/mp4", "Content-Length": "10"}, b), nil
	})
	for i := 0; i < stream.Streams; i++ {
		c := r.dial()
		io.WriteString(c, r.request("GET", "/tv/v1/media/"+tok))
		readHead(t, bufio.NewReader(c))
	}
	wantError(t, r.get("/tv/v1/media/"+tok), 429, general)
}

func readHead(t *testing.T, br *bufio.Reader) string {
	t.Helper()
	var s strings.Builder
	for {
		line, err := br.ReadString('\n')
		s.WriteString(line)
		if err != nil {
			t.Fatalf("head: %v %q", err, s.String())
		}
		if line == "\r\n" {
			return s.String()
		}
	}
}
