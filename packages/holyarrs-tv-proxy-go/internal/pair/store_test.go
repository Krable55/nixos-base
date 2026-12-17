package pair

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	userCodeRE = regexp.MustCompile(`^[BCDFGHJKLMNPQRSTVWXZ]{8}$`)
	b64RE      = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
)

func TestNewRequiresClock(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("New without a clock succeeded")
	}
}

func TestStartIssuesContractShapedCodes(t *testing.T) {
	c := newClock()
	s := newStore(t, c, nil)
	st, err := s.Start()
	if err != nil {
		t.Fatal(err)
	}
	if !userCodeRE.MatchString(st.UserCode) {
		t.Errorf("user code %q does not match contract", st.UserCode)
	}
	if !b64RE.MatchString(st.DeviceCode) {
		t.Errorf("device code %q does not match contract", st.DeviceCode)
	}
	st2, err := s.Start()
	if err != nil {
		t.Fatal(err)
	}
	if st2.DeviceCode == st.DeviceCode || st2.UserCode == st.UserCode {
		t.Error("second start reused codes")
	}
}

func TestUserCodeRejectionSamplingSkipsBiasedBytes(t *testing.T) {
	// Bytes 240..255 would bias the 20-letter alphabet and must be skipped.
	if got := userCodeFrom([]byte{255, 240, 0, 1, 2, 3, 4, 5, 6, 19, 20, 39}); got != "BCDFGHJZ" {
		t.Fatalf("userCodeFrom = %q, want BCDFGHJZ", got)
	}
	if got := userCodeFrom([]byte{0, 1, 2, 250, 251, 252, 253, 254, 255, 3}); got != "" {
		t.Fatalf("short input gave %q, want empty", got)
	}
}

func TestPollPacingAndPending(t *testing.T) {
	c := newClock()
	s := newStore(t, c, nil)
	st, _ := s.Start()
	if got := s.Poll(st.DeviceCode); got != SlowDown {
		t.Fatalf("immediate poll = %v, want slow_down", got)
	}
	c.Advance(Interval)
	if got := s.Poll(st.DeviceCode); got != Pending {
		t.Fatalf("paced poll = %v, want pending", got)
	}
	c.Advance(Interval - time.Millisecond)
	if got := s.Poll(st.DeviceCode); got != SlowDown {
		t.Fatalf("early poll = %v, want slow_down", got)
	}
	c.Advance(Interval)
	if got := s.Poll(st.DeviceCode); got != Pending {
		t.Fatalf("poll after slow_down = %v, want pending", got)
	}
}

func TestStatusStrings(t *testing.T) {
	want := map[Status]string{Pending: "pending", SlowDown: "slow_down", Denied: "denied", Expired: "expired", Approved: "approved"}
	for st, w := range want {
		if st.String() != w {
			t.Errorf("%d.String() = %q, want %q", st, st.String(), w)
		}
	}
}

func TestApproveThenConsumeExactlyOnce(t *testing.T) {
	c := newClock()
	s := newStore(t, c, nil)
	st, _ := s.Start()
	n, err := s.Nonce(st.UserCode)
	if err != nil || !b64RE.MatchString(n) {
		t.Fatalf("nonce %q err %v", n, err)
	}
	if err := s.Decide(st.UserCode, n, true); err != nil {
		t.Fatal(err)
	}
	if s.Len() != 0 {
		t.Fatal("a token went live before the device consumed it")
	}
	c.Advance(Interval)
	if got := s.Poll(st.DeviceCode); got != Approved {
		t.Fatalf("poll = %v, want approved", got)
	}
	tok, ok := s.Consume(st.DeviceCode)
	if !ok || !b64RE.MatchString(tok) {
		t.Fatalf("consume = %q %v", tok, ok)
	}
	if !s.Valid(tok) || s.Len() != 1 {
		t.Fatal("consumed token is not live")
	}
	if again, ok := s.Consume(st.DeviceCode); ok || again != "" {
		t.Fatal("second consume returned a token")
	}
	c.Advance(Interval)
	if got := s.Poll(st.DeviceCode); got != Expired {
		t.Fatalf("poll after consume = %v, want expired", got)
	}
}

