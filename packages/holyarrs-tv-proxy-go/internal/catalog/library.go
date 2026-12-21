package catalog

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"

	"holyarrs-tv-proxy-go/internal/cache"
	"holyarrs-tv-proxy-go/internal/contract"
	"holyarrs-tv-proxy-go/internal/mediagate"
	"holyarrs-tv-proxy-go/internal/route"
	"holyarrs-tv-proxy-go/internal/upstream"
	"holyarrs-tv-proxy-go/internal/views"
)

// library.v2: the only answers read from the media server. The gate is asked before any call, again
// just before each one is sent, and once more before anything is answered, so nothing read under a
// reading that has since closed, or for a user who is no longer the one, reaches the TV.

// MediaServer is the media server the Library is read from. Both fields are required. Client is a
// MediaServer client; its own key function is never used, as New replaces it with Gate.Key.
type MediaServer struct {
	Client *upstream.Client
	Gate   *mediagate.Gate
}

// String and GoString are fixed: the gate knows the user's id.
func (MediaServer) String() string   { return "catalog.MediaServer{}" }
func (MediaServer) GoString() string { return "catalog.MediaServer{}" }

// library is the Catalog's media-server state. A nil gate is Off: not configured.
type library struct {
	gate *mediagate.Gate
	lim  *limiter      // the detail's
	asks atomic.Uint64 // numbers the detail reads, so that no two share a call

	mu   sync.Mutex
	user string // whose parts the cache holds
}

var (
	// errUnscoped: a media-server path that does not name the user it is read for. It is a bug here,
	// never an upstream answer, so the request is a 500 and nothing is sent.
	errUnscoped = errors.New("catalog: media path without its user")
	// errRefused: the media server answered 401 or 403. Gone evicts the part and, unlike Revoke, tells
	// every request waiting for the call.
	errRefused = cache.WithVerdict(errors.New("catalog: media server refused"), cache.Gone)
)

// library answers Library (type) and LibraryItem (item id).
func (q *request) library(r route.Result) Answer {
	c := q.c
	reading := c.library.gate.Current()
	if reading.State != mediagate.Open {
		return closedAnswer(reading.State)
	}
	user, err := views.ParseLibraryUser(reading.UserID)
	if err != nil {
		return c.finish(q, contract.Library, nil, err)
	}
	q.user = reading.UserID
	c.libraryUser(q.user)
	epoch := c.libraryEpoch() // every key this request builds is of this epoch, or of a later one

	var body []byte
	if r.Kind == route.KindLibraryItem {
		q.readLimit = limit{lim: c.library.lim, slot: true}
		_, body, err = views.LibraryItem(user, arg(r, 0), q.readLoader(partLibraryItem, gone))
	} else {
		_, body, err = views.Library(user, q.libraryLoader(user.ContinueSpec().Name))
	}

	if q.wasDenied() {
		return Answer{Status: 403, Errors: contract.Library}
	}
	switch now := c.library.gate.Current(); {
	case now.State != mediagate.Open:
		return closedAnswer(now.State)
	case now.UserID != q.user:
		return closedAnswer(mediagate.Down) // the next request reads for the new user
	case c.libraryEpoch() != epoch:
		return closedAnswer(mediagate.Down) // a drop since: some part may be from before it
	}
	if errors.Is(err, views.ErrUnavailable) && q.failed() == nil && q.refused(q.noted()...) {
		return Answer{Status: 429, Errors: contract.Library}
	}
	a := c.finish(q, contract.Library, body, err)
	a.NoStore = true
	return a
}

// closedAnswer is the answer while the gate is closed: worth a retry only if it is Down.
func closedAnswer(s mediagate.State) Answer {
	if s == mediagate.Down {
		return Answer{Status: 503, Errors: contract.Library}
	}
	return Answer{Status: 404, Errors: contract.Library}
}

