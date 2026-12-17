package ratelimit

import "sync"

// Slots bounds work in progress without blocking, like the Python proxy's
// BoundedSemaphore taken with blocking=False.
type Slots struct {
	mu   sync.Mutex
	free int
	size int
}

// NewSlots makes n slots; n <= 0 makes none.
func NewSlots(n int) *Slots {
	if n < 0 {
		n = 0
	}
	return &Slots{free: n, size: n}
}

// TryAcquire takes a slot if one is free.
func (s *Slots) TryAcquire() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.free == 0 {
		return false
	}
	s.free--
	return true
}

// Release returns a slot. A release with nothing outstanding is ignored.
func (s *Slots) Release() {
	s.mu.Lock()
	if s.free < s.size {
		s.free++
	}
	s.mu.Unlock()
}

// Refusals counts refused fetches by part name and forgets everything when it
// would grow past its bound, as search.Search.refuse does.
type Refusals struct {
	mu     sync.Mutex
	kept   int
	counts map[string]uint64
}

// NewRefusals bounds the number of distinct names kept.
func NewRefusals(kept int) *Refusals {
	return &Refusals{kept: kept, counts: make(map[string]uint64)}
}

// Add counts one refusal of name.
func (r *Refusals) Add(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.counts) >= r.kept {
		clear(r.counts)
	}
	r.counts[name]++
}

// Count is how many refusals name has had since the last clear.
func (r *Refusals) Count(name string) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.counts[name]
}

// Len is the number of names kept.
func (r *Refusals) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.counts)
}
