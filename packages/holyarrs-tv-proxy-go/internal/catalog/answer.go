package catalog

import (
	"context"
	"errors"
	"strconv"
	"time"

	"holyarrs-tv-proxy-go/internal/cache"
	"holyarrs-tv-proxy-go/internal/contract"
	"holyarrs-tv-proxy-go/internal/route"
	"holyarrs-tv-proxy-go/internal/text"
	"holyarrs-tv-proxy-go/internal/views"
)

// deadline is a view's wait, from request start (Python: time.monotonic() + constant). The v1
// home has none: each flight's own timeout bounds it (Catalog.home calls cached() without one).
func deadline(kind route.Kind) time.Duration {
	switch kind {
	case route.KindHomeV1:
		return cache.Forever
	case route.KindSearch:
		return 4 * second // search.DEADLINE: the TV gives up after 6 s
	}
	return 5 * second
}

// Answer serves one routed view request: Home, HomePage, Browse, Section, New, NewPage, Downloads,
// Search, Title, Season, HomeV1, Library and LibraryItem. Any other kind is a 500 (an invariant violation, logged).
// ctx is detached with context.WithoutCancel: cache flights outlive the TV, as in Python.
func (c *Catalog) Answer(ctx context.Context, r route.Result) Answer {
	q := c.newRequest(ctx, r.Kind)
	var body []byte
	var err error
	noStore := false
	table := contract.General
	var needed []string // the parts whose refusal makes an unavailable answer a 429
	switch r.Kind {
	case route.KindHome:
		_, body, err = views.Home(arg(r, 0), q.loader(partHome, plain))
	case route.KindHomePage:
		number, _ := strconv.Atoi(arg(r, 1))
		_, body, err = views.Page(arg(r, 0), number, q.loader(partHome, plain))
	case route.KindHomeV1:
		body, err = q.homeV1()
	case route.KindBrowse:
		_, body, err = views.Browse(arg(r, 0), arg(r, 1), arg(r, 2), q.loader(partBrowse, known))
	case route.KindSection:
		_, body, err = views.Section(arg(r, 0), arg(r, 1), q.loader(partBrowse, known))
	case route.KindNew:
		var resp *views.PopularResponse
		resp, body, err = views.NewPopular(arg(r, 0), q.loader(partBrowse, plain))
		noStore = resp != nil && !resp.Kept()
	case route.KindNewPage:
		number, _ := strconv.Atoi(arg(r, 1))
		var resp *views.PopularPageResponse
		resp, body, err = views.NewPopularRows(arg(r, 0), number, q.loader(partBrowse, plain))
		noStore = resp != nil && !resp.Kept()
	case route.KindSearch:
		table = contract.Search
		body, needed, err = q.search(arg(r, 0), arg(r, 1))
	case route.KindDownloads:
		// Downloads.answer: the live and slow partitions, read together under one deadline.
		// Writes on adds attention_count and row actions (downloads.v2 write-rollout extensions),
		// and each shown row's to and go from its title read (G-05), under the same deadline.
		_, body, err = views.DownloadsPageGo(arg(r, 0), c.cfg.DownloadIDs, q.loader(partDownloadsLive, plain),
			q.loader(partDownloadsSlow, plain), q.downloadTitles, c.allowed())
	case route.KindRequest:
		// request.v2: absent while writes are off, before any upstream call.
		table = contract.Title
		if !c.cfg.Writes {
			return Answer{Status: 404, Errors: table}
		}
		q.readLimit = limit{lim: c.titleLim, slot: true}
		_, body, err = views.RequestPanelPage(arg(r, 0), arg(r, 1), c.allowed(), c.optionID, q.readLoader(partRequest, plain))
		needed = q.noted()
	case route.KindReleases:
		// releases.v2: absent while writes are off, before any upstream call.
		table = Releases
		if !c.cfg.Writes {
			return Answer{Status: 404, Errors: table}
		}
		q.readLimit = limit{lim: c.titleLim, slot: true}
		body, err = q.releases(r)
		needed = q.noted()
	case route.KindTitleActions:
		// actions.v2: absent while writes are off, before any upstream call.
		table = contract.Title
		if !c.cfg.Writes {
			return Answer{Status: 404, Errors: table}
		}
		q.readLimit = limit{lim: c.titleLim, slot: true}
		_, body, err = views.TitleActions(arg(r, 0), arg(r, 1), c.allowed(), q.readLoader(partRequest, plain))
		needed = q.noted()
	case route.KindTitle, route.KindSeason:
		table = contract.Title
		body, needed, err = q.title(r.Kind, arg(r, 0), arg(r, 1))
	case route.KindLibrary, route.KindLibraryItem:
		return q.library(r)
	default:
		c.cfg.Log(Error, "internal error: kind")
		return Answer{Status: 500, Errors: contract.General}
	}
	if errors.Is(err, views.ErrUnavailable) && q.failed() == nil && q.refused(needed...) {
		return Answer{Status: 429, Errors: table}
	}
	a := c.finish(q, table, body, err)
	a.NoStore = a.Status == 200 && noStore
	return a
}

// newRequest starts one request's state.
func (c *Catalog) newRequest(ctx context.Context, kind route.Kind) *request {
	if ctx == nil {
		ctx = context.Background()
	}
	until := deadline(kind)
	if until != cache.Forever {
		until += c.cfg.Clock.Mono()
	}
	return &request{c: c, ctx: context.WithoutCancel(ctx), until: until}
}

func arg(r route.Result, i int) string {
	if i < len(r.Args) {
		return r.Args[i]
	}
	return ""
}

// finish maps a builder's result to an Answer.
func (c *Catalog) finish(q *request, table contract.Table, body []byte, err error) Answer {
	if fault := q.failed(); fault != nil {
		c.cfg.Log(Error, "internal error: "+faultWord(fault))
		return Answer{Status: 500, Errors: table}
	}
	switch {
	case err == nil:
		return Answer{Status: 200, Body: body}
	case errors.Is(err, errGone), errors.Is(err, views.ErrGone):
		return Answer{Status: 410, Errors: table}
	case errors.Is(err, errUnsupported):
		return Answer{Status: 501, Errors: table}
	case errors.Is(err, views.ErrMissing):
		return Answer{Status: 404, Errors: table}
	case errors.Is(err, text.ErrBadTerm):
		return Answer{Status: 400, Errors: table}
	case errors.Is(err, views.ErrUnavailable):
		return Answer{Status: 503, Errors: table}
	}
	c.cfg.Log(Error, "internal error: view")
	return Answer{Status: 500, Errors: table}
}

// faultWord names a cache failure with a fixed word: never the error's own text.
func faultWord(err error) string {
	var pe *cache.PanicError
	switch {
	case errors.As(err, &pe):
		return "panic"
	case errors.Is(err, cache.ErrClosed):
		return "closed"
	case errors.Is(err, errUnscoped):
		return "unscoped"
	}
	return "cache"
}
