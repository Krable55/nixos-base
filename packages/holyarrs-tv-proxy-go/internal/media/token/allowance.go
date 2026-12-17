package token

import "sync"

// AllowanceCap is the most upstream bytes one token may receive across all its responses.
const AllowanceCap int64 = 256 << 20

// Allowance is the byte budget one token shares among its responses. It is safe for concurrent
// use and stays valid after its token is revoked: revocation stops new use, it never corrupts a
// grant already made.
type Allowance struct {
	mu   sync.Mutex
	left int64
}

// NewAllowance returns a full budget.
func NewAllowance() *Allowance { return &Allowance{left: AllowanceCap} }

// Take grants min(wanted, left) bytes and deducts them. A negative want grants nothing.
func (a *Allowance) Take(wanted int64) int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	if wanted < 0 {
		wanted = 0
	}
	granted := min(wanted, a.left)
	a.left -= granted
	return granted
}

// Refund returns granted-but-unused bytes. A negative refund is ignored and the budget never
// grows past AllowanceCap.
func (a *Allowance) Refund(unused int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if unused < 0 {
		return
	}
	a.left += min(unused, AllowanceCap-a.left)
}

// Left is the bytes still available.
func (a *Allowance) Left() int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.left
}
