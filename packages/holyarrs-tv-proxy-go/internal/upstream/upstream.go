// Package upstream is the bounded client of the proxy's two upstreams, HolyArrs and the media
// server (see Credential): GET only, no body, one API-key header owned by this package, a base URL that requests cannot leave,
// an explicit response-size cap, no redirects and errors that carry nothing from
// the upstream, the request or the key. It ports proxy.fetch and its callers'
// content checks from the Python proxy.
package upstream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"holyarrs-tv-proxy-go/internal/cache"
)

// Kind classifies a failed call. It is all a caller (or the log) ever learns.
type Kind string

const (
	KindAuth        Kind = "auth"
	KindRateLimited Kind = "rate_limited"
	KindTimeout     Kind = "timeout"
	KindUnavailable Kind = "unavailable"
	KindNotFound    Kind = "not_found"
)

// Limits and defaults of the Python proxy.
const (
	JSONCap        = 2 * 1024 * 1024
	ImageCap       = 5 * 1024 * 1024
	ManifestCap    = 256 * 1024
	DefaultTimeout = 5 * time.Second
	UserAgent      = "holyarrs-tv-proxy/1"
	// DefaultImageBudget is the most artwork body bytes the client holds at once (F-T8-01):
	// six capped images. Under MemoryMax=128M the GC's 2x heap goal leaves 64 MiB for it and
	// the rest of the process.
	DefaultImageBudget = 32 << 20
	jsonAccept         = "application/json"
)

// ImageTypes are the artwork media types the proxy passes through.
var ImageTypes = []string{"image/jpeg", "image/png", "image/webp"}

// Error says what went wrong and nothing else. Its text is fixed: it never holds
// the URL, a header, a body or the key. Unwrap exposes only a caller's own context
// error, so errors.Is(err, context.Canceled) works for a cancelled caller.
type Error struct {
	Kind   Kind
	Status int // the HTTP status, if there was an answer
	cause  error
}

func (e *Error) Error() string { return "upstream: " + string(e.Kind) }

// Unwrap returns the caller's context error, if that ended the call.
func (e *Error) Unwrap() error { return e.cause }

// CacheVerdict is what a cache does with a failed call (Catalog.settle): a refused key evicts what
// it once could read; any other failure, an unknown kind included, serves the stale answer.
func (e *Error) CacheVerdict() cache.Verdict {
	if e.Kind == KindAuth {
		return cache.Revoke
	}
	return cache.Fallback
}

func fail(kind Kind) *Error { return &Error{Kind: kind} }

// Config makes a Client.
type Config struct {
	// BaseURL is an http(s) URL without credentials, query or fragment; a path is a prefix.
	BaseURL string
	// Key returns the API key. It is called for every request so a rotated key is picked up.
	Key func() string
	// Credential says which key Key returns. A key of any other shape is never sent. The zero value
	// is HolyArrs.
	Credential Credential
	// Transport sends requests. Nil means a dedicated transport with no environment
	// proxy, no compression and no connection reuse (the Python proxy opened one
	// connection per call).
	Transport http.RoundTripper
	// Timeout bounds one whole call, connect to last body byte. Zero means DefaultTimeout.
	Timeout time.Duration
	// ImageBudget bounds the artwork body bytes held at once, from the read until
	// Response.Release. Zero means DefaultImageBudget; it must admit one capped image.
	ImageBudget int64
	// ShareImages, if set, makes the new client draw on that client's image budget instead of its
	// own, so the two together hold no more than the one budget. ImageBudget must then be zero.
	// A MediaServer client must set it.
	ShareImages *Client
}

// String and GoString keep the key function and transport out of any log line.
func (Config) String() string   { return "upstream.Config{}" }
func (Config) GoString() string { return "upstream.Config{}" }

// Client talks to one base URL with one kind of credential.
type Client struct {
	scheme, host, prefix string
	key                  func() string
	credential           Credential
	http                 *http.Client
	transport            http.RoundTripper
	timeout              time.Duration
	imageBudget          *imageBudget
}

