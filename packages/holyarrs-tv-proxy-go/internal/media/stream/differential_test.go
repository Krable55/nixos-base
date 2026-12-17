package stream

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/textproto"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"holyarrs-tv-proxy-go/internal/media/transport"
)

// The corpus comes from .swarm/evidence/T5c2/oracle.py driving the unchanged media.py.
type corpus struct {
	Checks []checkCase `json:"checks"`
	Copies []copyCase  `json:"copies"`
	Chunk  int         `json:"chunk"`
}

type checkCase struct {
	Raw     string              `json:"raw"`
	Begin   string              `json:"begin"`
	Values  map[string][]string `json:"values"`
	Length  int64               `json:"length"`
	Chunked bool                `json:"chunked"`
	Status  int                 `json:"status"`
	MP4     string              `json:"mp4"`
	Seg     string              `json:"seg"`
	Head    [][2]string         `json:"head"`
}

type copyCase struct {
	Kind       string      `json:"kind"`
	Status     int         `json:"status"`
	Framing    string      `json:"framing"`
	Prefix     string      `json:"prefix"`
	N          int         `json:"n"`
	Seed       int         `json:"seed"`
	Claim      int64       `json:"claim"`
	Chunks     []int       `json:"chunks"`
	Terminated bool        `json:"terminated"`
	Headers    [][2]string `json:"headers"`
	Cuts       []int       `json:"cuts"`
	Events     [][2]any    `json:"events"`
	Left       int64       `json:"left"`
	Lives      []bool      `json:"lives"`

	Refused     string      `json:"refused"`
	Error       int         `json:"error"`
	StatusSent  int         `json:"status_sent"`
	Head        [][2]string `json:"head"`
	Writes      []int       `json:"writes"`
	Body        *string     `json:"body"`
	BodyOK      bool        `json:"body_ok"`
	Ended       bool        `json:"ended"`
	LivesCalled int         `json:"lives_called"`
	LeftAfter   int64       `json:"left_after"`
	Canceled    bool        `json:"canceled"`
}

var (
	corpusOnce sync.Once
	corpusData corpus
	corpusErr  error
)

func loadCorpus(t *testing.T) corpus {
	t.Helper()
	corpusOnce.Do(func() {
		f, err := os.Open("testdata/corpus.json.gz")
		if err != nil {
			corpusErr = err
			return
		}
		defer f.Close()
		z, err := gzip.NewReader(f)
		if err != nil {
			corpusErr = err
			return
		}
		corpusErr = json.NewDecoder(z).Decode(&corpusData)
	})
	if corpusErr != nil {
		t.Fatal(corpusErr)
	}
	return corpusData
}

func unb64(t *testing.T, s string) []byte {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// parseLikeTransport repeats transport.parseHead: textproto keeps every header as sent, net/http
// decides the framing. A nil result is transport's ErrResponse.
func parseLikeTransport(head []byte, rest io.Reader) (map[string][]string, *http.Response) {
	tp := textproto.NewReader(bufio.NewReader(bytes.NewReader(head)))
	if _, err := tp.ReadLine(); err != nil {
		return nil, nil
	}
	h, err := tp.ReadMIMEHeader()
	if err != nil {
		return nil, nil
	}
	for name := range h {
		if !tokenName(name) {
			return nil, nil
		}
	}
	resp, err := http.ReadResponse(bufio.NewReader(io.MultiReader(bytes.NewReader(head), rest)), &http.Request{Method: http.MethodGet})
	if err != nil || resp.StatusCode < 200 {
		return nil, nil
	}
	return map[string][]string(h), resp
}

func tokenName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' ||
			c < 0x80 && strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0
		if !ok {
			return false
		}
	}
	return true
}

func outcome(err error) string {
	if err == nil {
		return "ok"
	}
	var e *Error
	if errors.As(err, &e) {
		return e.reason
	}
	return "?"
}

