// Package token is the opaque media-token and session lifecycle: issue, look up, reuse, expire
// and revoke the short-lived local tokens that stand in for private upstream media URLs. It does
// no DNS, HTTP or relaying, and starts no goroutines.
package token

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"sync"
	"time"
)

const (
	// Lifetime caps how long a token lives.
	Lifetime = 20 * time.Minute
	// Margin is how long before the upstream URL's expiry a token dies.
	Margin = 10 * time.Minute
	// Shortest is the soonest an upstream expiry may be and still be accepted.
	Shortest = 11 * time.Minute
	// Reusable is the least remaining life a held token needs to be handed out again.
	Reusable = 30 * time.Second

	tokenBytes = 24
)

// ErrClosed means the table was closed and issues no more tokens.
var ErrClosed = errors.New("token: table closed")

// ErrEntropy means the random source failed; no token was issued and nothing changed.
var ErrEntropy = errors.New("token: entropy source failed")

// Error is a refusal the caller maps to an HTTP status: 404 (no preview) or 503 (cannot resolve).
// It carries nothing from upstream.
type Error struct{ Status int }

func (e *Error) Error() string {
	if e.Status == 404 {
		return "token: no preview"
	}
	return "token: preview unavailable"
}

// constantTimeEqual is a variable so a test can observe that lookups use it.
var constantTimeEqual = subtle.ConstantTimeCompare

// Config injects everything the table would otherwise take from the process.
type Config struct {
	Wall func() time.Time     // wall time, for upstream expiry
	Mono func() time.Duration // monotonic time, for lifetimes
	Rand io.Reader            // nil means crypto/rand.Reader
}

// Source is what one upstream answer contributes to a title's record.
type Source struct {
	URL     string // private upstream MP4 URL, empty if none
	Audio   bool
	Expires time.Time // upstream expiry
	HLS     any       // caller's HLS state, nil if none
}

// Table holds the tokens. It is safe for concurrent use.
type Table struct {
	wall func() time.Time
	mono func() time.Duration
	rnd  io.Reader

	mu      sync.Mutex
	tickets uint64
	cur     Entry // the one slot; kept after expiry or revocation for its ticket
	have    bool
	revoked bool // cur was revoked, replaced-in-place or closed
	closed  bool
}

// New returns an empty table.
func New(c Config) (*Table, error) {
	if c.Wall == nil || c.Mono == nil {
		return nil, errors.New("token: Wall and Mono clocks are required")
	}
	r := c.Rand
	if r == nil {
		r = rand.Reader
	}
	return &Table{wall: c.Wall, mono: c.Mono, rnd: r}, nil
}

// Ticket returns the next request order number; take one when a request arrives.
func (t *Table) Ticket() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := t.tickets
	t.tickets++
	return n
}

// Check refuses an upstream expiry sooner than Shortest from now with a 404 Error.
func (t *Table) Check(expires time.Time) error {
	if expires.Before(t.wall().Add(Shortest)) {
		return &Error{Status: 404}
	}
	return nil
}

// Get returns the live entry for token. Expiry is strict: a token is dead at its deadline.
func (t *Table) Get(token string) (Entry, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.have {
		return Entry{}, false
	}
	e := t.cur
	if constantTimeEqual([]byte(e.p().token), []byte(token)) == 1 && !t.revoked && t.mono() < e.p().deadline {
		return e, true
	}
	return Entry{}, false
}

func floorSeconds(d time.Duration) time.Duration {
	f := d / time.Second * time.Second
	if d < f {
		f -= time.Second
	}
	return f
}

// reusable is the held entry if it can still answer for title. The lock is held.
func (t *Table) reusable(title string, now time.Duration) (Entry, bool) {
	if t.have && !t.revoked && t.cur.p().title == title && t.cur.p().deadline-now >= Reusable {
		return t.cur, true
	}
	return Entry{}, false
}

// Reusable is the held entry if it could answer for title now, without changing anything.
func (t *Table) Reusable(title string) (Entry, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.reusable(title, t.mono())
}

// Hold records src for title and returns its entry and whole seconds of life left. A title with
// at least Reusable of life left keeps its token; otherwise a new token replaces whatever was
// held, unless the request was overtaken by a newer one (a 503 Error).
func (t *Table) Hold(ticket uint64, title string, src Source) (Entry, int64, error) {
	if err := t.Check(src.Expires); err != nil {
		return Entry{}, 0, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return Entry{}, 0, ErrClosed
	}
	now, wall := t.mono(), t.wall()
	life := floorSeconds(min(src.Expires.Sub(wall)-Margin, Lifetime))
	held, ok := t.reusable(title, now)
	var e Entry
	switch {
	case ok:
		d := *held.p()
		d.ticket = max(ticket, d.ticket)
		if d.hls == nil {
			d.hls = src.HLS
		}
		if src.URL != "" && d.url == "" {
			d.url, d.audio, d.deadline = src.URL, src.Audio, min(d.deadline, now+life)
		}
		e = newEntry(&d)
	case t.have && ticket < t.cur.p().ticket:
		return Entry{}, 0, &Error{Status: 503}
	default:
		var raw [tokenBytes]byte
		if _, err := io.ReadFull(t.rnd, raw[:]); err != nil {
			return Entry{}, 0, ErrEntropy
		}
		e = newEntry(&record{
			token: base64.RawURLEncoding.EncodeToString(raw[:]), title: title, url: src.URL, audio: src.Audio,
			deadline: now + life, ticket: ticket, allow: NewAllowance(), hls: src.HLS,
			gone: make(chan struct{}),
		})
		t.retire()
		t.revoked = false
	}
	t.cur, t.have = e, true
	return e, int64(floorSeconds(e.p().deadline-now) / time.Second), nil
}

// retire revokes the held entry: it signals Revoked, drops the table's copy of the private
// material and keeps only the ticket. Snapshots already handed out keep their own values. The
// lock is held.
func (t *Table) retire() {
	if !t.have || t.revoked {
		return
	}
	t.revoked = true
	close(t.cur.p().gone)
	d := *t.cur.p() // a fresh record: snapshots already handed out keep theirs
	d.url, d.hls = "", nil
	t.cur = newEntry(&d)
}

// Live reports whether e's token would still be accepted by Get: not expired and not revoked.
// A relay checks it before each chunk so revocation and expiry stop a stream.
func (t *Table) Live(e Entry) bool {
	_, ok := t.Get(e.Token())
	return ok
}

// Revoke kills the token and reports whether it was live. Operations already authorized keep
// their snapshot and allowance; only new use is refused.
func (t *Table) Revoke(token string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.have || constantTimeEqual([]byte(t.cur.p().token), []byte(token)) != 1 {
		return false
	}
	live := !t.revoked && t.mono() < t.cur.p().deadline
	t.retire()
	return live
}

// RevokeAll kills the held token, if any. The table stays usable.
func (t *Table) RevokeAll() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.retire()
}

// Close revokes everything and refuses further Hold calls with ErrClosed. It is idempotent.
func (t *Table) Close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.retire()
	t.closed = true
}
