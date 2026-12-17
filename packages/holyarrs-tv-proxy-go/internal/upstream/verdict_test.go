package upstream

import (
	"errors"
	"fmt"
	"testing"

	"holyarrs-tv-proxy-go/internal/cache"
)

// Port of Catalog.settle: a refused key evicts; every other upstream failure serves stale.
func TestErrorKindsMapToCacheVerdicts(t *testing.T) {
	want := map[Kind]cache.Verdict{
		KindAuth: cache.Revoke, KindRateLimited: cache.Fallback, KindTimeout: cache.Fallback,
		KindUnavailable: cache.Fallback, KindNotFound: cache.Fallback, // a missing catalogue endpoint is an outage
	}
	for kind, v := range want {
		var err error = &Error{Kind: kind}
		var vd cache.Verdicted
		if !errors.As(fmt.Errorf("wrapped: %w", err), &vd) || vd.CacheVerdict() != v {
			t.Errorf("%s -> %v, want %v", kind, vd, v)
		}
	}
}

func TestUnknownKindIsAnOutageNotABug(t *testing.T) {
	if (&Error{Kind: "weird"}).CacheVerdict() != cache.Fallback {
		t.Fatal("unknown kinds must serve stale rather than error out")
	}
}
