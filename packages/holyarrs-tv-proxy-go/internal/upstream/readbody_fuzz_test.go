package upstream

import (
	"bytes"
	"io"
	"testing"
	"testing/iotest"
)

// oldVerdict is the pre-T8a body rule: ReadAll of at most limit+1 bytes, then the cap and the
// Content-Length must both hold.
func oldVerdict(body []byte, length, limit int64) ([]byte, bool) {
	got, _ := io.ReadAll(io.LimitReader(bytes.NewReader(body), limit+1))
	if int64(len(got)) > limit || (length >= 0 && int64(len(got)) != length) {
		return nil, false
	}
	return got, true
}

// FuzzReadBody: the exact-allocation reader accepts exactly what the old one did, with the
// same bytes, for any claimed length, cap, read chunking and budgeting; a known length is
// never allocated past itself.
func FuzzReadBody(f *testing.F) {
	f.Add([]byte("abc"), int64(3), int64(10), uint8(0))
	f.Add([]byte("abc"), int64(2), int64(10), uint8(1))
	f.Add([]byte("abc"), int64(4), int64(10), uint8(2))
	f.Add([]byte("abcdef"), int64(-1), int64(5), uint8(3))
	f.Add([]byte(""), int64(0), int64(0), uint8(4))
	f.Fuzz(func(t *testing.T, body []byte, length, limit int64, mode uint8) {
		limit &= 0xff // small caps: limit+1 buffers stay cheap
		if length < -1 || length > 300 {
			length = -1
		}
		if length > limit {
			return // refused by the caller before any read
		}
		want, wantOK := oldVerdict(body, length, limit)
		var r io.Reader = bytes.NewReader(body)
		switch mode % 3 {
		case 1:
			r = iotest.OneByteReader(r)
		case 2:
			r = iotest.HalfReader(r)
		}
		got, over, err := readBody(r, length, limit, mode&4 != 0)
		if err != nil {
			t.Fatalf("error on a clean reader: %v", err)
		}
		ok := !over && int64(len(got)) <= limit && (length < 0 || int64(len(got)) == length)
		if ok != wantOK || (ok && !bytes.Equal(got, want)) {
			t.Fatalf("len %d claim %d cap %d mode %d: new %v %q, old %v %q", len(body), length, limit, mode, ok, got, wantOK, want)
		}
		if length >= 0 && cap(got) > int(length) {
			t.Fatalf("known length %d allocated %d", length, cap(got))
		}
	})
}
