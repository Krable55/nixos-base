package idmap

import (
	"errors"
	"testing"
	"time"
)

// ResolveAny returns the stored Target with the scope it was bound to, so a write whose body
// carries only a handle can learn (and must then check) that scope instead of trusting a client.
func TestResolveAnyReturnsBoundScope(t *testing.T) {
	c := &fakeClock{}
	m := newMap(t, c, nil)
	for _, want := range []Target{
		{Kind: Release, ID: 1001, Scope: "movie:438631"},
		{Kind: Release, ID: 1001, Scope: "download/dl-0123456789abcdef"},
		{Kind: Option, ID: 3, Scope: "show/folder"},
		{Kind: Download, ID: 77, Scope: ""},
	} {
		h, err := m.Put(want)
		if err != nil {
			t.Fatal(err)
		}
		got, err := m.ResolveAny(h, want.Kind)
		if err != nil || got != want {
			t.Fatalf("ResolveAny(%s) = %+v, %v; want the stored target", h, got, err)
		}
		// The scoped Resolve is unchanged: the bound scope passes, any other is gone.
		if got, err := m.Resolve(h, want.Kind, want.Scope); err != nil || got != want {
			t.Fatalf("Resolve under the bound scope: %v", err)
		}
		if _, err := m.Resolve(h, want.Kind, want.Scope+"x"); !errors.Is(err, ErrGone) {
			t.Fatalf("Resolve under another scope: %v, want ErrGone", err)
		}
	}
}

func TestResolveAnyRefusesWhatResolveRefuses(t *testing.T) {
	c := &fakeClock{}
	m := newMap(t, c, func(cfg *Config) { cfg.TTL = time.Minute })
	h, err := m.Put(Target{Kind: Release, ID: 9, Scope: "movie:1"})
	if err != nil {
		t.Fatal(err)
	}
	malformed := []struct {
		h string
		k Kind
	}{
		{h, Option},   // right digest, wrong kind: the prefix is checked first
		{h, Download}, //
		{"rl-" + h[3:15], Release},
		{h + "0", Release},
		{"RL-" + h[3:], Release},
		{h[:18] + "G", Release},
		{h[:18] + "A", Release},
		{"", Release},
		{h, Kind(0)},
		{h, Kind(9)},
	}
	for _, c := range malformed {
		if got, err := m.ResolveAny(c.h, c.k); !errors.Is(err, ErrMalformed) || got != (Target{}) {
			t.Errorf("ResolveAny(%q, %d) = %+v, %v; want ErrMalformed", c.h, c.k, got, err)
		}
	}
	// Unknown but well formed.
	if got, err := m.ResolveAny("rl-0000000000000000", Release); !errors.Is(err, ErrGone) || got != (Target{}) {
		t.Fatalf("unknown: %+v %v", got, err)
	}
	// Expired.
	c.Advance(time.Minute)
	if got, err := m.ResolveAny(h, Release); !errors.Is(err, ErrGone) || got != (Target{}) {
		t.Fatalf("expired: %+v %v", got, err)
	}
}

// A stored entry of another kind behind a well-formed handle of the asked kind is gone, never
// returned (defence in depth: the prefix is derived from the kind at Put).
func TestResolveAnyChecksStoredKind(t *testing.T) {
	c := &fakeClock{}
	m := newMap(t, c, nil)
	h, err := m.Put(Target{Kind: Release, ID: 5, Scope: "movie:1"})
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.byKey[h].Value.(*entry).target.Kind = Option
	m.mu.Unlock()
	if got, err := m.ResolveAny(h, Release); !errors.Is(err, ErrGone) || got != (Target{}) {
		t.Fatalf("kind mismatch: %+v %v", got, err)
	}
}

// A collision never rebinds a handle: ResolveAny still returns the first target and scope.
func TestResolveAnyAfterCollision(t *testing.T) {
	c := &fakeClock{}
	m := newMap(t, c, nil)
	orig := digest
	digest = func([]byte, Target) [8]byte { return [8]byte{1, 2, 3, 4, 5, 6, 7, 8} }
	defer func() { digest = orig }()
	first := Target{Kind: Release, ID: 1, Scope: "movie:1"}
	h, err := m.Put(first)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Put(Target{Kind: Release, ID: 2, Scope: "movie:2"}); !errors.Is(err, ErrCollision) {
		t.Fatalf("collision: %v", err)
	}
	if got, err := m.ResolveAny(h, Release); err != nil || got != first {
		t.Fatalf("ResolveAny after collision = %+v, %v", got, err)
	}
}

// ResolveAny is a read: it neither refreshes an entry's expiry nor reorders eviction.
func TestResolveAnyDoesNotRefresh(t *testing.T) {
	c := &fakeClock{}
	m := newMap(t, c, func(cfg *Config) { cfg.TTL = time.Minute })
	h, err := m.Put(Target{Kind: Option, ID: 1, Scope: "movie/rules"})
	if err != nil {
		t.Fatal(err)
	}
	c.Advance(59 * time.Second)
	if _, err := m.ResolveAny(h, Option); err != nil {
		t.Fatal(err)
	}
	c.Advance(time.Second)
	if _, err := m.ResolveAny(h, Option); !errors.Is(err, ErrGone) {
		t.Fatalf("ResolveAny refreshed the entry: %v", err)
	}
}