// New validates the base URL as proxy.upstream_url does. Its error never echoes the value.
func New(cfg Config) (*Client, error) {
	scheme, host, prefix, ok := parseBase(cfg.BaseURL)
	if !ok {
		return nil, errors.New("upstream: not a usable http(s) base URL")
	}
	if cfg.Credential != HolyArrs && cfg.Credential != MediaServer {
		return nil, errors.New("upstream: unknown credential")
	}
	images, err := imagesOf(cfg)
	if err != nil {
		return nil, err
	}
	tr := cfg.Transport
	if tr == nil {
		tr = &http.Transport{
			Proxy:               nil,
			DisableCompression:  true,
			DisableKeepAlives:   true,
			ForceAttemptHTTP2:   false,
			TLSHandshakeTimeout: DefaultTimeout,
		}
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &Client{
		scheme: scheme, host: host, prefix: prefix, key: cfg.Key, credential: cfg.Credential,
		transport: tr, timeout: timeout, imageBudget: images,
		http: &http.Client{
			Transport:     tr,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// WithKey is c with key in place of Config.Key: the same origin, kind of credential, transport,
// timeout and image budget. key is called for every request, as Config.Key is.
func (c *Client) WithKey(key func() string) *Client {
	out := *c
	out.key = key
	return &out
}

// imagesOf is the image budget of a new client: ShareImages' own, or one of its own.
func imagesOf(cfg Config) (*imageBudget, error) {
	if cfg.ShareImages != nil {
		if cfg.ImageBudget != 0 || cfg.ShareImages.imageBudget == nil {
			return nil, errors.New("upstream: unusable shared image budget")
		}
		return cfg.ShareImages.imageBudget, nil
	}
	if cfg.Credential == MediaServer { // a second budget of its own would double the total
		return nil, errors.New("upstream: a media client needs a shared image budget")
	}
	budget := cfg.ImageBudget
	if budget == 0 {
		budget = DefaultImageBudget
	}
	if budget < ImageCap+1 {
		return nil, errors.New("upstream: image budget below one capped image")
	}
	return &imageBudget{max: budget}, nil
}

func visibleASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '!' || s[i] > '~' {
			return false
		}
	}
	return true
}

func parseBase(value string) (scheme, host, prefix string, ok bool) {
	if value == "" || !visibleASCII(value) || strings.ContainsAny(value, "?#\\") {
		return
	}
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || strings.Contains(u.Host, "@") || u.Opaque != "" {
		return
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return
		}
	}
	return u.Scheme, u.Host, strings.TrimRight(u.EscapedPath(), "/"), true
}

// String is safe to log: the base URL has no credentials and the key is not held here.
func (c *Client) String() string {
	return "upstream.Client{" + c.scheme + "://" + c.host + c.prefix + "}"
}

// GoString is String.
func (c *Client) GoString() string { return c.String() }

// Timeout is the default bound of one call.
func (c *Client) Timeout() time.Duration { return c.timeout }

// Close drops idle connections of the transport.
func (c *Client) Close() {
	if t, ok := c.transport.(interface{ CloseIdleConnections() }); ok {
		t.CloseIdleConnections()
	}
}

// Request is one GET.
type Request struct {
	// Path is an absolute path with an optional raw query, joined to the base URL's path.
	Path string
	// Cap is the most body bytes accepted; zero or less means JSONCap.
	Cap int64
	// Accept defaults to application/json.
	Accept string
	// Types, if set, are the media types the answer may have.
	Types []string
	// SingleType also requires exactly one Content-Type header.
	SingleType bool
	// Timeout overrides the client's for this call.
	Timeout time.Duration
}

// Response is a complete 200 answer.
type Response struct {
	Body      []byte
	Header    http.Header
	MediaType string // lower-case media type of the first Content-Type header, if it parses
	release   func()
}

// Release gives an Image body's bytes back to the client's image budget once the caller is
// done with Body. It is safe to call more than once, and does nothing for other answers.
func (r *Response) Release() {
	if r != nil && r.release != nil {
		r.release()
	}
}

// JSON is a GET of path with the JSON cap; the caller parses the bytes.
func (c *Client) JSON(ctx context.Context, path string) ([]byte, error) {
	r, err := c.Do(ctx, Request{Path: path})
	if err != nil {
		return nil, err
	}
	return r.Body, nil
}

// Image is a GET of artwork: at most ImageCap bytes, one of ImageTypes, identity encoding.
// Its body is admitted against the image budget: over budget, the call waits (under ctx and
// the call deadline) before reading. The caller must Release the answer when done with it.
func (c *Client) Image(ctx context.Context, path string) (*Response, error) {
	return c.do(ctx, Request{Path: path, Cap: ImageCap, Accept: strings.Join(ImageTypes, ", "), Types: ImageTypes}, c.imageBudget)
}

// Do makes one request. It never follows a redirect, never reads the body of a
// non-200 answer, never returns more than Cap bytes and returns only *Error values.
func (c *Client) Do(ctx context.Context, r Request) (*Response, error) {
	return c.do(ctx, r, nil)
}

// do is Do; a non-nil budget admits the body's bytes before it is read.
func (c *Client) do(ctx context.Context, r Request, budget *imageBudget) (resp *Response, err error) {
	defer func() {
		if recover() != nil { // a transport or key function that panics is an outage, and says nothing
			resp.Release()
			resp, err = nil, fail(KindUnavailable)
		}
	}()
	if ctx == nil {
		ctx = context.Background()
	}
	if cerr := ctx.Err(); cerr != nil {
		return nil, c.ended(ctx, nil)
	}
	key := c.key
	if key == nil {
		return nil, fail(KindUnavailable)
	}
	secret := key()
	if !c.credential.Accepts(secret) {
		return nil, fail(KindUnavailable)
	}
	accept := r.Accept
	if accept == "" {
		accept = jsonAccept
	}
	for i := 0; i < len(accept); i++ {
		if accept[i] < ' ' || accept[i] > '~' {
			return nil, fail(KindUnavailable)
		}
	}
	target, ok := c.target(r.Path)
	if !ok {
		return nil, fail(KindUnavailable)
	}
	limit := r.Cap
	if limit <= 0 {
		limit = JSONCap
	}
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = c.timeout
	}
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, rerr := http.NewRequestWithContext(dctx, http.MethodGet, target.String(), nil)
	if rerr != nil {
		return nil, fail(KindUnavailable)
	}
	// This package owns the header set: nothing a caller or a redirect adds survives.
	req.Header = http.Header{"Accept": {accept}, "User-Agent": {UserAgent}}
	c.credential.authorize(req.Header, secret)
	req.Host = target.Host

	res, derr := c.http.Do(req)
	if derr != nil {
		return nil, c.ended(ctx, dctx) // the error itself holds the URL: it is dropped
	}
	defer res.Body.Close()
	// If the deadline passes while the body is being read, closing it wakes the reader.
	stop := context.AfterFunc(dctx, func() { res.Body.Close() })
	defer stop()

	if res.StatusCode != http.StatusOK {
		return nil, &Error{Kind: statusKind(res.StatusCode), Status: res.StatusCode}
	}
	for _, enc := range res.Header.Values("Content-Encoding") {
		if enc != "identity" {
			return nil, fail(KindUnavailable)
		}
	}
	media := mediaType(res.Header)
	if len(r.Types) > 0 {
		if (r.SingleType && len(res.Header.Values("Content-Type")) != 1) || !contains(r.Types, media) {
			return nil, fail(KindUnavailable)
		}
	}
	if res.ContentLength > limit {
		return nil, fail(KindUnavailable)
	}
	var release func()
	handed := false
	if budget != nil {
		// A known length reserves itself; an unknown one reserves what may be read.
		n := res.ContentLength
		if n < 0 {
			n = limit + 1
		}
		if budget.acquire(dctx, n) != nil {
			return nil, c.ended(ctx, dctx)
		}
		var once sync.Once
		release = func() { once.Do(func() { budget.release(n) }) }
		// Release unless the body is handed on: err is still nil here when a panic unwinds.
		defer func() {
			if !handed {
				release()
			}
		}()
	}
	body, over, berr := readBody(res.Body, res.ContentLength, limit, budget != nil)
	if berr != nil || dctx.Err() != nil {
		return nil, c.ended(ctx, dctx)
	}
	// Content-Length still owed (or exceeded) means the answer was cut short (or is not it).
	if over || int64(len(body)) > limit || (res.ContentLength >= 0 && int64(len(body)) != res.ContentLength) {
		return nil, fail(KindUnavailable)
	}
	out := &Response{Body: body, Header: res.Header.Clone(), MediaType: media, release: release}
	handed = true
	return out, nil
}

