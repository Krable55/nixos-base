package idmap

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Duration
}

func (c *fakeClock) Now() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now += d
}

type seqReader struct {
	mu sync.Mutex
	n  byte
}

func (r *seqReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range p {
		r.n++
		p[i] = r.n
	}
	return len(p), nil
}

type badReader struct{}

func (badReader) Read([]byte) (int, error) { return 0, errors.New("no entropy") }

func newMap(t *testing.T, c *fakeClock, mod func(*Config)) *Map {
	t.Helper()
	cfg := Config{Now: c.Now, Rand: &seqReader{}}
	if mod != nil {
		mod(&cfg)
	}
	m, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

var handleRE = map[Kind]*regexp.Regexp{
	Download: regexp.MustCompile(`^dl-[0-9a-f]{16}$`),
	Release:  regexp.MustCompile(`^rl-[0-9a-f]{16}$`),
	Option:   regexp.MustCompile(`^op-[0-9a-f]{16}$`),
}

func TestNewValidates(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("New without a clock succeeded")
	}
	if _, err := New(Config{Now: (&fakeClock{}).Now, Rand: badReader{}}); !errors.Is(err, ErrEntropy) {
		t.Fatalf("New with failing entropy err = %v", err)
	}
}

func TestPutResolveRoundTripPerKind(t *testing.T) {
	c := &fakeClock{}
	m := newMap(t, c, nil)
	for _, k := range []Kind{Download, Release, Option} {
		want := Target{Kind: k, ID: 4242, Scope: "movie:7"}
		h, err := m.Put(want)
		if err != nil {
			t.Fatal(err)
		}
		if !handleRE[k].MatchString(h) {
			t.Fatalf("kind %d handle %q has wrong shape", k, h)
		}
		got, err := m.Resolve(h, k, "movie:7")
		if err != nil || got != want {
			t.Fatalf("Resolve = %+v %v, want %+v", got, err, want)
		}
	}
}

func TestHandlesAreStableWithinAMapAndKeyedPerMap(t *testing.T) {
	c := &fakeClock{}
	m := newMap(t, c, nil)
	tg := Target{Kind: Release, ID: 99, Scope: "show:3/season/1"}
	a, _ := m.Put(tg)
	b, _ := m.Put(tg)
	if a != b {
		t.Fatal("same target got different handles in one map")
	}
	other, _ := m.Put(Target{Kind: Release, ID: 99, Scope: "show:3/season/2"})
	if other == a {
		t.Fatal("scope is not part of the handle")
	}
	m2, err := New(Config{Now: c.Now, Rand: strings.NewReader(strings.Repeat("\xa5", 64))})
	if err != nil {
		t.Fatal(err)
	}
	c2, _ := m2.Put(tg)
	if c2 == a {
		t.Fatal("handles are not keyed per map")
	}
}

func TestHandleDoesNotEmbedSourceID(t *testing.T) {
	c := &fakeClock{}
	m := newMap(t, c, nil)
	id := int64(123456789012)
	h, _ := m.Put(Target{Kind: Download, ID: id, Scope: ""})
	for _, enc := range []string{fmt.Sprint(id), fmt.Sprintf("%x", id), fmt.Sprintf("%016x", id)} {
		if strings.Contains(h, enc) {
			t.Fatalf("handle %q embeds %q", h, enc)
		}
	}
}

func TestResolveRejectsMalformedAndWrongPrefix(t *testing.T) {
	c := &fakeClock{}
	m := newMap(t, c, nil)
	h, _ := m.Put(Target{Kind: Download, ID: 1})
	if !handleRE[Download].MatchString(h) {
		t.Fatalf("Put gave %q", h)
	}
	bad := []string{
		"", "dl-", "dl-0123", h + "0", strings.ToUpper(h), "DL-" + h[3:], "xx-" + h[3:], h[3:],
		"dl-0123456789abcdeg", "dl-0123456789ABCDEF", "dl_0123456789abcdef", " " + h,
	}
	for _, b := range bad {
		if _, err := m.Resolve(b, Download, ""); !errors.Is(err, ErrMalformed) {
			t.Errorf("Resolve(%q) err = %v, want ErrMalformed", b, err)
		}
	}
	for _, k := range []Kind{Release, Option} {
		if _, err := m.Resolve(h, k, ""); !errors.Is(err, ErrMalformed) {
			t.Errorf("dl- handle as kind %d err = %v, want ErrMalformed", k, err)
		}
	}
	if _, err := m.Resolve(h, Kind(0), ""); !errors.Is(err, ErrMalformed) {
		t.Errorf("unknown kind err = %v", err)
	}
}