// TestDifferentialCheck: Python's own parsed header values through check must give Python's
// verdict; the only allowed difference is the fail-closed framing cross-check.
func TestDifferentialCheck(t *testing.T) {
	c := loadCorpus(t)
	stats := map[string]int{}
	for i, cc := range c.Checks {
		if cc.Begin != "" {
			stats["python-begin-error"]++
			continue
		}
		h := map[string][]string{}
		for name, vs := range cc.Values {
			for _, v := range vs {
				h[name] = append(h[name], string(unb64(t, v)))
			}
		}
		resp := &transport.Response{Status: cc.Status, Header: h, ContentLength: cc.Length, Chunked: cc.Chunked, Body: &fakeBody{}}
		for _, k := range []struct {
			kind Kind
			want string
		}{{MP4, cc.MP4}, {Video, cc.Seg}, {Audio, cc.Seg}} {
			hd, err := check(k.kind, resp)
			got := outcome(err)
			if got == k.want {
				stats["match-"+got]++
				if got == "ok" && k.kind == MP4 {
					if p := newPlan(hd, "video/mp4").Header(); !reflect.DeepEqual(p, cc.Head) {
						t.Fatalf("case %d head: go %q python %q", i, p, cc.Head)
					}
				}
				continue
			}
			// Python accepted; transport would have framed it differently from what check read
			// (http.client and check disagree on an unstripped Transfer-Encoding value).
			if k.want == "ok" && got == "framing" && cc.Chunked != chunkedHeader(h) {
				stats["divergence-framing-crosscheck"]++
				example(t, stats, "divergence-framing-crosscheck", unb64(t, cc.Raw))
				continue
			}
			t.Fatalf("case %d %v: go %s python %s\nraw %q", i, k.kind, got, k.want, unb64(t, cc.Raw))
		}
	}
	writeStats(t, "check", stats)
}

func chunkedHeader(h map[string][]string) bool {
	v := values(h, "Transfer-Encoding")
	return len(v) == 1 && lower(strip(v[0])) == "chunked"
}

// TestDifferentialCheckThroughTransportParsing runs the raw heads through transport's own parsing
// first. Verdicts must match wherever both sides saw the same header values; every difference
// must come from transport's stricter or normalizing parse, and is counted by kind.
func TestDifferentialCheckThroughTransportParsing(t *testing.T) {
	c := loadCorpus(t)
	stats := map[string]int{}
	for i, cc := range c.Checks {
		raw := unb64(t, cc.Raw)
		h, resp := parseLikeTransport(raw, bytes.NewReader(nil))
		pyRefuses := cc.Begin != "" || cc.MP4 != "ok" || cc.Seg != "ok"
		if h == nil {
			if cc.Begin != "" {
				stats["both-parse-refuse"]++
			} else if pyRefuses {
				stats["transport-refuses-python-check-refuses"]++
			} else {
				stats["divergence-transport-stricter"]++
				example(t, stats, "divergence-transport-stricter", raw)
			}
			continue
		}
		if cc.Begin != "" {
			stats["divergence-python-parse-stricter"]++
			continue
		}
		same := true
		for _, name := range []string{"Content-Type", "Content-Encoding", "Transfer-Encoding", "Content-Length", "Content-Range", "Accept-Ranges"} {
			var py []string
			for _, v := range cc.Values[name] {
				py = append(py, string(unb64(t, v)))
			}
			got := values(h, name)
			sort.Strings(py)
			sort.Strings(got)
			if !reflect.DeepEqual(py, got) && !(len(py) == 0 && len(got) == 0) {
				same = false
			}
		}
		chunked := len(resp.TransferEncoding) > 0 && resp.TransferEncoding[0] == "chunked"
		r := &transport.Response{Status: resp.StatusCode, Header: h, ContentLength: resp.ContentLength, Chunked: chunked, Body: &fakeBody{}}
		for _, k := range []struct {
			kind Kind
			want string
		}{{MP4, cc.MP4}, {Video, cc.Seg}} {
			_, err := check(k.kind, r)
			got := outcome(err)
			switch {
			case got == k.want:
				stats["match"]++
			case !same:
				stats["divergence-normalized-values"]++
				example(t, stats, "divergence-normalized-values", raw)
			case got != "ok" && k.want != "ok":
				stats["both-refuse-other-reason"]++
			default:
				t.Fatalf("case %d %v: go %s python %s with the same values\nraw %q", i, k.kind, got, k.want, raw)
			}
		}
	}
	writeStats(t, "transport", stats)
}

