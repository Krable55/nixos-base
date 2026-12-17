# G05-rereview: independent cumulative re-review of the final G-05 "Go to title" candidate

RESULT | origin=rereviewg05 | task=G05-rereview

- Model: Claude Code, **Opus 5.5** (`claude-opus-5-5`), the same top tier as the implementers. Independent of
  both the G05-review and G05-fix workers. Date 2026-12-07.
- Mode: review only. No repository file was edited, staged, committed, deployed or installed. Mutations ran only in
  a scratch copy at `/private/tmp/claude-501/s/821146248629/scratchpad/mut/p`. The fix worker's
  `go test -race ./internal/views/` (pid 74508) was left running, untouched.
- Verdict: **PASS**. There are no blocker, high or medium findings. Two items remain open: LOW-2 (does not block
  deployment) and LOW-4 (a staging step that must happen before the flake build).

## Re-probes of the original findings

| Finding | Status | Evidence (final files, not the reports) |
| --- | --- | --- |
| HIGH-1: untrusted show TMDB | **Fixed** | `internal/views/downloads_go.go:61-63`: a `show` whose canonical tmdb equals `downloadIDText(ids.tvdb)` or `downloadIDText(ids.tvmaze)` returns `&DownloadTitle{Kind:"show"}`, which is cached as no link. I re-read the upstream rule myself (read-only `gh api`, HolyArrs @7e27952, `mediafiles/title_tmdb.go`). It is exact text equality and applies to shows only, so the proxy matches it. `discover/title_view.go:81,175` confirms that `ids` is the raw `SourceIDs`, so the proxy has to apply the rule itself. When the ids are non-canonical (for example `"081189"` in both fields), upstream marks the id untrusted and the proxy's regex rejects it, so both end with no link. Mutations M1 (drop the tvmaze check), M2 (drop the tvdb check) and M3 (apply the rule to movies too) are all caught. |
| MEDIUM-1: `ids` null or missing | **Fixed** | `downloads_go.go:51-58`: `case nil` returns `out`, which is cached. An `ids` value of any other non-object type still returns nil (a body failure, not cached). Upstream `IDs any = t.SourceIDs`: a nil `map[string]string` inside an `any` marshals as `null`, so the premise holds. Mutation M4 (return nil there) is caught by the parser test and by `TestDownloadsGoFailuresNotCached/ids_{null,missing}`. |
| MEDIUM-2: log redaction not guarded | **Fixed** | `internal/catalog/downloads_go_test.go:240-256` `assertTitleLogsRedacted` cannot pass without checking anything: it requires at least one `upstream downloads title: timeout` line. Mutation M6 (`logName` back to `partName` in `catalog.go:117`) now FAILs `TestDownloadsGoKeepsRequestDeadline`. That is the same mutation that survived the first review. Mutation M12 (the loader's `warn` uses the keyed name) is caught by `TestDownloadsGoMappedThroughCatalog`. Every other log path uses a fixed name: `loader.go:220` `warn`; `server/logs.go` turns every net/http error into one fixed word; the upstream client does not log. |
| LOW-1: refused key on a title read | **Fixed, and sound** | `catalog/downloads_go.go:89-91` maps `KindAuth` to `cache.Revoke`. In `cache.go:424` `fly`, a `Revoke` takes the `settle` path and does not set `f.err`. `settle:460-463` evicts the entry and then calls `stale`, which finds nothing. So the refusal never reaches `Get`, never reaches the waiters on the other titles, and never fails the Downloads answer. Mutation M7 (auth to Fallback) is caught. Mutation M8 (every failure to Revoke) is caught by both the stale test and the boundary test. |
| LOW-3: 7 d boundary and docs | **Fixed** | `TestDownloadsGoStaleBoundary` checks that the mapping is served at exactly 7 d and gone at 7 d + 1 s. Under `cache.Policy`, stale age is `age <= Stale`, counted from the read. Mutations M9 and M10 (7 d ± 1 s) are caught without the partition pin test. M11 (fresh 24 h changed to 23 h) is caught by `TestDownloadsGoMappedThroughCatalog`. `docs/pi4-holyarrs-tv-proxy.md:619-620,625-627` now describe the boundary, the refused-key drop, and the possible flip to `source: partial` near the 30 KiB cap. Behaviour near the cap is documented but not tested; the review allowed that option. |

## Requirements re-verified (cumulative)

- `to` comes only from the exact title read. The path is built from the integer id (`DownloadTitlePath`), `id`
  must be that integer, `kind` must be movie or show, `rowTo` requires the row's kind, and the tmdb must match
  `^[1-9][0-9]{0,11}\z`. The TV's `strict.ts` `TITLE_ID` uses the same 12-digit bound.
- No HolyArrs id or extra field reaches the body or the logs. This is tested and mutation-proven (see above).
- At most 4 title reads at once. There is one global `titleSlots`, and the slot is released by `defer` on every
  path, Revoke included.
- The cache is 24 h fresh, 7 d stale, 128 entries (`partitions.go:58`), all three now guarded by behaviour tests.
- The title reads never extend the request deadline (`TestDownloadsGoKeepsRequestDeadline`).
- With writes off there are no title reads and the bytes are unchanged (`TestDownloadsGoWritesOffNoTitleCalls`).
- TV "Go to title":
  - The label is exact (`downloadsModel.ts:120`).
  - `go` without `to` is dropped (`downloadsApi.ts:132`).
  - A malformed `to` fails closed (`:121`).
  - `choosePanel` calls `openTitle(item.to)` only when `to` is set (`downloadsPage.ts:406-408`).
  - `App.svelte:271-272,494` wires `dlOpenTitle`, which opens `Detail` with `liveId: to`.
  - The built `dist-svelte-spike/app.js` (mtime 22:39, newer than every source file) contains `Go to title`,
    `"go"!==e` (ES5) and `openTitle`.
  - Contract `downloads.v2.md:29` names the trusted-TMDB rule.

## Residual items

### LOW-2 (open; does not block deployment): warning volume on a cold start

`cache.go:297-299` logs one fixed-text `upstream downloads title: timeout` line per hung title per request. The
worst case is about 70 lines per 5 s poll per TV, and only while title reads hang and their entries are not yet
cached. The line text is fixed, and no id can appear in it (guarded by F3/M6). The volume stops once the 24 h
cache fills. A persistent HolyArrs hang takes the Downloads view itself to 503 first. This is noise, bounded and
privacy-safe, so it does not block deployment. A per-request de-dup can come later.

### LOW-4 (open; a process gate, not a code defect): staging before build

The four `internal/{views,catalog}/downloads_go{,_test}.go` files are still untracked (`??`), so a flake or pi4
build will not see them until they are `git add`ed. The `writes.go` and docs diffs still mix G-05 hunks with
unrelated work. Stage these files before any Nix build or deploy. This is not a finding against the candidate's
code.

### Note: full race run of `views` still pending

The fix worker's `go test -race ./internal/views/` was still running at the time of this review (its
`gates-race-views.txt` was empty). The `views` package passed without race, and `catalog` passed with race in
G05-fix, but `views` has no race result yet. Read that file before deploying.

