# G05-proxy report

RESULT | origin=implg05proxy | task=G05-proxy

Model banner: Claude Code, model Opus 5.5 (`claude-opus-5-5`). Toolchain: `go version go1.26.1 darwin/arm64`;
oracle Python `/nix/store/llk2h8rxqzv7zh53bi413ffibjrxskxw-python3-3.14.6/bin/python3` (Python 3.14.6).

Scope kept: only `packages/holyarrs-tv-proxy-go/**` and `docs/pi4-holyarrs-tv-proxy.md`. No commit, deploy,
install, `git add`, or holyarrs-tv edit. Existing dirty and staged changes are untouched.

## What changed

| File | Change |
| --- | --- |
| `internal/views/downloads_go.go` (new) | `DownloadTitle{Kind,TMDB}`, `DownloadTitles`, `DownloadTitlePath`, exact `ParseDownloadTitle`, `shownTitles`, `rowTo`, `BuildDownloadsGo` |
| `internal/views/downloads_build.go` | group selection split from item building; writes on with a title reader, one call over the distinct title ids of the shown rows (after group caps, type filter) sets `To` |
| `internal/views/downloads_actions.go` | `go` is listed when the row has `to`; no probe is checked |
| `internal/views/downloads_rows.go` | `DownloadItem.To` (`json:"to,omitempty"`, before `actions`) |
| `internal/views/downloads.go` | `DownloadsPageGo`; `DownloadsPage` and `DownloadsPageActs` keep their behaviour |
| `internal/views/writes.go` | `DownloadActions` (the write check) passes `hasTo=false`: `go` never counts as a write |
| `internal/views/downloads_privacy_test.go` | `to` added to the response-field allowlist |
| `internal/catalog/downloads_go.go` (new) | `request.downloadTitles`: `downloads-title` partition, global 4-place semaphore, `q.until` deadline, every failure is `cache.Fallback` (never kept, never propagated), fixed log name `downloads title` |
| `internal/catalog/partitions.go` | `partDownloadsTitle`: `downloads-title`, fresh 24 h, stale 7 d, timeout 5 s, 128 entries |
| `internal/catalog/catalog.go` | `titleSlots` (cap 4); `timedOut` logs title keys without the id (`logName`) |
| `internal/catalog/answer.go` | Downloads uses `DownloadsPageGo(..., q.downloadTitles, c.allowed())` |
| `internal/catalog/partitions_test.go` | pin of the new partition |
| `internal/views/downloads_go_test.go`, `internal/catalog/downloads_go_test.go` (new) | G-05 tests |
| `docs/pi4-holyarrs-tv-proxy.md` | Downloads: title link section and updated known gaps. Writes: all-or-nothing now says navigation (`go`) is still listed |

Requirement map:

