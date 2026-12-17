package difftest

// Canonical normalisation: one side's raw exchange (the bytes the proxy wrote, the upstream calls
// it made, the lines it logged) becomes a Canonical value. Normalisation is pure and fails closed:
// a head that does not parse, a Content-Length that disagrees with the body, or a JSON body that
// does not decode is an error, never a silently "equal" value.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Exchange is what one side did for one request.
type Exchange struct {
	Wire  []byte   // every byte read from the proxy until EOF, the end of a framed body, or the deadline
	Head  bool     // the request was HEAD
	EOF   bool     // the proxy closed the connection
	Calls []string // upstream calls, already in the side-neutral form of the fakes
	Logs  []string // log lines
}

// Canonical is the comparable form of one answer.
type Canonical struct {
	Proto      string   `json:"proto"`
	Status     int      `json:"status"`
	Headers    []string `json:"headers"` // "Name: value" sorted by name, Date/Server dropped, Content-Length as "=body"
	Framing    string   `json:"framing"` // length | close | short | none | raw
	BodyKind   string   `json:"body_kind"`
	Body       string   `json:"body"`        // canonical JSON, normalised text, or sha256:len of bytes
	CompactLen int      `json:"compact_len"` // JSON: the compact encoding's length; else the byte count
	GoCompact  bool     `json:"-"`           // JSON: the wire body was already compact
	RawLen     int      `json:"-"`
	Calls      []string `json:"calls"`
	Logs       []string `json:"logs"`
}

// Tokens maps one side's media tokens to T<n> by first appearance; Req holds the reverse, for
// filling {{T<n>}} in later requests of the same scenario.
type Tokens struct {
	byValue map[string]string
	Req     []string
	dl      map[string]string
}

func NewTokens() *Tokens { return &Tokens{byValue: map[string]string{}, dl: map[string]string{}} }

var (
	tokenRe  = regexp.MustCompile(`/tv/v1/(media|hls)/([A-Za-z0-9_-]{32})`)
	dlRe     = regexp.MustCompile(`^dl-[0-9a-f]{16}$`)
	digestRe = regexp.MustCompile(`\b[0-9a-f]{10,16}\b`)
	textType = regexp.MustCompile(`^(application/vnd\.apple\.mpegurl|text/plain)`)
)

func (t *Tokens) token(v string) string {
	if n, ok := t.byValue[v]; ok {
		return n
	}
	n := fmt.Sprintf("T%d", len(t.Req))
	t.byValue[v] = n
	t.Req = append(t.Req, v)
	return n
}

func (t *Tokens) text(s string) string {
	return tokenRe.ReplaceAllStringFunc(s, func(m string) string {
		p := tokenRe.FindStringSubmatch(m)
		return "/tv/v1/" + p[1] + "/" + t.token(p[2])
	})
}

func (t *Tokens) value(v any) any {
	switch x := v.(type) {
	case string:
		if dlRe.MatchString(x) {
			if _, ok := t.dl[x]; !ok {
				t.dl[x] = fmt.Sprintf("dl-D%014d", len(t.dl))
			}
			return t.dl[x]
		}
		return t.text(x)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = t.value(e)
		}
		return out
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make(map[string]any, len(x))
		for _, k := range keys {
			out[k] = t.value(x[k])
		}
		return out
	}
	return v
}

// ErrCanon marks an exchange that cannot be normalised; the harness fails on it.
var ErrCanon = errors.New("canon")

func canonErr(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrCanon}, a...)...)
}

// Canon normalises one exchange. Token maps live across one scenario's requests.
func Canon(x Exchange, t *Tokens) (Canonical, error) {
	c := Canonical{Calls: append([]string{}, x.Calls...), Logs: normLogs(x.Logs)}
	sort.Strings(c.Calls)
	end := bytes.Index(x.Wire, []byte("\r\n\r\n"))
	if !bytes.HasPrefix(x.Wire, []byte("HTTP/")) || end < 0 {
		// No status line at all (an HTTP/0.9 answer, or nothing): the bytes are the body.
		if len(x.Wire) == 0 {
			c.Framing, c.BodyKind = "none", "empty"
			return c, nil
		}
		c.Framing = "raw"
		return c, body(&c, "", x.Wire, t)
	}
	lines := strings.Split(string(x.Wire[:end]), "\r\n")
	parts := strings.SplitN(lines[0], " ", 3)
	if len(parts) < 2 {
		return c, canonErr("status line %q", lines[0])
	}
	st, err := strconv.Atoi(parts[1])
	if err != nil || st < 100 || st > 599 {
		return c, canonErr("status %q", parts[1])
	}
	c.Proto, c.Status = parts[0], st
	length, ctype, te := -1, "", ""
	for _, l := range lines[1:] {
		i := strings.IndexByte(l, ':')
		if i <= 0 {
			return c, canonErr("header line %q", l)
		}
		name, val := l[:i], strings.TrimLeft(l[i+1:], " \t")
		switch strings.ToLower(name) {
		case "date", "server":
			continue
		case "content-length":
			if length >= 0 {
				return c, canonErr("two Content-Length")
			}
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return c, canonErr("Content-Length %q", val)
			}
			length = n
			c.Headers = append(c.Headers, name+": =body")
			continue
		case "content-type":
			ctype = val
		case "transfer-encoding":
			te = val
		}
		c.Headers = append(c.Headers, name+": "+t.text(val))
	}
	if te != "" {
		return c, canonErr("Transfer-Encoding %q on an answer", te)
	}
	// Header order is not semantic (net/http sorts names); values of one name keep their order.
	sort.SliceStable(c.Headers, func(i, j int) bool {
		return strings.ToLower(headerName(c.Headers[i])) < strings.ToLower(headerName(c.Headers[j]))
	})
	rest := x.Wire[end+4:]
	switch {
	case x.Head || st == 204 || st == 304:
		c.Framing = "none"
		if len(rest) != 0 {
			return c, canonErr("%d bytes after a bodiless head", len(rest))
		}
		return c, nil
	case length >= 0 && len(rest) == length:
		c.Framing = "length"
	case length >= 0 && len(rest) < length && x.EOF:
		c.Framing = "short" // an abort: fewer bytes than promised, then EOF
	case length >= 0:
		return c, canonErr("body %d bytes, Content-Length %d", len(rest), length)
	case x.EOF:
		c.Framing = "close"
	default:
		return c, canonErr("no Content-Length and no EOF")
	}
	return c, body(&c, ctype, rest, t)
}

