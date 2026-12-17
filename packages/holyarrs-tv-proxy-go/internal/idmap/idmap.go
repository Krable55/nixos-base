// Package idmap is the proxy's process-local map from opaque TV handles (dl-, rl-, op-) to typed
// upstream ids. A handle is the kind's prefix plus 16 hex digits of an HMAC, under a key drawn at
// New, of the kind, the upstream id and the scope the id was listed under, so it carries nothing
// from upstream and changes at every proxy start. Entries live for a fixed TTL from their last Put
// and the map holds at most a fixed number, dropping the least recently put first.
//
// It does no I/O beyond reading its key, starts no goroutines and reads time only from the
// injected monotonic clock.
package idmap

import (
	"container/list"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// Kind is the type of upstream id a handle stands for.
type Kind uint8

const (
	Download Kind = iota + 1 // dl-: upstream download id
	Release                  // rl-: upstream release id
	Option                   // op-: upstream library folder or pick-rules id
)

func (k Kind) prefix() string {
	switch k {
	case Download:
		return "dl-"
	case Release:
		return "rl-"
	case Option:
		return "op-"
	}
	return ""
}

const (
	// DefaultTTL is an entry's life when Config.TTL is zero.
	DefaultTTL = time.Hour
	// DefaultMax bounds entries when Config.Max is zero.
	DefaultMax = 4096
	// MaxScope is the longest scope accepted, in bytes.
	MaxScope = 128

	hexLen    = 16
	handleLen = 3 + hexLen
	keyBytes  = 32
)

var (
	// ErrMalformed is a handle that does not have its kind's exact shape (400 bad_request).
	ErrMalformed = errors.New("idmap: malformed handle")
	// ErrGone is a well-formed handle that is unknown, expired or used outside its scope (410 gone).
	ErrGone = errors.New("idmap: unknown or expired handle")
	// ErrInvalid is a target that cannot be mapped: unknown kind, id not positive, scope too long.
	ErrInvalid = errors.New("idmap: invalid target")
	// ErrCollision means a different live target already holds the handle; nothing changed.
	ErrCollision = errors.New("idmap: handle collision")
	// ErrEntropy means the key could not be read.
	ErrEntropy = errors.New("idmap: entropy source failed")
)

// Target is a typed upstream id and the scope it is bound to (a release's listing scope, an
// option's title kind and row). It redacts itself when formatted.
type Target struct {
	Kind  Kind
	ID    int64
	Scope string
}

// Format keeps the upstream id and scope out of any formatted output.
func (Target) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "idmap.Target{redacted}") }

// Config injects everything the map would otherwise take from the process.
type Config struct {
	Now  func() time.Duration // monotonic clock; required
	Rand io.Reader            // key source; nil means crypto/rand.Reader
	TTL  time.Duration        // 0 means DefaultTTL
	Max  int                  // 0 means DefaultMax
}

type entry struct {
	handle   string
	target   Target
	deadline time.Duration
}

// Map is safe for concurrent use.
type Map struct {
	now func() time.Duration
	key [keyBytes]byte
	ttl time.Duration
	max int

	mu    sync.Mutex
	byKey map[string]*list.Element
	order *list.List // of *entry, least recently put (and so soonest to expire) first
}

// digest is a variable so a test can force a collision.
var digest = func(key []byte, t Target) [8]byte {
	m := hmac.New(sha256.New, key)
	var b [9]byte
	b[0] = byte(t.Kind)
	for i := range 8 {
		b[1+i] = byte(uint64(t.ID) >> (56 - 8*i))
	}
	m.Write(b[:])
	m.Write([]byte(t.Scope))
	var out [8]byte
	copy(out[:], m.Sum(nil))
	return out
}

// New returns an empty map with a fresh key read from Config.Rand.
func New(c Config) (*Map, error) {
	if c.Now == nil {
		return nil, errors.New("idmap: Now clock is required")
	}
	if c.TTL < 0 || c.Max < 0 {
		return nil, errors.New("idmap: negative bound")
	}
	m := &Map{now: c.Now, ttl: c.TTL, max: c.Max, byKey: map[string]*list.Element{}, order: list.New()}
	if m.ttl == 0 {
		m.ttl = DefaultTTL
	}
	if m.max == 0 {
		m.max = DefaultMax
	}
	r := c.Rand
	if r == nil {
		r = rand.Reader
	}
	if _, err := io.ReadFull(r, m.key[:]); err != nil {
		return nil, ErrEntropy
	}
	return m, nil
}

// sweep drops expired entries from the front. Lock held.
func (m *Map) sweep(now time.Duration) {
	for e := m.order.Front(); e != nil; e = m.order.Front() {
		en := e.Value.(*entry)
		if now < en.deadline {
			return
		}
		m.remove(e)
	}
}

func (m *Map) remove(e *list.Element) {
	en := m.order.Remove(e).(*entry)
	delete(m.byKey, en.handle)
}

// Put returns t's handle and keeps t for TTL from now, refreshing it if already held.
func (m *Map) Put(t Target) (string, error) {
	if t.Kind.prefix() == "" || t.ID <= 0 || len(t.Scope) > MaxScope {
		return "", ErrInvalid
	}
	d := digest(m.key[:], t)
	h := t.Kind.prefix() + hex.EncodeToString(d[:])
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.sweep(now)
	if e, ok := m.byKey[h]; ok {
		en := e.Value.(*entry)
		if en.target != t {
			return "", ErrCollision
		}
		en.deadline = now + m.ttl
		m.order.MoveToBack(e)
		return h, nil
	}
	for m.order.Len() >= m.max {
		m.remove(m.order.Front())
	}
	m.byKey[h] = m.order.PushBack(&entry{handle: h, target: t, deadline: now + m.ttl})
	return h, nil
}

func wellFormed(h string, k Kind) bool {
	p := k.prefix()
	if p == "" || len(h) != handleLen || h[:3] != p {
		return false
	}
	for i := 3; i < handleLen; i++ {
		c := h[i]
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}

// Resolve returns the target behind h, which must be a live handle of kind k listed under scope.
func (m *Map) Resolve(h string, k Kind, scope string) (Target, error) {
	t, err := m.lookup(h, k)
	if err != nil {
		return Target{}, err
	}
	if t.Scope != scope {
		return Target{}, ErrGone
	}
	return t, nil
}

// ResolveAny returns the target behind h, which must be a live handle of kind k, with the Scope it
// was bound to at Put. It checks everything Resolve does except the scope, which it reports
// instead: a caller whose request names no scope (a write body carrying only a handle) must
// validate and act on the returned Scope, never on one the client sends. Like Resolve it neither
// refreshes the entry's expiry nor changes eviction order.
func (m *Map) ResolveAny(h string, k Kind) (Target, error) { return m.lookup(h, k) }

// lookup is the live target of kind k behind the well-formed handle h, whatever its scope.
func (m *Map) lookup(h string, k Kind) (Target, error) {
	if !wellFormed(h, k) {
		return Target{}, ErrMalformed
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweep(m.now())
	e, ok := m.byKey[h]
	if !ok {
		return Target{}, ErrGone
	}
	en := e.Value.(*entry)
	if en.target.Kind != k {
		return Target{}, ErrGone
	}
	return en.target, nil
}

// Len is the number of live entries.
func (m *Map) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweep(m.now())
	return m.order.Len()
}
