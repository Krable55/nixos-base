# G05-review: independent final review of G-05 "Go to title"

RESULT | origin=reviewg05 | task=G05-review

- Model banner: Claude Code, model **Opus 5.5** (`claude-opus-5-5`). This is an independent review at the same top
  tier. No higher approved Claude tier is available.
- Date: 2026-12-07.
- Mode: review only. No repository file was edited, staged, committed, deployed or installed. Mutation checks ran
  only in a scratch copy at `/private/tmp/claude-501/s/075216128017/scratchpad/mut/p`.
- Verdict: **NOT PASS**. There are no blockers, 1 high finding, 2 medium, and 4 low.

## Findings

### HIGH-1: an untrusted show TMDB id can become `to`, so "Go to title" opens a different show

- Where: `packages/holyarrs-tv-proxy-go/internal/views/downloads_go.go:48-58` (`ParseDownloadTitle` keeps
  `ids.tmdb` as it is).
- Evidence: this was read upstream at HolyArrs `7e27952` with read-only `gh api`.
  - `getTitle` serialises `TitleView.IDs = t.SourceIDs` (`discover/title_view.go:81,175`). `SourceIDs` is a
    `map[string]string` (`mediafiles/types.go:47`). `getTitle` never rewrites it, so it sends the **raw** tmdb.
  - Upstream's own rule is in `mediafiles/title_tmdb.go` `TrustedTMDB()`. For a show whose `tmdb` equals its `tvdb`
    or `tvmaze`, the id "was copied into the wrong field and on TMDB names another show", so upstream treats it as `""`.
  - `getTitle` itself passes `t.TrustedTMDB()` to `FillTitleView`, so upstream does not trust the raw value either.
- Impact: such a show row gets `to: "show:<wrong id>"` and lists `go`. Selecting it opens another show's Title page.
  The wrong mapping is cached as fresh for 24 h and served stale for up to 7 d. This breaks the "exact mapping"
  requirement, and no test covers it.
- Fix:
  1. In `ParseDownloadTitle`, when `kind == "show"` and the tmdb string equals `ids.tvdb` or `ids.tvmaze`, set
     `TMDB = ""`. That caches the title as "no mapping".
  2. Add parser cases and a catalog case for it.
  3. In `holyarrs-tv/contract/downloads.v2.md:29`, say the TMDB id is the *trusted* one.

### MEDIUM-1: a title with `"ids": null` is treated as a body-shape failure, so it is never cached and is re-read every 5 s poll

- Where: `internal/views/downloads_go.go:42-45`. The test pins this behaviour at `internal/views/downloads_go_test.go:49`
  (`"ids null"` → `nil`).
- Evidence: `TitleView.IDs` is tagged `json:"ids"` with no `omitempty`. It is set from a `map[string]string`, so a title
  with nil `SourceIDs` is a valid 200 answer that serialises as `"ids":null`.
- Impact: such a title answers correctly, but every Downloads poll (TV `POLL_MS = 5000`) sends one more upstream
  `GET /api/v1/titles/{id}` per row. Each read takes one of the 4 shared slots and logs a warning, and the title never
  reaches the cache. How common nil `SourceIDs` is upstream was not established. Each poll is still bounded by the
  4 slots and 5 s.
- Fix:
  1. Treat `ids` null or missing, with a valid `id`/`kind`, as `&DownloadTitle{Kind: kind}`, so it is cached as no link.
  2. Change the `"ids null"` and `"ids missing"` expectations in the views and catalog tests to match.

### MEDIUM-2: no test guards the timeout-log redaction of HolyArrs title ids (mutation survived)

- Where: `internal/catalog/catalog.go:117` (`timedOut` uses `logName`). Tests: `internal/catalog/downloads_go_test.go`.
  Only `TestDownloadsGoMappedThroughCatalog` checks logs, and its run has no timeouts. `TestDownloadsGoKeepsRequestDeadline`
  (`:215`) produces timeouts but asserts nothing about the log.
- Mutation run in the scratch copy: changing `logName(key)` back to `partName(key)` leaves `go test -run TestDownloadsGo
  ./internal/catalog/` at **ok**. Meanwhile the log carries
  `WARNING upstream downloads title 4031: timeout` and `... 4020: timeout`. Those are internal HolyArrs title ids, which
  the requirement says must not leak.
