// Package pair is the paired-device token store behind the TV write routes (pairing.v2): the
// device-code flow's start, poll, approve/deny and one-time token hand-off, and the set of live
// pairing tokens that writes are checked against.
//
// It holds no plaintext secret. Tokens, device codes, user codes and nonces are kept only as
// keyed digests under a key drawn at New, so the store is useless after the process ends. It does
// no HTTP, logging, rate limiting or I/O beyond the injected entropy source, and starts no
// goroutines. Time is an injected monotonic clock.
package pair

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// Status is a poll answer.
type Status uint8

const (
	Pending Status = iota + 1
	SlowDown
	Denied
	Expired
	Approved
)

// String is the contract's status word.
func (s Status) String() string {
	switch s {
	case Pending:
		return "pending"
	case SlowDown:
		return "slow_down"
	case Denied:
		return "denied"
	case Expired:
		return "expired"
	case Approved:
		return "approved"
	}
	return "expired"
}

const (
	// CodeLifetime is how long a user code, its device code and its nonces live (expires_in).
	CodeLifetime = 600 * time.Second
	// Interval is the least time between polls of one device code (interval).
	Interval = 5 * time.Second
	// DefaultMaxTokens bounds live tokens when Config.MaxTokens is zero.
	DefaultMaxTokens = 32
	// DefaultTokenLifetime is a token's life when Config.TokenLifetime is zero (gap G-16).
	DefaultTokenLifetime = 30 * 24 * time.Hour

	maxNonces   = 4  // live nonces per pending code; older ones are dropped
	secretBytes = 32 // 256 bits: token, device code, nonce and digest key
	secretLen   = 43 // base64url length of secretBytes without padding
	userCodeLen = 8
	alphabet    = "BCDFGHJKLMNPQRSTVWXZ"
)

var (
	// ErrEntropy means the random source failed; nothing changed.
	ErrEntropy = errors.New("pair: entropy source failed")
	// ErrRefused covers an unknown, expired, replaced or decided code and a wrong nonce. It does
	// not say which, and nothing changed.
	ErrRefused = errors.New("pair: refused")
)

// constantTimeEqual is a variable so a test can observe that comparisons use it.
var constantTimeEqual = subtle.ConstantTimeCompare

// Config injects everything the store would otherwise take from the process.
type Config struct {
	Now           func() time.Duration // monotonic clock; required
	Rand          io.Reader            // nil means crypto/rand.Reader
	MaxTokens     int                  // live-token bound; 0 means DefaultMaxTokens
	TokenLifetime time.Duration        // 0 means DefaultTokenLifetime
}

// Started is what pair/start hands to the TV. It redacts itself when formatted.
type Started struct{ UserCode, DeviceCode string }

// Format keeps the codes out of any formatted output.
func (Started) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "pair.Started{redacted}") }

type digest [sha256.Size]byte

type decision uint8

const (
	undecided decision = iota
	approved
	denied
)

type nonce struct {
	d        digest
	deadline time.Duration
}

// pending is the single in-flight pairing attempt.
type pending struct {
	user, device digest
	deadline     time.Duration
	lastPoll     time.Duration
	decision     decision
	nonces       []nonce // oldest first, at most maxNonces
}

type token struct {
	d        digest
	deadline time.Duration
}

// Store is safe for concurrent use.
type Store struct {
	now      func() time.Duration
	rnd      io.Reader
	key      [secretBytes]byte
	max      int
	lifetime time.Duration

	mu     sync.Mutex
	cur    *pending
	tokens []token // oldest first, at most max
}

// New returns an empty store with a fresh digest key read from Config.Rand.
func New(c Config) (*Store, error) {
	if c.Now == nil {
		return nil, errors.New("pair: Now clock is required")
	}
	if c.MaxTokens < 0 || c.TokenLifetime < 0 {
		return nil, errors.New("pair: negative bound")
	}
	s := &Store{now: c.Now, rnd: c.Rand, max: c.MaxTokens, lifetime: c.TokenLifetime}
	if s.rnd == nil {
		s.rnd = rand.Reader
	}
	if s.max == 0 {
		s.max = DefaultMaxTokens
	}
	if s.lifetime == 0 {
		s.lifetime = DefaultTokenLifetime
	}
	if _, err := io.ReadFull(s.rnd, s.key[:]); err != nil {
		return nil, ErrEntropy
	}
	return s, nil
}

func (s *Store) digest(domain byte, v string) digest {
	m := hmac.New(sha256.New, s.key[:])
	m.Write([]byte{domain})
	m.Write([]byte(v))
	var d digest
	m.Sum(d[:0])
	return d
}

const (
	domToken byte = iota + 1
	domDevice
	domUser
	domNonce
)

func eq(a, b digest) bool { return constantTimeEqual(a[:], b[:]) == 1 }