// ---------------------------------------------------------------- copies

var prefixes = map[string][]byte{"ts": []byte("G@\x00\x10"), "box": []byte("\x00\x00\x00\x18ftypiso5"),
	"styp": []byte("\x00\x00\x00\x18styp"), "aac": []byte("\xff\xf1\x50\x80"), "id3": []byte("ID3\x04\x00"),
	"html": []byte("<html>nothing"), "none": nil}

func (cc copyCase) payload() []byte {
	out := make([]byte, cc.N)
	for i := range out {
		out[i] = byte(i*7 + cc.Seed)
	}
	copy(out, prefixes[cc.Prefix])
	return out
}

func (cc copyCase) wire() []byte {
	body := cc.payload()
	if cc.Framing != "chunked" {
		return body
	}
	var out bytes.Buffer
	at := 0
	for _, size := range cc.Chunks {
		fmt.Fprintf(&out, "%x\r\n", size)
		out.Write(body[at : at+size])
		out.WriteString("\r\n")
		at += size
	}
	if cc.Terminated {
		out.WriteString("0\r\n\r\n")
	}
	return out.Bytes()
}

type wirePart struct {
	data   []byte
	event  string
	isData bool
}

func (cc copyCase) parts() []wirePart {
	wire := cc.wire()
	marks := map[int]bool{0: true, len(wire): true}
	for _, at := range cc.Cuts {
		marks[at] = true
	}
	for _, ev := range cc.Events {
		marks[int(ev[0].(float64))] = true
	}
	var sorted []int
	for at := range marks {
		sorted = append(sorted, at)
	}
	sort.Ints(sorted)
	var out []wirePart
	for i, at := range sorted {
		for _, ev := range cc.Events {
			if int(ev[0].(float64)) == at {
				out = append(out, wirePart{event: ev[1].(string)})
			}
		}
		if i+1 < len(sorted) && sorted[i+1] > at {
			out = append(out, wirePart{data: wire[at:sorted[i+1]], isData: true})
		}
	}
	return out
}

// partReader is the oracle's fake socket: data parts, a sticky reset error, a cancel hook.
type partReader struct {
	parts   []wirePart
	pending []byte
	failed  bool
	cancel  func()
}

var errReset = errors.New("SENTINEL connection reset by 10.0.0.1")

func (p *partReader) Read(b []byte) (int, error) {
	for len(p.pending) == 0 {
		if p.failed {
			return 0, errReset
		}
		if len(p.parts) == 0 {
			return 0, io.EOF
		}
		next := p.parts[0]
		p.parts = p.parts[1:]
		switch {
		case next.event == "err":
			p.failed = true
			return 0, errReset
		case next.event == "cancel":
			p.cancel()
		default:
			p.pending = next.data
		}
	}
	n := copy(b, p.pending)
	p.pending = p.pending[n:]
	return n, nil
}

// wireBody is transport's body over net/http's framing: dependency errors become ErrRead.
type wireBody struct {
	r      io.Reader
	closed atomic.Bool
}

func (w *wireBody) Read(p []byte) (int, error) {
	if w.closed.Load() {
		return 0, transport.ErrRead
	}
	n, err := w.r.Read(p)
	if err == nil || err == io.EOF || err == io.ErrUnexpectedEOF {
		return n, err
	}
	return n, transport.ErrRead
}