- Fix: in `TestDownloadsGoKeepsRequestDeadline` (or a new test), after the answer, assert that every log line has no
  digit run after `downloads title` and no `/api/v1/titles/`.

### LOW-1: a refused key (401/403) on a title read keeps stale mappings for 7 d

- Where: `internal/catalog/downloads_go.go:89-90`. `cache.WithVerdict(err, cache.Fallback)` wraps the
  `upstream.Error`. `classify` finds the outer verdict first, so it overrides `KindAuth → Revoke`
  (`internal/upstream/upstream.go:73-77`).
- Impact: this departs from the documented rule "A refused key (401 or 403) drops the copy"
  (`docs/pi4-holyarrs-tv-proxy.md:607`). Exposure is small, because the Downloads view itself revokes and fails on the
  same key, so stale `to` values have no page to appear on.
- Fix: pass the auth verdict through (wrap only non-`upstream.Error` failures). Alternatively, document the exception.

### LOW-2: cold start can log many identical timeout warnings per poll

- Where: `internal/cache/cache.go:297-299` (`told` per key) → `timedOut`. In a scratch probe on the rig, a single cold
  request with hung title reads logged 15 lines containing `downloads title`.
- Impact: a large cold Downloads page (up to 70 shown titles) can write dozens of
  `upstream downloads title: timeout` lines every 5 s per TV until the cache fills. The lines are noise, not a leak.
- Fix: log once per request, or rate-limit the title-read timeout line.

### LOW-3: the stale-window and source claims have weak tests or wrong docs

- `TestDownloadsGoStaleWindow` (`internal/catalog/downloads_go_test.go:88-94`) jumps to 8 d. It would pass with any
  stale value under 8 d, and the 7 d bound itself rests only on `TestPartitionTablePinned`. A boundary test would
  close this: stale served at age 7 d, gone at 7 d + 1 s.
- `to` adds about 15-20 B per row before `downloadsFit` (`internal/views/downloads_build.go:171,179`). A page near the
  30 KiB cap can now be trimmed and flip `source` to `partial`. The docs (`docs/pi4-holyarrs-tv-proxy.md:620`) and the
  evidence report say `source` is unchanged by G-05. Either qualify that claim or add a near-cap test.

### LOW-4: commit hygiene (known, carried forward)

- `internal/views/downloads_go{,_test}.go` and `internal/catalog/downloads_go{,_test}.go` are untracked (`??`). A
  flake build or pi4 deploy will not compile until they are `git add`ed.
- The unstaged diffs of `internal/views/writes.go` (`DownloadActionEntries`, `ActiveDownloads`, `MaxActiveDownloads`)
  and `docs/pi4-holyarrs-tv-proxy.md` (people search, writes key text) contain non-G-05 work. Split the hunks when
  committing, so G-05 can be reviewed and reverted on its own.

## Requirements checked and holding

| Requirement | Result | Basis |
| --- | --- | --- |
| `to` only from exact `GET /api/v1/titles/{id}` | Holds, apart from HIGH-1 | Path built from the int id; `id` must equal the asked id; kind is `movie`/`show` and must equal the row's kind; canonical tmdb regex `^[1-9][0-9]{0,11}\z` |
| No internal id or extra fields leak | Holds in the body. The log redaction is correct but untested (MEDIUM-2) | `DownloadTitle` has 2 fields; the allowlist test includes `to`; upstream client does not log paths; `warn` uses a fixed name |
| ≤4 concurrent reads | Holds | Global `titleSlots` chan, cap 4, taken inside the loader before `Upstream.Do`. Mutation cap 5 → `TestDownloadsGoColdStartConcurrency` FAILs |
| Cache 24 h / 7 d / 128 | Holds | `partitions.go` plus the pin test |
| No request-deadline extension | Holds | `s.cache.Get(q.ctx, items, q.until)`; `await` caps at `min(flight deadline, until)`; flights linger and fill the cache |
| Failed or malformed mapping omits `to`/`go` and the page still works | Holds | Every loader error is Fallback; a `Get` error returns nil map; tests cover 500, 404, mismatch, non-JSON (see MEDIUM-1 for `ids:null`) |
| `go` is navigation with no probe | Holds | `case "go": ok = hasTo`; all-denied test gives `[go]` |
| `go` is never a write | Holds | `DownloadActions` passes `hasTo=false` |
| Writes off: response and calls unchanged | Holds | `allowed == nil` skips titles; byte-equality and 3-call tests; Python differential passes |
| TV label is exactly "Go to title"; no dead button | Holds | `downloadsModel.ts:120`; `downloadsApi.ts:132` drops `go` without `to`; panel tests for both directions; `choosePanel` guards `r.to && openTitle` |
| Strict parser and Chrome 38 | Holds | `to` matches `TITLE_ID`, otherwise the whole answer fails closed; `onlyKeys` still applies; built `app.js` shows ES5 `filter(function(e){return"go"!==e})` |
| Max actions vs TV `setOf(..., 5)` | Holds | Largest per-stage list with `go` is 4 (decide gives at most choose, go, remove) |
| Contract JSON | Holds | `upstream-map.v2.json` parses; `downloads.go` is supported with `probe: null` |