func headerName(line string) string { n, _, _ := strings.Cut(line, ":"); return n }

func body(c *Canonical, ctype string, b []byte, t *Tokens) error {
	c.RawLen = len(b)
	switch {
	case len(b) == 0:
		c.BodyKind, c.CompactLen = "empty", 0
	case strings.HasPrefix(ctype, "application/json") || (ctype == "" && json.Valid(b)):
		var v any
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		if err := dec.Decode(&v); err != nil {
			return canonErr("JSON body: %v", err)
		}
		if dec.More() {
			return canonErr("trailing data after JSON body")
		}
		norm := t.value(v)
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(norm); err != nil {
			return canonErr("re-encoding: %v", err)
		}
		c.BodyKind, c.Body = "json", strings.TrimSuffix(buf.String(), "\n")
		var compact bytes.Buffer
		if err := json.Compact(&compact, b); err != nil {
			return canonErr("compacting: %v", err)
		}
		c.CompactLen = compact.Len()
		c.GoCompact = compact.Len() == len(b)
	case textType.MatchString(ctype):
		c.BodyKind, c.Body, c.CompactLen = "text", t.text(string(b)), len(b)
	default:
		sum := sha256.Sum256(b)
		c.BodyKind, c.Body, c.CompactLen = "bytes", "sha256:"+hex.EncodeToString(sum[:])+":"+strconv.Itoa(len(b)), len(b)
	}
	return nil
}

// normLogs reduces log lines to their class: "LEVEL category: first-reason-word", keyed digests
// as H. Details after the first reason word (Python's "status 403", Go's bare "status") are not
// compared; the category and the reason word are.
func normLogs(lines []string) []string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		l = digestRe.ReplaceAllString(l, "H")
		if i := strings.LastIndex(l, ": "); i >= 0 {
			reason, _, _ := strings.Cut(l[i+2:], " ")
			l = l[:i+2] + reason
		}
		out = append(out, l)
	}
	sort.Strings(out)
	return out
}

// Diff is one field on which the two canonical answers differ.
type Diff struct {
	Field  string `json:"field"`
	Python string `json:"python"`
	Go     string `json:"go"`
}

// Compare lists every differing field of two canonical answers, in a fixed field order.
func Compare(py, gx Canonical) []Diff {
	var d []Diff
	add := func(field, p, g string) {
		if p != g {
			d = append(d, Diff{field, p, g})
		}
	}
	add("proto", py.Proto, gx.Proto)
	add("status", strconv.Itoa(py.Status), strconv.Itoa(gx.Status))
	add("headers", strings.Join(py.Headers, "\n"), strings.Join(gx.Headers, "\n"))
	add("framing", py.Framing, gx.Framing)
	add("body_kind", py.BodyKind, gx.BodyKind)
	add("body", py.Body, gx.Body)
	add("compact_len", strconv.Itoa(py.CompactLen), strconv.Itoa(gx.CompactLen))
	add("calls", strings.Join(py.Calls, "\n"), strings.Join(gx.Calls, "\n"))
	add("logs", strings.Join(py.Logs, "\n"), strings.Join(gx.Logs, "\n"))
	return d
}

// viewCaps are the contract's encoded-size caps per JSON view kind (internal/views constants).
var viewCaps = map[string]int{
	"home": 240 * 1024, "page": 120 * 1024, "browse": 120 * 1024, "new": 256 * 1024, "newpage": 128 * 1024,
	"downloads": 30 * 1024, "search": 90 * 1024, "title": 120 * 1024, "season": 120 * 1024, "homev1": 2 * 1024 * 1024,
}

// GoSizeCheck is the Go side's own encoded-size gate: a JSON answer is compact on the wire and a
// view's 200 answer is within its cap. It returns "" when the answer passes.
func GoSizeCheck(kind string, g Canonical) string {
	if g.BodyKind != "json" {
		return ""
	}
	if !g.GoCompact {
		return fmt.Sprintf("go JSON body is not compact (%d bytes, compact %d)", g.RawLen, g.CompactLen)
	}
	if kind == "" || g.Status != 200 {
		return ""
	}
	limit, ok := viewCaps[kind]
	if !ok {
		return "unknown view kind " + kind
	}
	if g.RawLen > limit {
		return fmt.Sprintf("go %s answer is %d bytes, cap %d", kind, g.RawLen, limit)
	}
	return ""
}