func (w *wireBody) Close() error                    { w.closed.Store(true); return nil }
func (w *wireBody) SetReadDeadline(time.Time) error { return nil }

func TestDifferentialCopy(t *testing.T) {
	c := loadCorpus(t)
	if c.Chunk != Chunk {
		t.Fatalf("chunk %d", c.Chunk)
	}
	stats := map[string]int{}
	kinds := map[string]Kind{"mp4": MP4, "v": Video, "a": Audio}
	for i, cc := range c.Copies {
		name := fmt.Sprintf("copy %d (%s %s n=%d)", i, cc.Kind, cc.Framing, cc.N)
		ctx, cancel := context.WithCancel(context.Background())
		var head strings.Builder
		fmt.Fprintf(&head, "HTTP/1.1 %d X\r\n", cc.Status)
		for _, h := range cc.Headers {
			fmt.Fprintf(&head, "%s: %s\r\n", h[0], h[1])
		}
		head.WriteString("\r\n")
		pr := &partReader{parts: cc.parts(), cancel: cancel}
		h, resp := parseLikeTransport([]byte(head.String()), pr)
		if h == nil {
			t.Fatalf("%s: transport would refuse a clean head", name)
		}
		body := &wireBody{r: resp.Body}
		r := &transport.Response{Status: resp.StatusCode, Header: h, ContentLength: resp.ContentLength,
			Chunked: len(resp.TransferEncoding) > 0, Body: body}
		hd := newHeld(t).spend(cc.Left)
		l := &lives{script: append([]bool(nil), cc.Lives...)}
		tv := &sink{}
		clk := newTestClock()
		s, err := Prepare(ctx, Config{Now: clk.Now, Live: l.Live}, kinds[cc.Kind], r, hd.entry)
		if err != nil {
			want := cc.Error
			if got := statusOf(err); got != want || cc.StatusSent != 0 {
				t.Fatalf("%s: go %v (%d) python error %d refused %q sent %d", name, err, got, want, cc.Refused, cc.StatusSent)
			}
			if pyCheck := map[string]bool{"status": true, "type": true, "encoding": true, "framing": true,
				"length": true, "header": true}; pyCheck[cc.Refused] && outcome(err) != cc.Refused {
				t.Fatalf("%s: go %v python %q", name, err, cc.Refused)
			}
			if readZeroQuirk(cc) {
				stats["divergence-chunked-read-zero"]++
				cancel()
				continue
			}
			if l.count() != cc.LivesCalled {
				t.Fatalf("%s: live calls go %d python %d", name, l.count(), cc.LivesCalled)
			}
			if !cc.Canceled && hd.entry.Allowance().Left() != cc.LeftAfter {
				if gap := cc.LeftAfter - hd.entry.Allowance().Left(); !errors.Is(err, ErrUpstream) || gap < 0 || gap > Chunk {
					t.Fatalf("%s: left go %d python %d", name, hd.entry.Allowance().Left(), cc.LeftAfter)
				}
				stats["divergence-charged-partial-failed-read"]++
			}
			stats["refused-"+strconv.Itoa(want)]++
			cancel()
			continue
		}
		plan := s.Plan()
		if readZeroQuirk(cc) {
			// The same read(0) quirk before the head: Python's first segment read of a spent
			// allowance touched the chunk framing and failed or met the hang-up; Go read nothing.
			stats["divergence-chunked-read-zero"]++
			s.Close()
			cancel()
			continue
		}
		if plan.Status != cc.StatusSent || !reflect.DeepEqual(plan.Header(), cc.Head) {
			t.Fatalf("%s: plan %+v %q python %d %q", name, plan, plan.Header(), cc.StatusSent, cc.Head)
		}
		res, cerr := s.Copy(tv)
		s.Close()
		cancel()
		if sizes := tv.sizes(); !reflect.DeepEqual(sizes, cc.Writes) && !(len(sizes) == 0 && len(cc.Writes) == 0) {
			t.Fatalf("%s: writes go %v python %v (err %v)", name, sizes, cc.Writes, cerr)
		}
		got := tv.body()
		if cc.Body != nil && !bytes.Equal(got, unb64(t, *cc.Body)) || !bytes.Equal(got, cc.payload()[:len(got)]) || !cc.BodyOK {
			t.Fatalf("%s: body differs", name)
		}
		if res.Written != int64(len(got)) {
			t.Fatalf("%s: written %d of %d", name, res.Written, len(got))
		}
		if l.count() != cc.LivesCalled {
			t.Fatalf("%s: live calls go %d python %d (err %v)", name, l.count(), cc.LivesCalled, cerr)
		}
		killed := false
		for j := 0; j < min(cc.LivesCalled, len(cc.Lives)); j++ {
			killed = killed || !cc.Lives[j]
		}
		switch {
		case cc.Canceled && errors.Is(cerr, ErrCanceled):
			stats["copy-canceled"]++
		case cc.Ended && errors.Is(cerr, ErrSpent) && cc.Framing == "chunked" && cc.LeftAfter == 0:
			// http.client's chunked read(0) still reads chunk framing and met the planted reset;
			// Go reads nothing when nothing is granted. Both end a close-delimited body.
			stats["divergence-chunked-read-zero"]++
		case cc.Ended:
			if !errors.Is(cerr, ErrUpstream) {
				t.Fatalf("%s: python ended by an exception, go %v", name, cerr)
			}
			stats["copy-upstream-failure"]++
		case cerr == nil:
			if plan.Mode == Known && res.Written != plan.Length || res.Capped {
				t.Fatalf("%s: clean end after %d of %d (capped %v)", name, res.Written, plan.Length, res.Capped)
			}
			stats["copy-complete"]++
		case errors.Is(cerr, ErrTruncated):
			if plan.Mode != Known || res.Written >= plan.Length {
				t.Fatalf("%s: truncated after %d of %d", name, res.Written, plan.Length)
			}
			stats["copy-truncated"]++
		case errors.Is(cerr, ErrSpent):
			if cc.LeftAfter != 0 {
				t.Fatalf("%s: spent but python left %d", name, cc.LeftAfter)
			}
			stats["copy-spent"]++
		case errors.Is(cerr, ErrRevoked):
			if !killed {
				t.Fatalf("%s: revoked but Live never said no", name)
			}
			stats["copy-revoked"]++
		default:
			t.Fatalf("%s: go %v, python clean (canceled %v)", name, cerr, cc.Canceled)
		}
		left := hd.entry.Allowance().Left()
		switch {
		case cc.Canceled:
		case left == cc.LeftAfter:
		case cc.Ended && left < cc.LeftAfter && cc.LeftAfter-left < Chunk:
			stats["divergence-charged-partial-failed-read"]++
		default:
			t.Fatalf("%s: left go %d python %d (err %v)", name, left, cc.LeftAfter, cerr)
		}
	}
	writeStats(t, "copy", stats)
}

// readZeroQuirk: a segment whose allowance was already spent, on a chunked body. Python's
// http.client read(0) still reads chunk framing, so its first read could fail or meet the
// hang-up; Go asks for nothing and reads nothing.
func readZeroQuirk(cc copyCase) bool {
	return cc.StatusSent == 0 && cc.Framing == "chunked" && cc.Left == 0 && cc.Kind != "mp4" &&
		(cc.Refused == "IncompleteRead" || cc.Refused == "ConnectionResetError" || cc.Refused == "disconnected")
}

func example(t *testing.T, stats map[string]int, key string, raw []byte) {
	if stats[key] <= 3 {
		t.Logf("%s example: %q", key, raw)
	}
}

func writeStats(t *testing.T, name string, stats map[string]int) {
	t.Helper()
	keys := make([]string, 0, len(stats))
	for k := range stats {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "%s=%d ", k, stats[k])
	}
	t.Logf("%s: %s", name, b.String())
}