## Test critique (which tests would pass if a property broke)

- Survives a mutation: the `logName` → `partName` revert (MEDIUM-2).
- Survives in principle: a stale-window change below 8 d is caught only by the partition pin (LOW-3).
- No test: the trusted-TMDB rule (HIGH-1); `ids:null` caching (MEDIUM-1, and the test pins the opposite); `source`
  when `to` pushes the body past 30 KiB (LOW-3); the slot bound across concurrent requests from several TVs (it holds
  by construction, as one Catalog field).
- Caught by mutation in the scratch copy: slot cap 4→5 (`TestDownloadsGoColdStartConcurrency` FAIL); dropping the
  row-kind check in `rowTo` (`TestDownloadsGoNoMapping`, `TestDownloadsGoFailuresNotCached` FAIL).
- `TestDownloadsGoWritesOffUnchanged` passed before the implementation existed. The proxy report says so: it guards
  against regressions but did not drive the change.

## Commands inspected and run

Read: both evidence reports; `git status`/`git diff` of the scoped files; full text of the 4 new Go files; the views
helpers (`downloads_rows.go`, `downloads_actions.go`, `downloads_build.go` `downloadsFit`); `internal/cache/cache.go`
(`Get`, `await`, `fly`, `settle`, `classify`); `catalog/loader.go`, `writes_cache.go` `partName`; `upstream.go`
`CacheVerdict`; `holyarrs-tv` `downloadsApi.ts`, `strict.ts`, `downloadsModel.ts`, `downloadsPage.ts` poll,
`contract/downloads.v2.md`, `contract/upstream-map.v2.json`, the built `dist-svelte-spike/app.js`. Upstream
(read-only `gh api` at `7e27952`): `discover/title_routes.go`, `discover/title_text.go`, `discover/title_view.go`,
`mediafiles/title_tmdb.go`, `mediafiles/types.go`.

Run (go1.26.1 darwin/arm64; Node v20.10.0):

```
cd packages/holyarrs-tv-proxy-go
go test -count=1 -run 'TestParseDownloadTitle|TestDownloadsGo|TestDownloadsPageGo|TestDownloadsResponseFieldsAreAllowlisted' ./internal/views/   # ok
go test -count=1 -run 'TestDownloadsGo|TestPartitionTablePinned|TestPartitionsBuiltFromTable' ./internal/catalog/                             # ok
go vet ./internal/views/ ./internal/catalog/    # ok
gofmt -l internal/                              # nothing
go test -count=1 ./internal/...                 # all 19 packages ok, exit 0 (views 85 s)
cd /Users/kyle/Desktop/holyarrs-tv
npx vitest run -c vitest.svelte-spike.config.ts tests-svelte-spike/downloadsApi.test.ts tests-svelte-spike/downloadsPanels.test.ts \
  tests-svelte-spike/downloadsRoute.test.ts tests-svelte-spike/downloadsCompat.test.ts                                                         # 4 files, 101/101
```

Mutations (scratch copy only): `logName`→`partName` (survived; probe test logged ids); `downloadTitleSlots` 4→5
(caught); `rowTo` kind check removed (caught).

Not run, on purpose: `npm run build:svelte-spike`. It rewrites the tracked, dirty `dist-svelte-spike/app.{js,css}`.
Also not run: race tests, `difftest`, Nix build.
