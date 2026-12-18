package catalog

import (
	"context"
	"errors"
	"sync"
	"time"

	"holyarrs-tv-proxy-go/internal/cache"
	"holyarrs-tv-proxy-go/internal/upstream"
	"holyarrs-tv-proxy-go/internal/views"
)

// request is the state of one Answer: its detached context, its deadline and what its loaders saw.
type request struct {
	c     *Catalog
	ctx   context.Context
	until time.Duration
	// writeUntil is a write's shared deadline on the monotonic clock (zero for a read).
	writeUntil time.Duration
	// readLimit limits the fetches of readLoader: set for the unauthenticated write-rollout reads,
	// none for a paired write's own prerequisite reads (those have the write limits).
	readLimit limit
	// user is the media-server user a Library request reads for: the gate's when it began.
	user string

	mu     sync.Mutex
	fault  error             // a cache failure that is not an upstream answer: the request is a 500
	before map[string]uint64 // refusal counts of limited parts, when this request first asked for them
	lim    *limiter          // the limiter those counts belong to
	got    map[string]bool   // names a loader delivered to the builder
	denied bool              // the media server refused a call this request waited for
}

func (q *request) delivered(name string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.got[name]
}

func (q *request) deliver(out map[string]views.Part) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.got == nil {
		q.got = map[string]bool{}
	}
	for name := range out {
		q.got[name] = true
	}
}

// refused says whether any of names was refused while this request waited for it (Python
// Search.read / Titles.gather: the count rose between before and after the cache read).
func (q *request) refused(names ...string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.lim == nil {
		return false
	}
	for _, n := range names {
		if b, ok := q.before[n]; ok && q.lim.refusals.Count(n) > b {
			return true
		}
	}
	return false
}

func (q *request) note(l *limiter, specs []views.Spec) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.before == nil {
		q.before, q.lim = map[string]uint64{}, l
	}
	for _, s := range specs {
		if _, ok := q.before[s.Name]; !ok {
			q.before[s.Name] = l.refusals.Count(s.Name)
		}
	}
}

func (q *request) setFault(err error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.fault == nil {
		q.fault = err
	}
}

func (q *request) failed() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.fault
}

// mode is how a part's upstream "no such thing" answers are read.
type mode int

const (
	// plain: a 400 or 404 is an outage (Python Catalog.load).
	plain mode = iota
	// known: a 400 or 404 means HolyArrs has no such category, genre or section (Python known()).
	known
	// final: on a views.TitleFinal path, a 400 or 404 means no such title or season (Titles.fetch).
	final
	// gone: a 404 means the target no longer exists upstream (releases.v2: 410 gone).
	gone
)

// unkept is the error a part loader returns for a value no cache may keep: Absent (verdict Gone,
// which also evicts an older copy) or Building/PopularPending (Propagate: the older copy stays).
// The views loader turns it back into a Part.
type unkept struct {
	key     string
	value   any
	verdict cache.Verdict
}

func (u *unkept) Error() string               { return "catalog: unkept part" }
func (u *unkept) CacheVerdict() cache.Verdict { return u.verdict }

// readLoader is loader limited by the request's readLimit.
func (q *request) readLoader(p part, how mode) views.Loader { return q.limited(p, how, q.readLimit) }

// noted is every part name a limited loader of this request asked for, so far.
func (q *request) noted() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	names := make([]string, 0, len(q.before))
	for n := range q.before {
		names = append(names, n)
	}
	return names
}

// loader is the views.Loader of one partition for this request.
func (q *request) loader(p part, how mode) views.Loader { return q.limited(p, how, limit{}) }