- R1: `TestDownloadsGoListedInStageOrder` (every stage's order with all allowed; `[go]` with every probe denied),
  `TestDownloadsGoMappedThroughCatalog` (catalog, `nothingAllowed`: `"to":"movie:603","actions":["go"]`).
- R2: `TestDownloadsGoNoMapping` (absent, kind mismatch, tmdb-less, title id 0: row identical, source `live`),
  `TestDownloadsGoFailuresNotCached` (500, 404, id mismatch, bad kind, no ids, not JSON: answer equal to the
  baseline apart from per-rig handles, and asked again; tmdb missing or invalid and kind-differs: cached, 1 call).
- R3: `TestDownloadsGoWritesOffUnchanged` (bytes equal to `BuildDownloads` and `DownloadsPage`, reader never
  called), `TestDownloadsGoWritesOffNoTitleCalls` (exactly the 3 downloads parts upstream). Python differential
  `difftest` passes unchanged.
- R4: `TestDownloadsGoPrivacy`, `TestDownloadsGoMappedThroughCatalog` (no `4030`, name, path, imdb or quality in the body;
  no title id or `/api/v1/titles/` in logs), `TestDownloadsResponseFieldsAreAllowlisted`.
- Architecture: `TestDownloadsGoAsksShownTitlesOnly` (only the 20 shown ids, once, one call),
  `TestDownloadsGoColdStartConcurrency` (4 held, no fifth), `TestDownloadsGoKeepsRequestDeadline` (view at 3 s,
  answer at 5 s while the title reads hang), `TestDownloadsGoStaleWindow` and the 24 h refresh checks.

## RED (before any implementation)

1. Compile RED, the tests only:
   - `go test ./internal/views/ -run 'TestParseDownloadTitle|TestDownloadsGo|TestDownloadsPageGo' -count=1`
     gives `undefined: DownloadTitle` ... `FAIL holyarrs-tv-proxy-go/internal/views [build failed]`, exit 1 (`red-01-views.txt`).
   - `go test ./internal/catalog/ -run 'TestDownloadsGo|TestPartitionTablePinned' -count=1`
     gives `undefined: partDownloadsTitle`, `[build failed]`, exit 1 (`red-02-catalog.txt`).
2. Behaviour RED, with inert stubs (parser returns nil, Go builders call the Acts builders, partition defined
   but not used):
   - views, exit 1 (`red-03-views-behaviour.txt`): FAIL `TestParseDownloadTitle`, `TestDownloadsGoListedInStageOrder`,
     `TestDownloadsGoNoMapping`, `TestDownloadsGoAsksShownTitlesOnly`, `TestDownloadsPageGoWritesOn`,
     `TestDownloadsGoPrivacy`. `TestDownloadsGoWritesOffUnchanged` passed: it pins behaviour that already held.
   - catalog, exit 1 (`red-04-catalog-behaviour.txt`): FAIL `TestDownloadsGoMappedThroughCatalog`,
     `TestDownloadsGoFailuresNotCached` (9 subtests), `TestDownloadsGoColdStartConcurrency` (5 s, no title read),
     `TestDownloadsGoKeepsRequestDeadline`. Writes-off and stale-window cases passed.

Two test bugs came up during GREEN and were fixed in the tests. The code did not change for them:
`actsParts` handles repeat mod 10, so rows were deduped (new `goParts`), and two rigs issue different random `dl-`
handles (the comparison now normalizes them).

## GREEN

- `go test ./internal/views/ -run 'TestParseDownloadTitle|TestDownloadsGo|TestDownloadsPageGo|TestDownloadsResponseFieldsAreAllowlisted' -count=1 -v`:
  8 PASS, `ok`, exit 0 (`green-01-views.txt`).
- `go test ./internal/catalog/ -run 'TestDownloadsGo|TestPartitionTablePinned|TestPartitionsBuiltFromTable' -count=1 -v`:
  8 PASS, `ok`, exit 0 (`green-02-catalog.txt`).

## Checks

| Check | Command | Result |
| --- | --- | --- |
| Full suite and differential | `PYTHON=<pinned 3.14.6> go test -count=1 ./...` | all 21 packages `ok`, `difftest` ok 36.9 s, exit 0 (`gates-test-all.txt`) |
| Race, catalog and server | `go test -race -count=1 ./internal/views/ ./internal/catalog/ ./internal/server/` | catalog ok, server ok. views hit Go's default 10 m timeout during `TestDifferentialAgainstPythonSearch`: a timeout, no race reported (`gates-race.txt`) |
| Race, views | `go test -race -count=1 -timeout 60m ./internal/views/` | `ok` 1589.8 s, exit 0, no race (`gates-race-views.txt`) |
| Race, G-05 tests ×3 | `go test -race -count=3 -run TestDownloadsGo ./internal/catalog/ ./internal/views/` | both ok |
| Vet | `go vet ./...` | exit 0 |
| gofmt | `gofmt -l .` | nothing listed |
| Pure-Go build | `CGO_ENABLED=0 go build ./cmd/holyarrs-tv-proxy-go`, plus `GOOS=linux GOARCH=arm64` | both exit 0 (`gates-vet-fmt-build.txt`) |

## Risks and notes

- The 4 new files are untracked (`??`). The flake reads only Git-tracked files, so a Nix build or `pi4` deploy
  will not compile until someone runs `git add` on them. Not done here: it is outside the brief.
- Cold start: the first Downloads answer after a start or a 7 d gap can lack `to` on rows whose reads did not
  finish within the request's 5 s (the view read included). The reads go on and fill the cache, so the next poll
  has them. This is the intended trade-off for keeping the deadline.
- A title read that times out after the request returns still holds one of the 4 places for up to 5 s. Many
  distinct new titles take a few polls to fill (at most 70 shown, 4 at a time).
- The global semaphore is shared by every TV. A burst from several TVs is still at most 4 calls.
- A changed tmdb id upstream (rare) shows for up to 24 h. Titles are not dropped by write invalidation: a
  deleted title's rows disappear from the view anyway.
- The holyarrs-tv `downloads.v2.md` still says `to` and `go` are "not sent until G-05". The schema already allows
  both (`titleId` pattern, `go` in the enum). The contract text needs updating in that repo, which was out of scope here.
- `/api/v1/titles?brief=1` (posters, slow partition) was already a read before this change. G-05 adds no
  full-library read.