func (s *Store) secret() (string, error) {
	var raw [secretBytes]byte
	if _, err := io.ReadFull(s.rnd, raw[:]); err != nil {
		return "", ErrEntropy
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

// userCodeFrom maps bytes to an unbiased user code by rejecting bytes 240..255; "" if b runs out.
func userCodeFrom(b []byte) string {
	out := make([]byte, 0, userCodeLen)
	for _, c := range b {
		if c >= 240 {
			continue
		}
		out = append(out, alphabet[int(c)%len(alphabet)])
		if len(out) == userCodeLen {
			return string(out)
		}
	}
	return ""
}

func (s *Store) userCode() (string, error) {
	var buf [32]byte
	for range 4 {
		if _, err := io.ReadFull(s.rnd, buf[:]); err != nil {
			return "", ErrEntropy
		}
		if u := userCodeFrom(buf[:]); u != "" {
			return u, nil
		}
	}
	return "", ErrEntropy
}

// live is the pending attempt if it has not expired; an expired one is dropped. Lock held.
func (s *Store) live(now time.Duration) *pending {
	if s.cur != nil && now >= s.cur.deadline {
		s.cur = nil
	}
	return s.cur
}

// Start begins a pairing attempt and replaces any pending one. On error nothing changed.
func (s *Store) Start() (Started, error) {
	user, err := s.userCode()
	if err != nil {
		return Started{}, err
	}
	device, err := s.secret()
	if err != nil {
		return Started{}, err
	}
	p := &pending{user: s.digest(domUser, user), device: s.digest(domDevice, device)}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	p.deadline, p.lastPoll = now+CodeLifetime, now
	s.cur = p
	return Started{UserCode: user, DeviceCode: device}, nil
}

// byDevice is the live attempt whose device code is device. Lock held.
func (s *Store) byDevice(device string, now time.Duration) *pending {
	if len(device) != secretLen {
		return nil
	}
	p := s.live(now)
	if p == nil || !eq(p.device, s.digest(domDevice, device)) {
		return nil
	}
	return p
}

// byUser is the live attempt whose user code is user. Lock held.
func (s *Store) byUser(user string, now time.Duration) *pending {
	if len(user) != userCodeLen {
		return nil
	}
	p := s.live(now)
	if p == nil || !eq(p.user, s.digest(domUser, user)) {
		return nil
	}
	return p
}

// Poll answers the TV. It never returns a token: on Approved, call Consume.
func (s *Store) Poll(device string) Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	p := s.byDevice(device, now)
	if p == nil {
		return Expired
	}
	early := now-p.lastPoll < Interval
	p.lastPoll = now
	switch {
	case early:
		return SlowDown
	case p.decision == approved:
		return Approved
	case p.decision == denied:
		return Denied
	}
	return Pending
}

// Consume hands the approved device its token exactly once: the token is minted here, only its
// digest is kept, and the attempt ends. Anything but a live approved device code gets "", false
// and changes nothing.
func (s *Store) Consume(device string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	p := s.byDevice(device, now)
	if p == nil || p.decision != approved {
		return "", false
	}
	tok, err := s.secret()
	if err != nil {
		return "", false
	}
	s.sweep(now)
	if len(s.tokens) >= s.max {
		s.tokens = append(s.tokens[:0], s.tokens[len(s.tokens)-s.max+1:]...)
	}
	s.tokens = append(s.tokens, token{d: s.digest(domToken, tok), deadline: now + s.lifetime})
	s.cur = nil
	return tok, true
}

// Nonce issues a single-use approval-form nonce bound to the live, undecided user code.
func (s *Store) Nonce(user string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	p := s.byUser(user, now)
	if p == nil || p.decision != undecided {
		return "", ErrRefused
	}
	n, err := s.secret()
	if err != nil {
		return "", err
	}
	if len(p.nonces) >= maxNonces {
		p.nonces = append(p.nonces[:0], p.nonces[len(p.nonces)-maxNonces+1:]...)
	}
	p.nonces = append(p.nonces, nonce{d: s.digest(domNonce, n), deadline: now + CodeLifetime})
	return n, nil
}

// Decide records the phone's approve or deny for user, spending nonce. Any refusal changes nothing.
func (s *Store) Decide(user, n string, approve bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	p := s.byUser(user, now)
	if p == nil || p.decision != undecided || len(n) != secretLen {
		return ErrRefused
	}
	want := s.digest(domNonce, n)
	hit := -1
	for i, x := range p.nonces {
		if eq(x.d, want) && now < x.deadline {
			hit = i
		}
	}
	if hit < 0 {
		return ErrRefused
	}
	p.nonces = nil // every nonce for this code is spent once it is decided
	if approve {
		p.decision = approved
	} else {
		p.decision = denied
	}
	return nil
}

// sweep drops expired tokens. Lock held.
func (s *Store) sweep(now time.Duration) {
	kept := s.tokens[:0]
	for _, t := range s.tokens {
		if now < t.deadline {
			kept = append(kept, t)
		}
	}
	clear(s.tokens[len(kept):])
	s.tokens = kept
}

// find is the index of token's digest among live tokens, or -1. It compares every entry in
// constant time with no early exit. Lock held.
func (s *Store) find(tok string) int {
	want := s.digest(domToken, tok)
	hit := -1
	for i, t := range s.tokens {
		if eq(t.d, want) {
			hit = i
		}
	}
	return hit
}

// Valid reports whether tok is a live pairing token.
func (s *Store) Valid(tok string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep(s.now())
	return s.find(tok) >= 0
}

// Revoke forgets tok; it reports whether tok was live.
func (s *Store) Revoke(tok string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep(s.now())
	i := s.find(tok)
	if i < 0 {
		return false
	}
	s.tokens = append(s.tokens[:i], s.tokens[i+1:]...)
	clear(s.tokens[len(s.tokens):cap(s.tokens)])
	return true
}

// RevokeAll forgets every token and any pending attempt.
func (s *Store) RevokeAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.tokens)
	s.tokens = nil
	s.cur = nil
}

// Len is the number of live tokens.
func (s *Store) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep(s.now())
	return len(s.tokens)
}
