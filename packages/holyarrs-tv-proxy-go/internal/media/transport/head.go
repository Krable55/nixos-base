package transport

import (
	"bufio"
	"bytes"
	"io"
	"net/http"
	"net/textproto"
	"strings"
)

const (
	// maxHead bounds the status line plus headers. Python's http.client caps a
	// line at 64 KiB and 100 headers; the whole block here is 64 KiB.
	maxHead    = 64 << 10
	maxHeaders = 100
)

// readHead reads up to and including the blank line that ends a header
// block, without reading any body byte past what br already buffered.
func readHead(br *bufio.Reader) ([]byte, error) {
	var head []byte
	lines := 0
	for {
		line, err := br.ReadSlice('\n')
		if err != nil {
			return nil, ErrResponse
		}
		if head = append(head, line...); len(head) > maxHead {
			return nil, ErrResponse
		}
		if len(line) == 2 && line[0] == '\r' || len(line) == 1 {
			return head, nil
		}
		if lines++; lines > maxHeaders+1 {
			return nil, ErrResponse
		}
	}
}

// parsed is a response head decoded twice: once leniently by net/http for the
// framing it enforces, once by textproto to keep every header as sent.
type parsed struct {
	status        int
	header        http.Header
	contentLength int64
	chunked       bool
	body          io.Reader
}

func parseHead(head []byte, br *bufio.Reader) (*parsed, error) {
	tp := textproto.NewReader(bufio.NewReader(bytes.NewReader(head)))
	if _, err := tp.ReadLine(); err != nil {
		return nil, ErrResponse
	}
	header, err := tp.ReadMIMEHeader()
	if err != nil {
		return nil, ErrResponse
	}
	for name := range header {
		if !token(name) {
			return nil, ErrResponse
		}
	}
	resp, err := http.ReadResponse(bufio.NewReader(io.MultiReader(bytes.NewReader(head), br)), &http.Request{Method: http.MethodGet})
	if err != nil || resp.StatusCode < 200 {
		return nil, ErrResponse
	}
	return &parsed{status: resp.StatusCode, header: http.Header(header), contentLength: resp.ContentLength,
		chunked: len(resp.TransferEncoding) > 0 && resp.TransferEncoding[0] == "chunked", body: resp.Body}, nil
}

// token reports whether s is a non-empty RFC 9110 token.
func token(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		case c < 0x80 && strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0:
		default:
			return false
		}
	}
	return true
}
