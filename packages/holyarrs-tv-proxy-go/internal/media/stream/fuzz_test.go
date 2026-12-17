package stream

import (
	"bytes"
	"context"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"holyarrs-tv-proxy-go/internal/media/transport"
)

var fuzzNames = []string{"Content-Type", "content-type", "Content-Encoding", "Transfer-Encoding", "Content-Length",
	"Content-Range", "Accept-Ranges", "X-Api-Key", "Location"}

// FuzzCheck: any header block, any status. check never panics, refuses with a fixed reason, and an
// accepted answer gives a plan made only of chosen or checked values.
func FuzzCheck(f *testing.F) {
	f.Add(200, "Content-Type\x00video/mp4\x00Content-Length\x0012", false)
	f.Add(206, "Content-Type\x00application/octet-stream\x00Content-Range\x00bytes 0-1/2", true)
	f.Add(200, "Content-Type\x00video/mp4\x00Transfer-Encoding\x00chunked", true)
	f.Fuzz(func(t *testing.T, status int, block string, chunked bool) {
		fields := strings.Split(block, "\x00")
		h := map[string][]string{}
		for i := 0; i+1 < len(fields); i += 2 {
			name := fields[i]
			if len(name) > 0 {
				name = fuzzNames[int(name[0])%len(fuzzNames)]
			}
			h[name] = append(h[name], fields[i+1])
		}
		length := int64(-1)
		if v := values(h, "Content-Length"); len(v) == 1 {
			if n, err := strconv.ParseInt(v[0], 10, 64); err == nil {
				length = n
			}
		}
		for _, kind := range []Kind{MP4, Video, Audio} {
			r := &transport.Response{Status: status, Header: h, ContentLength: length, Chunked: chunked, Body: &fakeBody{}}
			hd, err := check(kind, r)
			if err != nil {
				if !fixedText.MatchString(err.Error()) || statusOf(err) != 502 {
					t.Fatalf("%v", err)
				}
				continue
			}
			if status != 200 && status != 206 || hd.length > kind.cap() || hd.length < -1 {
				t.Fatalf("accepted %d %+v", status, hd)
			}
			if hd.contentRange != "" && !passable(hd.contentRange) || hd.acceptRanges != "" && !passable(hd.acceptRanges) {
				t.Fatalf("passed %+v", hd)
			}
			ctype, _ := segmentType(kind, hd, []byte("G"))
			if kind == MP4 {
				ctype = "video/mp4"
			}
			for _, kv := range newPlan(hd, ctype).Header() {
				switch kv[0] {
				case "Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Cache-Control", "X-Content-Type-Options":
				default:
					t.Fatalf("header %q", kv[0])
				}
				if strings.ContainsAny(kv[1], "\r\n\x00") || strings.Contains(kv[1], "SENTINEL") && kv[0] != "Content-Range" && kv[0] != "Accept-Ranges" {
					t.Fatalf("value %q", kv)
				}
			}
		}
	})
}

var rangeRE = regexp.MustCompile(`^bytes=([0-9]{1,12})-([0-9]{1,12})?$`)

// FuzzCheckRange agrees with Python's RANGE regex (fullmatch, ASCII digits) and its LAST >= FIRST.
func FuzzCheckRange(f *testing.F) {
	for _, s := range []string{"bytes=0-", "bytes=1-0", "bytes=007-010", "bytes=-5", "bytes=0-1,2-3", "bytes=0-\n"} {
		f.Add(s, false)
	}
	f.Fuzz(func(t *testing.T, v string, two bool) {
		in := []string{v}
		if two {
			in = append(in, v)
		}
		got, err := CheckRange(in)
		m := rangeRE.FindStringSubmatch(v)
		want := !two && m != nil
		if want && m[2] != "" {
			a, _ := strconv.ParseInt(m[1], 10, 64)
			b, _ := strconv.ParseInt(m[2], 10, 64)
			want = b >= a
		}
		if want != (err == nil) || err == nil && got != v || err != nil && (got != "" || !errors.Is(err, ErrRange)) {
			t.Fatalf("%q two=%v: %q %v, want ok=%v", v, two, got, err, want)
		}
	})
}