// readBody reads at most limit+1 bytes. A known length (at most limit) is read into one exact
// allocation, then one byte past it is looked for: over reports a body longer than it said.
// An unknown length is read with growth, or into one limit+1 buffer when its bytes are
// budgeted. A clean EOF is not an error: the caller compares the length.
func readBody(body io.Reader, length, limit int64, budgeted bool) (b []byte, over bool, err error) {
	if length < 0 {
		if !budgeted {
			b, err = io.ReadAll(io.LimitReader(body, limit+1))
			return b, false, err
		}
		buf := make([]byte, limit+1)
		n, err := io.ReadFull(body, buf)
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			err = nil
		}
		return buf[:n], false, err
	}
	buf := make([]byte, length)
	n, err := io.ReadFull(body, buf)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return buf[:n], false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var extra [1]byte
	k, err := io.ReadAtLeast(body, extra[:], 1)
	if k > 0 {
		return buf, true, nil
	}
	if err != io.EOF {
		return nil, false, err
	}
	return buf, false, nil
}

// imageBudget admits artwork body bytes in arrival order: a request that does not fit waits,
// and so does every later one, until releases make room or its context ends. max is at least
// one capped image, so the first in line always fits once enough is released.
type imageBudget struct {
	max     int64
	mu      sync.Mutex
	used    int64
	waiters []*budgetWaiter
}