func TestConsumeRefusedUnlessApproved(t *testing.T) {
	c := newClock()
	s := newStore(t, c, nil)
	st, _ := s.Start()
	if tok, ok := s.Consume(st.DeviceCode); ok || tok != "" {
		t.Fatal("consume of a pending code returned a token")
	}
	if tok, ok := s.Consume("Zm9vYmFyLWRldmljZS1jb2RlLWV4YW1wbGUtMDEyMzQ"); ok || tok != "" {
		t.Fatal("consume of an unknown code returned a token")
	}
	n, _ := s.Nonce(st.UserCode)
	_ = s.Decide(st.UserCode, n, false)
	if tok, ok := s.Consume(st.DeviceCode); ok || tok != "" {
		t.Fatal("consume of a denied code returned a token")
	}
	if s.Len() != 0 {
		t.Fatal("tokens leaked into the store")
	}
}

func TestDeny(t *testing.T) {
	c := newClock()
	s := newStore(t, c, nil)
	st, _ := s.Start()
	n, _ := s.Nonce(st.UserCode)
	if err := s.Decide(st.UserCode, n, false); err != nil {
		t.Fatal(err)
	}
	c.Advance(Interval)
	if got := s.Poll(st.DeviceCode); got != Denied {
		t.Fatalf("poll = %v, want denied", got)
	}
	n2, err := s.Nonce(st.UserCode)
	if err == nil {
		if err := s.Decide(st.UserCode, n2, true); err == nil {
			t.Fatal("a decided code accepted a second decision")
		}
	}
}

func TestDecideRefusalsChangeNothing(t *testing.T) {
	c := newClock()
	s := newStore(t, c, nil)
	st, _ := s.Start()
	n, _ := s.Nonce(st.UserCode)
	bad := []struct{ user, nonce string }{
		{st.UserCode, "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"},
		{st.UserCode, ""},
		{"BBBBBBBB", n},
		{strings.ToLower(st.UserCode), n},
		{st.UserCode, n + "x"},
	}
	for _, b := range bad {
		if err := s.Decide(b.user, b.nonce, true); !errors.Is(err, ErrRefused) {
			t.Errorf("Decide(%q,%q) = %v, want ErrRefused", b.user, b.nonce, err)
		}
	}
	c.Advance(Interval)
	if got := s.Poll(st.DeviceCode); got != Pending {
		t.Fatalf("after refusals poll = %v, want pending", got)
	}
	if err := s.Decide(st.UserCode, n, true); err != nil {
		t.Fatalf("valid nonce refused after bad attempts: %v", err)
	}
	if err := s.Decide(st.UserCode, n, false); !errors.Is(err, ErrRefused) {
		t.Fatal("nonce was reusable")
	}
	c.Advance(Interval)
	if got := s.Poll(st.DeviceCode); got != Approved {
		t.Fatalf("poll = %v, want approved (second decision must not apply)", got)
	}
}

func TestNonceRefusedForUnknownCode(t *testing.T) {
	c := newClock()
	s := newStore(t, c, nil)
	if _, err := s.Nonce("BCDFGHJK"); !errors.Is(err, ErrRefused) {
		t.Fatalf("nonce for unknown code err = %v", err)
	}
	if _, err := s.Nonce("bad"); !errors.Is(err, ErrRefused) {
		t.Fatalf("nonce for malformed code err = %v", err)
	}
}

func TestNoncesAreBoundedPerCode(t *testing.T) {
	c := newClock()
	s := newStore(t, c, nil)
	st, _ := s.Start()
	first, _ := s.Nonce(st.UserCode)
	var last string
	for i := 0; i < maxNonces; i++ {
		last, _ = s.Nonce(st.UserCode)
	}
	if err := s.Decide(st.UserCode, first, true); !errors.Is(err, ErrRefused) {
		t.Fatal("oldest nonce survived past the per-code bound")
	}
	if err := s.Decide(st.UserCode, last, true); err != nil {
		t.Fatalf("newest nonce refused: %v", err)
	}
}

func TestCodeExpiry(t *testing.T) {
	c := newClock()
	s := newStore(t, c, nil)
	st, _ := s.Start()
	n, _ := s.Nonce(st.UserCode)
	c.Advance(CodeLifetime)
	if got := s.Poll(st.DeviceCode); got != Expired {
		t.Fatalf("poll at deadline = %v, want expired", got)
	}
	if err := s.Decide(st.UserCode, n, true); !errors.Is(err, ErrRefused) {
		t.Fatal("expired code accepted a decision")
	}
	if _, err := s.Nonce(st.UserCode); !errors.Is(err, ErrRefused) {
		t.Fatal("expired code issued a nonce")
	}
}