// FuzzCopySchedule: any read split, failure point, allowance, Live script and framing. Every
// invariant of the copy must hold whatever the schedule.
func FuzzCopySchedule(f *testing.F) {
	f.Add(uint8(0), uint32(3*Chunk), uint32(3*Chunk), []byte{10, 200, 3}, uint32(1<<30), uint16(0xffff), uint8(0), uint8(0))
	f.Add(uint8(1), uint32(100), uint32(50), []byte{1}, uint32(7), uint16(0x0f), uint8(3), uint8(1))
	f.Add(uint8(2), uint32(Chunk+1), uint32(0), []byte{}, uint32(0), uint16(1), uint8(9), uint8(2))
	f.Fuzz(func(t *testing.T, mode uint8, n uint32, claim uint32, splits []byte, left uint32, liveBits uint16, failAt uint8, kindByte uint8) {
		n %= 4*Chunk + 3
		claim %= 4*Chunk + 3
		kind := []Kind{MP4, Video, Audio}[int(kindByte)%3]
		body := make([]byte, n)
		for i := range body {
			body[i] = byte(i*7 + 3)
		}
		if n > 0 {
			body[0] = 'G'
		}
		var resp *transport.Response
		ctype := map[Kind]string{MP4: "video/mp4", Video: untyped, Audio: "audio/aac"}[kind]
		switch mode % 3 {
		case 0:
			resp = answer(200, "Content-Type", ctype, "Content-Length", strconv.Itoa(int(claim)))
		case 1:
			resp = answer(200, "Content-Type", ctype, "Transfer-Encoding", "chunked")
		default:
			resp = answer(200, "Content-Type", ctype)
		}
		var parts []part
		at := 0
		for i, s := range splits {
			if at >= len(body) {
				break
			}
			size := min(int(s)*997+1, len(body)-at)
			parts = append(parts, bytesPart(body[at:at+size]))
			at += size
			if failAt != 0 && i == int(failAt%16) {
				parts = append(parts, fail(transport.ErrRead))
			}
		}
		if at < len(body) {
			parts = append(parts, bytesPart(body[at:]))
		}
		if mode%3 == 0 && int(claim) > len(body) {
			parts = append(parts, fail(io.ErrUnexpectedEOF))
		}
		r := newRig(t, resp, parts...)
		r.held.spend(int64(left))
		for i := 0; i < 16; i++ {
			r.lives.script = append(r.lives.script, liveBits&(1<<i) != 0)
		}
		script := append([]bool(nil), r.lives.script...)
		before := r.left()
		s, err := Prepare(context.Background(), r.cfg, kind, r.resp, r.held.entry)
		if err != nil {
			if st := statusOf(err); st != 404 && st != 429 && st != 502 || !r.body.isClosed() {
				t.Fatalf("prepare %v", err)
			}
			if r.left() > before || before-r.left() > Chunk {
				t.Fatalf("refusal charged %d", before-r.left())
			}
			return
		}
		plan := s.Plan()
		res, cerr := s.Copy(r.tv)
		s.Close()
		got := r.tv.body()
		charged := before - r.left()
		if !bytes.Equal(got, body[:min(len(got), len(body))]) || len(got) > len(body) || res.Written != int64(len(got)) {
			t.Fatalf("body mismatch: wrote %d of %d", len(got), len(body))
		}
		if plan.Mode == Known && res.Written > plan.Length || res.Written > kind.cap() {
			t.Fatalf("wrote %d past %d", res.Written, plan.Length)
		}
		if charged < res.Written || charged-res.Written > Chunk || r.left() < 0 {
			t.Fatalf("charged %d for %d written", charged, res.Written)
		}
		if cerr == nil && plan.Mode == Known && res.Written != plan.Length {
			t.Fatalf("clean end after %d of %d", res.Written, plan.Length)
		}
		if cerr != nil && (statusOf(cerr) != 0 || !fixedText.MatchString(cerr.Error())) {
			t.Fatalf("copy %v", cerr)
		}
		if errors.Is(cerr, ErrRevoked) {
			dead := false
			for i := 0; i < min(r.lives.count(), len(script)); i++ {
				dead = dead || !script[i]
			}
			if !dead {
				t.Fatal("revoked while live")
			}
		}
		for _, w := range r.tv.sizes() {
			if w > Chunk || w == 0 {
				t.Fatalf("write of %d", w)
			}
		}
		if !r.body.isClosed() {
			t.Fatal("body open after Close")
		}
	})
}