type budgetWaiter struct {
	n     int64
	ready chan struct{} // closed when n is granted
}

func (b *imageBudget) acquire(ctx context.Context, n int64) error {
	b.mu.Lock()
	if len(b.waiters) == 0 && b.used+n <= b.max {
		b.used += n
		b.mu.Unlock()
		return nil
	}
	w := &budgetWaiter{n: n, ready: make(chan struct{})}
	b.waiters = append(b.waiters, w)
	b.mu.Unlock()
	select {
	case <-w.ready:
		return nil
	case <-ctx.Done():
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	select {
	case <-w.ready: // granted while leaving: give it back
		b.used -= n
	default:
		for i, x := range b.waiters {
			if x == w {
				b.waiters = append(b.waiters[:i:i], b.waiters[i+1:]...)
				break
			}
		}
	}
	b.grant() // the head may have been this waiter
	return ctx.Err()
}

func (b *imageBudget) release(n int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.used -= n
	b.grant()
}

// grant admits waiters from the head while they fit. b.mu is held.
func (b *imageBudget) grant() {
	for len(b.waiters) > 0 && b.used+b.waiters[0].n <= b.max {
		w := b.waiters[0]
		b.waiters[0] = nil
		b.waiters = b.waiters[1:]
		b.used += w.n
		close(w.ready)
	}
}

func (b *imageBudget) inUse() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.used
}

// ended says why a call stopped without an answer: the caller's context, the
// deadline, or plain unavailability.
func (c *Client) ended(parent, call context.Context) *Error {
	if perr := parent.Err(); perr != nil {
		if errors.Is(perr, context.DeadlineExceeded) {
			return fail(KindTimeout)
		}
		return &Error{Kind: KindUnavailable, cause: context.Canceled}
	}
	if call != nil && errors.Is(call.Err(), context.DeadlineExceeded) {
		return fail(KindTimeout)
	}
	return fail(KindUnavailable)
}

func statusKind(status int) Kind {
	switch status {
	case 401, 403:
		return KindAuth
	case 404:
		return KindNotFound
	case 429:
		return KindRateLimited
	}
	return KindUnavailable
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func mediaType(h http.Header) string {
	v := h.Values("Content-Type")
	if len(v) == 0 {
		return ""
	}
	m, _, err := mime.ParseMediaType(v[0])
	if err != nil {
		return ""
	}
	return m
}

// target joins path to the base. The path must stay on the base's authority and
// below its prefix: absolute, printable ASCII, no fragment or backslash, valid
// escapes and no dot segments, however they are escaped. A query is data.
func (c *Client) target(path string) (*url.URL, bool) {
	if path == "" || path[0] != '/' || strings.HasPrefix(path, "//") || !visibleASCII(path) ||
		strings.ContainsAny(path, "#\\") {
		return nil, false
	}
	route, _, _ := strings.Cut(path, "?")
	if _, err := url.PathUnescape(route); err != nil {
		return nil, false
	}
	for _, seg := range strings.Split(route, "/") {
		seg = strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(seg, "%2e", "."), "%2E", "."), "%2e", ".")
		if seg == "." || seg == ".." {
			return nil, false
		}
	}
	u, err := url.Parse(c.scheme + "://" + c.host + c.prefix + path)
	if err != nil || u.Scheme != c.scheme || u.Host != c.host || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return nil, false
	}
	return u, true
}

var _ fmt.Stringer = (*Client)(nil)
