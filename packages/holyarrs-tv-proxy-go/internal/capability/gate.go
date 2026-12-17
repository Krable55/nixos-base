package capability

import (
	"context"
	"sync"
	"time"
)

// ReprobeEvery is how often a running proxy probes its key again (pairing.v2 Capability).
const ReprobeEvery = 10 * time.Minute

// probeMark marks the context of every upstream call an evaluation round makes.
type probeMark struct{}

// markProbe returns ctx marked as an evaluation round's.
func markProbe(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, probeMark{}, true)
}

// IsProbe reports whether an upstream call's context belongs to an evaluation round. A refusal
// seen on such a call is the round's own answer, never a reason to start another round.
func IsProbe(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(probeMark{}).(bool)
	return v
}

// Gate is the live all-or-nothing reading the server asks on every request. It starts closed,
// is replaced whole by each round, closes at once on an upstream refusal, and fails closed on any
// error. A round is never retried: the next one waits for a tick or a refusal.
type Gate struct {
	eval     func(context.Context) Result
	onChange func(Result)

	mu   sync.Mutex
	res  Result
	gen  uint64 // bumped by every Refused; a round begun earlier cannot store its answer
	kick chan struct{}
}

// NewGate returns a closed Gate (ReasonNotProbed). eval runs one round; onChange, if not nil,
// gets each new reading in order. It runs under the Gate's lock, so it must not call the Gate.
func NewGate(eval func(context.Context) Result, onChange func(Result)) *Gate {
	return &Gate{eval: eval, onChange: onChange, res: deny(ReasonNotProbed), kick: make(chan struct{}, 1)}
}

// Allowed reports whether entry is allowed now. It is the server's Config.Allowed.
func (g *Gate) Allowed(entry string) bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.res.Has(ID(entry))
}

// Current is the reading now.
func (g *Gate) Current() Result {
	if g == nil {
		return deny(ReasonMisconfigured)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.res
}

// Set replaces the reading, as the startup round does.
func (g *Gate) Set(r Result) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.store(r)
}

// Refused closes the gate before it returns and queues one round. Call it for any upstream
// 401 or 403 that IsProbe does not claim. Refusals while a round is queued add no round.
func (g *Gate) Refused() {
	if g == nil {
		return
	}
	r := deny(ReasonUpstreamRefused)
	g.mu.Lock()
	g.gen++
	g.store(r)
	g.mu.Unlock()
	select {
	case g.kick <- struct{}{}:
	default:
	}
}

// Run probes on every tick and after every refusal until ctx ends; the round in flight then
// ends with ctx. Rounds run one at a time.
func (g *Gate) Run(ctx context.Context, tick <-chan time.Time) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
		case <-g.kick:
		}
		if ctx.Err() != nil {
			return
		}
		g.round(ctx)
	}
}

func (g *Gate) round(ctx context.Context) {
	g.mu.Lock()
	gen := g.gen
	g.mu.Unlock()
	r := g.safeEval(ctx)
	g.mu.Lock()
	defer g.mu.Unlock()
	if gen == g.gen { // otherwise a refusal came in meanwhile and the queued round decides
		g.store(r)
	}
}

func (g *Gate) safeEval(ctx context.Context) (r Result) {
	r = deny(ReasonUpstreamUnavailable) // kept if eval panics; the value is never kept
	if g.eval == nil {
		return deny(ReasonMisconfigured)
	}
	defer func() { _ = recover() }()
	return g.eval(ctx)
}

// store sets the reading under g.mu and reports a change to onChange.
func (g *Gate) store(r Result) {
	same := g.res.reason == r.reason && g.res.Allowed() == r.Allowed()
	g.res = r
	if !same && g.onChange != nil {
		g.onChange(r)
	}
}