// limited is loader with fetches limited by lim.
func (q *request) limited(p part, how mode, lim limit) views.Loader {
	s := q.c.parts[p]
	return func(specs []views.Spec) map[string]views.Part {
		if lim.lim != nil {
			q.note(lim.lim, specs)
		}
		items := make([]cache.Item[any], len(specs))
		for i, spec := range specs {
			items[i] = cache.Item[any]{Key: q.cacheKey(p, spec.Name), Load: q.c.partLoad(s, spec, how, lim, q.user)}
		}
		rows, err := s.cache.Get(q.ctx, items, q.until)
		out := make(map[string]views.Part, len(rows))
		if err != nil {
			var u *unkept
			switch {
			case errors.As(err, &u):
				out[u.key] = views.Part{Fetched: q.c.cfg.Clock.Wall(), Value: u.value}
			case errors.Is(err, errRefused):
				q.deny()
			default:
				q.setFault(err)
			}
			return out // an unkept part is only Absent for a required part: 404 comes before any 429

		}
		for key, e := range rows {
			out[partName(key)] = views.Part{Fetched: e.Fetched, Value: e.Value, Stale: e.Stale}
		}
		q.deliver(out)
		return out
	}
}

// partLoad is one part's cache loader: one call by the partition's own client, decoded and parsed
// (Python Catalog.load). user is the media-server user, for a media-server partition.
func (c *Catalog) partLoad(s *store, spec views.Spec, how mode, lim limit, user string) cache.Loader[any] {
	return func(ctx context.Context) (any, error) {
		// Only a real fetch pays: Search.fetch takes a slot, then Search.load a token.
		if l := lim.lim; l != nil {
			if lim.slot {
				if !l.slots.TryAcquire() {
					return nil, l.refuse(spec.Name)
				}
				defer l.slots.Release()
			}
			if !l.bucket.Take() {
				return nil, l.refuse(spec.Name)
			}
		}
		if s.spec.origin == mediaServer {
			if err := c.library.maySend(spec.Path, user); err != nil {
				return nil, err
			}
		}
		resp, err := s.up.Do(ctx, upstream.Request{Path: spec.Path, Timeout: s.spec.policy.Timeout})
		if err != nil {
			ue := asUpstream(err)
			if s.spec.origin == mediaServer && ue.Kind == upstream.KindAuth {
				c.warn(spec.Name, ue.Kind)
				c.libraryRefused()
				return nil, errRefused
			}
			missing := ue.Status == 400 || ue.Status == 404
			if how == known && missing {
				c.cfg.Log(Info, "upstream "+spec.Name+": not_found")
				return nil, &unkept{key: spec.Name, value: views.Absent{}, verdict: cache.Gone}
			}
			c.warn(spec.Name, ue.Kind)
			if lim.lim != nil && ue.Kind == upstream.KindRateLimited {
				return nil, lim.lim.refuse(spec.Name) // HolyArrs' own limit is a refusal here too
			}
			if how == gone && ue.Status == 404 {
				return nil, &unkept{key: spec.Name, value: views.Absent{}, verdict: cache.Gone}
			}
			if how == final && missing && views.TitleFinal(spec.Path) {
				return nil, &unkept{key: spec.Name, value: views.Absent{}, verdict: cache.Gone}
			}
			return nil, ue
		}
		var value any
		if raw, derr := views.Decode(resp.Body); derr == nil {
			value = spec.Parse(raw)
		}
		if value == nil {
			c.warn(spec.Name, upstream.KindUnavailable)
			return nil, &upstream.Error{Kind: upstream.KindUnavailable}
		}
		switch value.(type) {
		case views.Absent: // hidden by the key's owner: Python raises explore.Missing from the parser
			return nil, &unkept{key: spec.Name, value: value, verdict: cache.Gone}
		case views.Unkept:
			return nil, &unkept{key: spec.Name, value: value, verdict: cache.Propagate}
		}
		if s.spec.policy.Fresh == 0 {
			return nil, &unkept{key: spec.Name, value: value, verdict: cache.Propagate}
		}
		return value, nil
	}
}

// warn logs a failed call as Python's Catalog.load does: a catalogue "not found" is an outage.
func (c *Catalog) warn(name string, kind upstream.Kind) {
	if kind == upstream.KindNotFound {
		kind = upstream.KindUnavailable
	}
	c.cfg.Log(Warning, "upstream "+name+": "+string(kind))
}

// asUpstream is err as the client's *upstream.Error; anything else (never expected) is unavailable.
func asUpstream(err error) *upstream.Error {
	var ue *upstream.Error
	if errors.As(err, &ue) {
		return ue
	}
	return &upstream.Error{Kind: upstream.KindUnavailable}
}