func TestApprovedButUnconsumedExpires(t *testing.T) {
	c := newClock()
	s := newStore(t, c, nil)
	st, _ := s.Start()
	n, _ := s.Nonce(st.UserCode)
	_ = s.Decide(st.UserCode, n, true)
	c.Advance(CodeLifetime)
	if tok, ok := s.Consume(st.DeviceCode); ok || tok != "" {
		t.Fatal("expired approval was consumable")
	}
	if s.Len() != 0 {
		t.Fatal("expired approval produced a live token")
	}
}

func TestStartReplacesPending(t *testing.T) {
	c := newClock()
	s := newStore(t, c, nil)
	old, _ := s.Start()
	oldNonce, _ := s.Nonce(old.UserCode)
	cur, _ := s.Start()
	c.Advance(Interval)
	if got := s.Poll(old.DeviceCode); got != Expired {
		t.Fatalf("replaced device poll = %v, want expired", got)
	}
	if err := s.Decide(old.UserCode, oldNonce, true); !errors.Is(err, ErrRefused) {
		t.Fatal("replaced code accepted a decision")
	}
	if err := s.Decide(cur.UserCode, oldNonce, true); !errors.Is(err, ErrRefused) {
		t.Fatal("nonce bound to the old code worked on the new one")
	}
	if got := s.Poll(cur.DeviceCode); got != Pending {
		t.Fatalf("current poll = %v, want pending", got)
	}
}

func TestUnknownAndMalformedDeviceCodesExpire(t *testing.T) {
	c := newClock()
	s := newStore(t, c, nil)
	for _, d := range []string{"", "x", "Zm9vYmFyLWRldmljZS1jb2RlLWV4YW1wbGUtMDEyMzQ", strings.Repeat("A", 5000)} {
		if got := s.Poll(d); got != Expired {
			t.Errorf("Poll(%.10q) = %v, want expired", d, got)
		}
	}
}

func TestRevoke(t *testing.T) {
	c := newClock()
	s := newStore(t, c, nil)
	a := pairOne(t, s, c)
	b := pairOne(t, s, c)
	if !s.Revoke(a) {
		t.Fatal("revoke of a live token reported false")
	}
	if s.Valid(a) || !s.Valid(b) {
		t.Fatal("revoke affected the wrong token")
	}
	if s.Revoke(a) {
		t.Fatal("second revoke reported true")
	}
	s.RevokeAll()
	if s.Valid(b) || s.Len() != 0 {
		t.Fatal("RevokeAll left a live token")
	}
}

func TestTokenLifetime(t *testing.T) {
	c := newClock()
	s := newStore(t, c, func(cfg *Config) { cfg.TokenLifetime = time.Hour })
	tok := pairOne(t, s, c)
	c.Advance(time.Hour - time.Nanosecond) // lifetime starts at Consume
	if !s.Valid(tok) {
		t.Fatal("token died early")
	}
	c.Advance(time.Nanosecond)
	if s.Valid(tok) {
		t.Fatal("token outlived its lifetime")
	}
	if s.Len() != 0 {
		t.Fatal("expired token still held")
	}
}

func TestTokenStoreIsBounded(t *testing.T) {
	c := newClock()
	s := newStore(t, c, func(cfg *Config) { cfg.MaxTokens = 3 })
	var toks []string
	for i := 0; i < 4; i++ {
		toks = append(toks, pairOne(t, s, c))
	}
	if s.Len() != 3 {
		t.Fatalf("Len = %d, want 3", s.Len())
	}
	if s.Valid(toks[0]) {
		t.Fatal("oldest token survived eviction")
	}
	for _, tk := range toks[1:] {
		if !s.Valid(tk) {
			t.Fatal("a newer token was evicted")
		}
	}
}

func TestDefaultsApplied(t *testing.T) {
	c := newClock()
	s := newStore(t, c, nil)
	var toks []string
	for i := 0; i < DefaultMaxTokens+1; i++ {
		toks = append(toks, pairOne(t, s, c))
	}
	if s.Len() != DefaultMaxTokens {
		t.Fatalf("Len = %d, want %d", s.Len(), DefaultMaxTokens)
	}
	c.Advance(DefaultTokenLifetime)
	if s.Valid(toks[len(toks)-1]) {
		t.Fatal("default lifetime not applied")
	}
}