func TestResolveUnknownExpiredAndWrongScopeAreGone(t *testing.T) {
	c := &fakeClock{}
	m := newMap(t, c, func(cfg *Config) { cfg.TTL = time.Minute })
	if _, err := m.Resolve("dl-0123456789abcdef", Download, ""); !errors.Is(err, ErrGone) {
		t.Fatalf("unknown err = %v, want ErrGone", err)
	}
	h, _ := m.Put(Target{Kind: Option, ID: 5, Scope: "movie:1/folder"})
	if _, err := m.Resolve(h, Option, "show:1/folder"); !errors.Is(err, ErrGone) {
		t.Fatalf("wrong scope err = %v, want ErrGone", err)
	}
	c.Advance(time.Minute - time.Nanosecond)
	if _, err := m.Resolve(h, Option, "movie:1/folder"); err != nil {
		t.Fatalf("live handle err = %v", err)
	}
	c.Advance(time.Nanosecond)
	if _, err := m.Resolve(h, Option, "movie:1/folder"); !errors.Is(err, ErrGone) {
		t.Fatalf("expired err = %v, want ErrGone", err)
	}
}

func TestPutRefreshesExpiry(t *testing.T) {
	c := &fakeClock{}
	m := newMap(t, c, func(cfg *Config) { cfg.TTL = time.Minute })
	tg := Target{Kind: Download, ID: 8}
	h, _ := m.Put(tg)
	c.Advance(50 * time.Second)
	if h2, _ := m.Put(tg); h2 != h {
		t.Fatal("refresh changed the handle")
	}
	c.Advance(50 * time.Second)
	if _, err := m.Resolve(h, Download, ""); err != nil {
		t.Fatalf("refreshed handle err = %v", err)
	}
}

func TestBoundedWithLeastRecentlyPutEvicted(t *testing.T) {
	c := &fakeClock{}
	m := newMap(t, c, func(cfg *Config) { cfg.Max = 3 })
	var hs []string
	for i := int64(1); i <= 3; i++ {
		h, _ := m.Put(Target{Kind: Download, ID: i})
		hs = append(hs, h)
	}
	m.Put(Target{Kind: Download, ID: 1}) // refresh 1: 2 is now oldest
	h4, _ := m.Put(Target{Kind: Download, ID: 4})
	if m.Len() != 3 {
		t.Fatalf("Len = %d, want 3", m.Len())
	}
	if _, err := m.Resolve(hs[1], Download, ""); !errors.Is(err, ErrGone) {
		t.Fatal("least recently put entry survived")
	}
	for _, h := range []string{hs[0], hs[2], h4} {
		if _, err := m.Resolve(h, Download, ""); err != nil {
			t.Fatalf("%s evicted wrongly: %v", h, err)
		}
	}
}

func TestExpiredEntriesAreSweptOnPut(t *testing.T) {
	c := &fakeClock{}
	m := newMap(t, c, func(cfg *Config) { cfg.TTL = time.Minute })
	for i := int64(1); i <= 10; i++ {
		m.Put(Target{Kind: Release, ID: i, Scope: "movie:1"})
	}
	c.Advance(time.Minute)
	m.Put(Target{Kind: Release, ID: 11, Scope: "movie:1"})
	if m.Len() != 1 {
		t.Fatalf("Len = %d after sweep, want 1", m.Len())
	}
}

func TestDefaults(t *testing.T) {
	c := &fakeClock{}
	m := newMap(t, c, nil)
	h, _ := m.Put(Target{Kind: Download, ID: 1})
	c.Advance(DefaultTTL - time.Nanosecond)
	if _, err := m.Resolve(h, Download, ""); err != nil {
		t.Fatal("default TTL too short")
	}
	c.Advance(time.Nanosecond)
	if _, err := m.Resolve(h, Download, ""); !errors.Is(err, ErrGone) {
		t.Fatal("default TTL not applied")
	}
	for i := int64(1); i <= DefaultMax+5; i++ {
		m.Put(Target{Kind: Download, ID: i})
	}
	if m.Len() != DefaultMax {
		t.Fatalf("Len = %d, want %d", m.Len(), DefaultMax)
	}
}

