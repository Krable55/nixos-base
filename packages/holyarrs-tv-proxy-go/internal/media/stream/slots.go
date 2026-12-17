package stream

import (
	"strings"
	"sync"

	"holyarrs-tv-proxy-go/internal/media/token"
)

// Python's limits on concurrent upstream work.
const (
	Streams   = 2 // MP4 responses at once (Python STREAMS)
	Segments  = 4 // HLS segment responses at once (Python SEGMENTS)
	Manifests = 2 // HLS media playlist fetches at once (Python MANIFESTS)
)

// More admission refusals, before any upstream work.
var (
	ErrBusy  = &Error{reason: "busy", status: 429}  // every slot is taken
	ErrRange = &Error{reason: "range", status: 416} // the TV's Range cannot be forwarded
)

// Slots is a non-blocking bounded semaphore (Python's BoundedSemaphore used with
// acquire(blocking=False)). It is safe for concurrent use; a nil *Slots admits nothing.
type Slots struct {
	mu   sync.Mutex
	size int
	used int
}

// NewSlots returns n free slots.
func NewSlots(n int) *Slots { return &Slots{size: n} }

// TryAcquire takes a slot if one is free. The release func is idempotent: a second call frees
// nothing, so a slot can never be released twice.
func (s *Slots) TryAcquire() (release func(), ok bool) {
	if s == nil {
		return func() {}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.used >= s.size {
		return func() {}, false
	}
	s.used++
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			s.used--
			s.mu.Unlock()
		})
	}, true
}

// InUse is the slots held now.
func (s *Slots) InUse() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.used
}

// Admit is the start of Python's serve(): a spent allowance is refused before a slot is taken,
// then a slot must be free. Both refusals are 429.
func Admit(a *token.Allowance, s *Slots) (release func(), err error) {
	if a == nil || a.Left() == 0 {
		return func() {}, ErrBudget
	}
	release, ok := s.TryAcquire()
	if !ok {
		return release, ErrBusy
	}
	return release, nil
}

// CheckRange is Python's Range rule: no Range header forwards nothing; exactly one value of the
// form bytes=FIRST-[LAST] (1..12 ASCII digits each, LAST >= FIRST) is forwarded verbatim; any
// other Range is 416, before any upstream work.
func CheckRange(values []string) (string, error) {
	if len(values) == 0 {
		return "", nil
	}
	if len(values) != 1 || !strings.HasPrefix(values[0], "bytes=") {
		return "", ErrRange
	}
	from, last, found := strings.Cut(values[0][len("bytes="):], "-")
	first, ok := decimal(from)
	if !found || !ok {
		return "", ErrRange
	}
	if last != "" {
		n, ok := decimal(last)
		if !ok || n < first {
			return "", ErrRange
		}
	}
	return values[0], nil
}
