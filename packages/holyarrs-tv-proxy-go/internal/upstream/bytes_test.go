package upstream

// The exact bytes of a HolyArrs request. The expected text was recorded from the client as it was
// before Credential existed (f234808), so it proves the second credential changed nothing here.

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// rawServer answers each connection with reply and hands on the request exactly as received.
func rawServer(t *testing.T, reply string) (addr string, got <-chan string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	ch := make(chan string, 8)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			var raw bytes.Buffer
			req, err := http.ReadRequest(bufio.NewReader(io.TeeReader(conn, &raw)))
			if err == nil {
				_, _ = io.Copy(io.Discard, req.Body)
			}
			ch <- raw.String()
			_, _ = io.WriteString(conn, reply)
			conn.Close()
		}
	}()
	return l.Addr().String(), ch
}

func rawReply(contentType, body string) string {
	return "HTTP/1.1 200 OK\r\nContent-Type: " + contentType + "\r\nContent-Length: " + itoaTest(len(body)) +
		"\r\nConnection: close\r\n\r\n" + body
}

func itoaTest(n int) string { return string(rune('0' + n)) } // bodies here are under ten bytes

func oneRaw(t *testing.T, got <-chan string) string {
	t.Helper()
	select {
	case s := <-got:
		return s
	case <-time.After(5 * time.Second):
		t.Fatal("no request arrived")
		return ""
	}
}

func TestHolyArrsRequestBytesAreUnchanged(t *testing.T) {
	const tail = "\r\nConnection: close\r\n\r\n"
	for _, tc := range []struct {
		name, reply, want string
		call              func(*Client) error
	}{
		{"json", rawReply("application/json", "{}"),
			"GET /pre/api/v1/x?a=%20b HTTP/1.1\r\nHost: ADDR\r\nUser-Agent: holyarrs-tv-proxy/1\r\n" +
				"Accept: application/json\r\nX-Api-Key: " + cupKey + tail,
			func(c *Client) error { _, err := c.JSON(cupCtx(), "/api/v1/x?a=%20b"); return err }},
		{"image", rawReply("image/png", "p"),
			"GET /pre/art.png HTTP/1.1\r\nHost: ADDR\r\nUser-Agent: holyarrs-tv-proxy/1\r\n" +
				"Accept: image/jpeg, image/png, image/webp\r\nX-Api-Key: " + cupKey + tail,
			func(c *Client) error { r, err := c.Image(cupCtx(), "/art.png"); r.Release(); return err }},
		{"send", rawReply("application/json", "{}"),
			"POST /pre/api/v1/w HTTP/1.1\r\nHost: ADDR\r\nUser-Agent: holyarrs-tv-proxy/1\r\nContent-Length: 7\r\n" +
				"Accept: application/json\r\nContent-Type: application/json\r\nX-Api-Key: " + cupKey2 + tail + `{"a":1}`,
			func(c *Client) error {
				_, err := c.Send(cupCtx(), sendKey(), SendRequest{Method: "POST", Path: "/api/v1/w", Body: []byte(`{"a":1}`)})
				return err
			}},
	} {
		addr, got := rawServer(t, tc.reply)
		c := cupClient(t, "http://"+addr+"/pre", nil, nil)
		if err := tc.call(c); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if raw, want := oneRaw(t, got), strings.Replace(tc.want, "ADDR", addr, 1); raw != want {
			t.Errorf("%s request changed:\n got %q\nwant %q", tc.name, raw, want)
		}
		c.Close()
	}
}