func TestPutRejectsInvalidTargets(t *testing.T) {
	c := &fakeClock{}
	m := newMap(t, c, nil)
	bad := []Target{
		{Kind: 0, ID: 1},
		{Kind: 9, ID: 1},
		{Kind: Download, ID: 0},
		{Kind: Download, ID: -3},
		{Kind: Release, ID: 1, Scope: strings.Repeat("s", MaxScope+1)},
	}
	for _, b := range bad {
		if h, err := m.Put(b); !errors.Is(err, ErrInvalid) || h != "" {
			t.Errorf("Put(kind %d) = %q %v, want ErrInvalid", b.Kind, h, err)
		}
	}
	if m.Len() != 0 {
		t.Fatal("invalid targets were stored")
	}
	if _, err := m.Put(Target{Kind: Release, ID: 1, Scope: strings.Repeat("s", MaxScope)}); err != nil {
		t.Fatalf("scope at the limit refused: %v", err)
	}
}

func TestCollisionNeverRebindsAHandle(t *testing.T) {
	c := &fakeClock{}
	m := newMap(t, c, nil)
	orig := digest
	digest = func([]byte, Target) [8]byte { return [8]byte{1, 2, 3, 4, 5, 6, 7, 8} }
	defer func() { digest = orig }()
	first := Target{Kind: Download, ID: 1}
	h, err := m.Put(first)
	if err != nil {
		t.Fatal(err)
	}
	if h2, err := m.Put(Target{Kind: Download, ID: 2}); !errors.Is(err, ErrCollision) || h2 != "" {
		t.Fatalf("colliding put = %q %v, want ErrCollision", h2, err)
	}
	if got, err := m.Resolve(h, Download, ""); err != nil || got != first {
		t.Fatal("collision rebound the existing handle")
	}
}

func TestTargetAndErrorsNeverFormatSourceIDs(t *testing.T) {
	c := &fakeClock{}
	m := newMap(t, c, nil)
	tg := Target{Kind: Download, ID: 987654321, Scope: "secret-scope"}
	for _, f := range []string{"%v", "%+v", "%#v", "%s", "%d"} {
		out := fmt.Sprintf(f, tg)
		if strings.Contains(out, "987654321") || strings.Contains(out, "secret-scope") {
			t.Errorf("%s leaks: %s", f, out)
		}
	}
	h, _ := m.Put(tg)
	if !handleRE[Download].MatchString(h) {
		t.Fatalf("Put gave %q", h)
	}
	_, e1 := m.Resolve(h, Download, "other")
	_, e2 := m.Resolve(h, Release, "")
	_, e3 := m.Put(Target{Kind: Download, ID: -987654321})
	for _, e := range []error{e1, e2, e3} {
		if e == nil || strings.Contains(e.Error(), "987654321") || strings.Contains(e.Error(), h[3:]) {
			t.Errorf("error leaks or is nil: %v", e)
		}
	}
}

func TestPutEntropyIndependent(t *testing.T) {
	// Handles come from the key read at New; Put never needs fresh entropy.
	c := &fakeClock{}
	r := &armReader{}
	m := newMap(t, c, func(cfg *Config) { cfg.Rand = r })
	r.fail = true
	if _, err := m.Put(Target{Kind: Download, ID: 1}); err != nil {
		t.Fatalf("Put needed entropy: %v", err)
	}
}

type armReader struct {
	seqReader
	fail bool
}

func (r *armReader) Read(p []byte) (int, error) {
	if r.fail {
		return 0, errors.New("no entropy")
	}
	return r.seqReader.Read(p)
}

func TestConcurrentUse(t *testing.T) {
	c := &fakeClock{}
	m := newMap(t, c, func(cfg *Config) { cfg.Max = 64; cfg.TTL = time.Second })
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := int64(1); i <= 300; i++ {
				k := Kind(1 + (i+int64(g))%3)
				tg := Target{Kind: k, ID: i, Scope: "movie:1"}
				h, err := m.Put(tg)
				if err != nil {
					t.Error(err)
					return
				}
				if got, err := m.Resolve(h, k, "movie:1"); err == nil && got != tg {
					t.Errorf("resolved %+v, want %+v", got, tg)
				}
				if i%50 == 0 {
					c.Advance(300 * time.Millisecond)
				}
				m.Len()
			}
		}(g)
	}
	wg.Wait()
	if m.Len() > 64 {
		t.Fatalf("Len = %d exceeds bound", m.Len())
	}
}