## Commands run (go1.26.1 darwin/arm64; Node v26.10.0)

```
# packages/holyarrs-tv-proxy-go (real tree, read-only)
go test -count=1 -run 'TestParseDownloadTitle|TestDownloadsGo|TestDownloadsPageGo|TestDownloadsResponseFieldsAreAllowlisted' ./internal/views/   # ok
go test -count=1 -v -run 'TestDownloadsGo|TestPartitionTablePinned|TestPartitionsBuiltFromTable' ./internal/catalog/                          # 9 TestDownloadsGo* PASS, ok
go test -count=1 ./internal/catalog/ ./internal/cache/ ./internal/upstream/ ./internal/server/                                               # all ok
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o /dev/null ./cmd/holyarrs-tv-proxy-go                                                       # ok
go vet ./...                                                                                                                                  # ok
gofmt -l .                                                                                                                                    # empty
# holyarrs-tv
npx vitest run -c vitest.svelte-spike.config.ts tests-svelte-spike/downloads{Api,Panels,Route,Compat}.test.ts                               # 4 files, 101/101
# upstream, read-only
gh api repos/HolyArrs/HolyArrs/contents/app/backend/internal/mediafiles/title_tmdb.go?ref=7e27952
gh api repos/HolyArrs/HolyArrs/contents/app/backend/internal/discover/title_view.go?ref=7e27952
```

Mutations (scratch copy only; details in `mutations.txt`). M0 is the unmutated control and passes. The other 12,
M1 to M12, were all caught. The first pass of M0 to M4 failed at setup because of a quoting bug in my script, so I
reran them correctly; the rerun results are what is reported here.

Not run, on purpose:
- `npm run build:svelte-spike`, because it would rewrite the tracked, dirty `dist`.
- `difftest` and the full `views` suite, to stay out of the running race worker's way. Both passed in G05-fix
  `gates-test-all.txt`.
- Nix build, because the `downloads_go` files are untracked.