func TestValidUsesConstantTimeCompareOverEveryEntry(t *testing.T) {
	c := newClock()
	s := newStore(t, c, nil)
	a := pairOne(t, s, c)
	pairOne(t, s, c)
	pairOne(t, s, c)
	var mu sync.Mutex
	calls := 0
	orig := constantTimeEqual
	constantTimeEqual = func(x, y []byte) int {
		mu.Lock()
		calls++
		mu.Unlock()
		return orig(x, y)
	}
	defer func() { constantTimeEqual = orig }()
	if !s.Valid(a) {
		t.Fatal("token invalid")
	}
	if calls != 3 {
		t.Fatalf("constant-time compares = %d, want 3 (no early exit)", calls)
	}
	calls = 0
	if s.Valid("nope") {
		t.Fatal("garbage token valid")
	}
	if calls != 3 {
		t.Fatalf("constant-time compares on miss = %d, want 3", calls)
	}
}

func TestStoreHoldsOnlyDigests(t *testing.T) {
	c := newClock()
	s := newStore(t, c, nil)
	tok := pairOne(t, s, c)
	st, _ := s.Start()
	n, _ := s.Nonce(st.UserCode)
	s.mu.Lock()
	dump := fmt.Sprintf("%#v %+v %#v %x", s.cur, s.tokens, s.tokens, s.key)
	s.mu.Unlock()
	for name, secret := range map[string]string{"token": tok, "device": st.DeviceCode, "user": st.UserCode, "nonce": n} {
		if strings.Contains(dump, secret) {
			t.Errorf("store holds the plaintext %s", name)
		}
	}
}

func TestStartedRedactsWhenFormatted(t *testing.T) {
	c := newClock()
	s := newStore(t, c, nil)
	st, _ := s.Start()
	for _, f := range []string{"%v", "%+v", "%#v", "%s"} {
		out := fmt.Sprintf(f, st)
		if strings.Contains(out, st.DeviceCode) || strings.Contains(out, st.UserCode) {
			t.Errorf("%s leaks codes: %s", f, out)
		}
	}
}

func TestEntropyFailure(t *testing.T) {
	c := newClock()
	r := &failReader{}
	s := newStore(t, c, func(cfg *Config) { cfg.Rand = r })
	st, err := s.Start()
	if err != nil {
		t.Fatal(err)
	}
	n, _ := s.Nonce(st.UserCode)
	r.Arm()
	if _, err := s.Nonce(st.UserCode); !errors.Is(err, ErrEntropy) {
		t.Fatalf("Nonce err = %v, want ErrEntropy", err)
	}
	if err := s.Decide(st.UserCode, n, true); err != nil {
		t.Fatalf("decide needs no entropy: %v", err)
	}
	if _, err := s.Start(); !errors.Is(err, ErrEntropy) {
		t.Fatalf("Start err = %v, want ErrEntropy", err)
	}
	c.Advance(Interval)
	if got := s.Poll(st.DeviceCode); got != Approved {
		t.Fatalf("failed start replaced the pending code: %v", got)
	}
	if tok, ok := s.Consume(st.DeviceCode); ok || tok != "" {
		t.Fatal("consume minted a token without entropy")
	}
	if got := s.Poll(st.DeviceCode); got == Expired {
		t.Fatal("failed consume burned the approval")
	}
	if _, err := New(Config{Now: c.Now, Rand: r}); !errors.Is(err, ErrEntropy) {
		t.Fatalf("New with failing entropy err = %v", err)
	}
}

func TestConcurrentUse(t *testing.T) {
	c := newClock()
	s := newStore(t, c, func(cfg *Config) { cfg.MaxTokens = 8 })
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				st, err := s.Start()
				if err != nil {
					t.Error(err)
					return
				}
				if n, err := s.Nonce(st.UserCode); err == nil {
					_ = s.Decide(st.UserCode, n, i%2 == 0)
				}
				c.Advance(Interval)
				s.Poll(st.DeviceCode)
				if tok, ok := s.Consume(st.DeviceCode); ok {
					s.Valid(tok)
					if i%3 == 0 {
						s.Revoke(tok)
					}
				}
				s.Len()
			}
		}()
	}
	wg.Wait()
	if s.Len() > 8 {
		t.Fatalf("Len = %d exceeds bound", s.Len())
	}
}