// libraryLoader reads the list's two parts at the same time, each through its own partition: the part
// called resumable through partLibraryContinue, any other through partLibraryRecent.
func (q *request) libraryLoader(resumable string) views.Loader {
	return func(specs []views.Spec) map[string]views.Part {
		var recent, resume []views.Spec
		for _, s := range specs {
			if s.Name == resumable {
				resume = append(resume, s)
			} else {
				recent = append(recent, s)
			}
		}
		other := make(chan map[string]views.Part, 1)
		go func() { other <- q.loader(partLibraryContinue, plain)(resume) }()
		out := q.loader(partLibraryRecent, plain)(recent)
		for name, part := range <-other {
			out[name] = part
		}
		return out
	}
}

// cacheKey is the cache key of part name in p for this request. A media-server part's key also holds
// the user's id, after epochSep so that no log shows it; a detail's is this request's alone.
func (q *request) cacheKey(p part, name string) string {
	key := q.c.cacheKey(p, name)
	if partitions[p].origin == mediaServer {
		key += epochSep + q.user
	}
	if p == partLibraryItem {
		key += epochSep + itoa(q.c.library.asks.Add(1))
	}
	return key
}

// libraryUser drops every Library part if user is not whom they were read for.
func (c *Catalog) libraryUser(user string) {
	l := &c.library
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.user != user {
		l.user = user
		c.dropLibrary()
	}
}

// libraryEpoch is the Library parts' epoch: dropLibrary moves all three at once.
func (c *Catalog) libraryEpoch() uint64 {
	c.epochs.mu.Lock()
	defer c.epochs.mu.Unlock()
	return c.epochs.part[partLibraryRecent]
}

func (c *Catalog) dropLibrary() {
	c.epochs.bumpParts(partLibraryRecent, partLibraryContinue, partLibraryItem)
}

// libraryRefused drops every Library part, then closes the gate, which queues a new round. In that
// order: once the gate is closed a round may open it again for the same user, and a request between
// that and the drop would pass its epoch check with what it read before the refusal. A request between
// the drop and the close reads under the new epoch, so only after the drop. The calls it is for are
// never a round's own: those do not go through the catalog.
func (c *Catalog) libraryRefused() {
	c.dropLibrary()
	c.library.gate.Refused()
}

// LibraryRefused is for a media-server call made outside the catalog for the TV, such as library
// artwork, that the media server refused: it drops every Library part and then closes the gate, in
// libraryRefused's order. It is a no-op while the media server is not configured.
func (c *Catalog) LibraryRefused() {
	if c.library.gate == nil {
		return
	}
	c.libraryRefused()
}

// maySend is the last check before a media-server call: the path names user, and the gate is open for
// that same user. An unscoped query answers 200 with a plausible count, so no later check could tell.
func (l *library) maySend(path, user string) error {
	if !namesUser(path, user) {
		return errUnscoped
	}
	if r := l.gate.Current(); r.State != mediagate.Open || r.UserID != user {
		return &upstream.Error{Kind: upstream.KindUnavailable}
	}
	return nil
}

var libraryItemRoute = regexp.MustCompile(`^/Items/[0-9a-f]{32}\z`)

// namesUser reports whether path is one of the two reads the Library makes, scoped to user by the
// spelling of the parameter measured to scope that route, and names no user a second time in any
// letter case.
func namesUser(path, user string) bool {
	target, query, _ := strings.Cut(path, "?")
	param := "UserId"
	if target != "/Items" {
		if param = "userId"; !libraryItemRoute.MatchString(target) {
			return false
		}
	}
	values, err := url.ParseQuery(query)
	if err != nil || user == "" {
		return false
	}
	named := 0
	for k, vs := range values {
		if strings.EqualFold(k, param) {
			named += len(vs)
		}
	}
	return named == 1 && values.Get(param) == user
}

func (q *request) deny() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.denied = true
}

func (q *request) wasDenied() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.denied
}
