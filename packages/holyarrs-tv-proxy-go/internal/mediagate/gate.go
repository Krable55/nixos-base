package mediagate

import (
	"context"
	"sync"
	"time"

	"holyarrs-tv-proxy-go/internal/upstream"
)

const (
	// reprobeEvery is the wait after an Open or Off round, and the longest after a Down one.
	reprobeEvery = 10 * time.Minute
	// retryFirst is the wait after the first Down round; each further one in a row doubles it.
	retryFirst = 15 * time.Second
)

// probeMark marks the context of every upstream call a round makes.
type probeMark struct{}

func markProbe(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, probeMark{}, true)
}

// IsProbe reports whether an upstream call's context belongs to a probe round. A refusal seen on
// such a call is the round's own answer and must not be passed to Refused.
func IsProbe(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(probeMark{}).(bool)
	return v
}

// Gate is the live reading the server asks before every media-server call. It starts closed, is
// replaced whole by each round and closes at once on a refusal. A nil Gate is Off: not configured.
type Gate struct {
	eval     func(context.Context) Reading
	onChange func(Reading)

	mu   sync.Mutex
	now  Reading
	gen  uint64 // bumped by every Refused; a round begun earlier cannot store its answer
	kick chan struct{}
}

// New returns a closed Gate and makes no call: Run does, so nothing waits for the media server.
// client is the MediaServer client, nil if none is configured, and key the function it reads its key
// from. onChange, if not nil, gets each new reading in order; it runs under the Gate's lock, so it
// must not call the Gate.
func New(client *upstream.Client, key func() string, onChange func(Reading)) *Gate {
	g := &Gate{eval: prober{client, key}.round, onChange: onChange, now: closed(ReasonNotProbed), kick: make(chan struct{}, 1)}
	if client == nil || key == nil {
		g.now = closed(ReasonNotConfigured)
	}
	return g
}

// Current is the reading now. It never waits for a round.
func (g *Gate) Current() Reading {
	if g == nil {
		return closed(ReasonNotConfigured)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.now
}

// Refused closes the gate before it returns and queues one round. Call it for any media-server 401
// or 403 that IsProbe does not claim. Refusals while a round is queued add no round.
func (g *Gate) Refused() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.gen++
	g.store(closed(ReasonRefused))
	g.mu.Unlock()
	select {
	case g.kick <- struct{}{}:
	default:
	}
}

// Run makes a round at once, then one after each wait or refusal, until ctx ends; the round in
// flight ends with it. tick starts a wait and returns the channel that ends it: time.After in
// production. Run blocks, so give it its own goroutine, and only one.
func (g *Gate) Run(ctx context.Context, tick func(time.Duration) <-chan time.Time) {
	if g == nil {
		return
	}
	retry := retryFirst
	for ctx.Err() == nil {
		wait := reprobeEvery
		if g.round(ctx) == Down {
			wait, retry = retry, min(2*retry, reprobeEvery)
		} else {
			retry = retryFirst
		}
		select {
		case <-ctx.Done():
		case <-tick(wait):
		case <-g.kick:
		}
	}
}

// round makes one round, stores its reading unless a refusal came in meanwhile, and returns its State.
func (g *Gate) round(ctx context.Context) State {
	g.mu.Lock()
	gen := g.gen
	g.mu.Unlock()
	r := g.safeEval(ctx)
	g.mu.Lock()
	defer g.mu.Unlock()
	if gen == g.gen { // otherwise the answer may predate the refusal, and the queued round decides
		g.store(r)
	}
	return r.State
}

func (g *Gate) safeEval(ctx context.Context) (r Reading) {
	r = closed(ReasonUnavailable) // kept if eval panics; the panic value is dropped
	defer func() { _ = recover() }()
	return g.eval(ctx)
}

// store sets the reading under g.mu and reports a change to onChange.
func (g *Gate) store(r Reading) {
	same := g.now == r
	g.now = r
	if !same && g.onChange != nil {
		g.onChange(r)
	}
}
