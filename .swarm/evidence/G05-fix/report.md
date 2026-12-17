# G05-fix: fixes for the independent G-05 review findings

RESULT | origin=fixg05 | task=G05-fix

- Model: Claude Code, **Opus 5.5** (`claude-opus-5-5`). Date 2026-12-07.
- Input: `.swarm/evidence/G05-review/report.md` (verdict NOT PASS: HIGH-1, MEDIUM-1, MEDIUM-2, LOW-1..4).
- Mode: strict TDD (RED → GREEN per behaviour; mutation proof where the behaviour already held). No commit, deploy,
  install or `git add`. `git status --porcelain` before (`status-before.txt`) and after is identical line for line:
  every pre-existing dirty change is kept, nothing new is staged.
- Toolchain: go1.26.1 darwin/arm64; oracle Python `/nix/store/llk2h8rxqzv7zh53bi413ffibjrxskxw-python3-3.14.6/bin/python3`
  (3.14.6); Node v20.10.0.

## Files changed

| File | Change |
| --- | --- |
| `packages/holyarrs-tv-proxy-go/internal/views/downloads_go.go` | F1 TrustedTMDB rule for shows; F2 `ids` null/missing → no mapping; `downloadIDText` helper |
| `packages/holyarrs-tv-proxy-go/internal/views/downloads_go_test.go` | 11 new/changed parser cases (F1, F2) |
| `packages/holyarrs-tv-proxy-go/internal/catalog/downloads_go.go` | F4 `KindAuth` → `cache.Revoke` (evicts); comments |
| `packages/holyarrs-tv-proxy-go/internal/catalog/downloads_go_test.go` | F1, F2, F3, F4, F5 catalog tests |
| `docs/pi4-holyarrs-tv-proxy.md` | G-05 section: trusted TMDB, ids null, 7 d boundary, refused key drops copy, `source` near 30 KiB |
| `/Users/kyle/Desktop/holyarrs-tv/contract/downloads.v2.md` | item `to`: "maps to a **trusted** TMDB id", with the TrustedTMDB rule |

Upstream rule read (read-only `gh api`, HolyArrs/HolyArrs @7e27952,
`app/backend/internal/mediafiles/title_tmdb.go`):

```go
func (t Title) TrustedTMDB() string {
	v := t.SourceIDs["tmdb"]
	if t.Kind == "show" && v != "" && (v == t.SourceIDs["tvdb"] || v == t.SourceIDs["tvmaze"]) {
		return ""
	}
	return v
}
```

The proxy compares exact text, as upstream does. A JSON integer is compared as written; upstream only sends strings.
`"tvdb":"01396"` does not equal `"tmdb":"1396"`, which is upstream parity.

## Per finding

### F1 (HIGH-1): untrusted show TMDB id → no mapping, cached

- RED (`red-F1F2-views.txt`): `go test -count=1 -run TestParseDownloadTitle ./internal/views/` → FAIL:
  `show tmdb is tvdb: got &{Kind:show TMDB:81189}, want &{Kind:show TMDB:}`, plus the same for `tvmaze`, int `tmdb`
  and int `tvdb`.
- RED (`red-catalog.txt`): `go test -count=1 -run TestDownloadsGo ./internal/catalog/` →
  `TestDownloadsGoUntrustedShowTMDB/tmdb_is_tvdb` FAIL with body `"to":"show:81189","actions":["go"]`, and
  `/tmdb_is_tvmaze` FAIL with `"to":"show:169"`.
- Fix: in `ParseDownloadTitle`, a `show` whose canonical tmdb equals `downloadIDText(ids.tvdb)` or
  `downloadIDText(ids.tvmaze)` returns `&DownloadTitle{Kind:"show"}`. That is a valid title with no mapping, so it
  is cached.
- GREEN: both commands ok. The catalog test checks no `to` across 2 requests and exactly 1 upstream title call (so it
  is cached as no mapping). Its control case (a distinct show tmdb) gives `"to":"show:1396","actions":["go"]`. Parser
  controls: movie with tmdb==tvdb is kept; show with empty tvdb/tvmaze is kept; padded tvdb is kept.

### F2 (MEDIUM-1): `ids` null or missing → no mapping, cached

- RED: parser `ids missing`, `ids null` and `show ids null` returned `<nil>`, want `&{Kind:… TMDB:}`. Catalog
  `TestDownloadsGoFailuresNotCached/ids_missing` and `/ids_null` FAIL: `valid no-mapping not cached: 2 calls`.
- Fix: `obj["ids"]` of nil (null or missing) returns `&DownloadTitle{Kind}`. An object goes on as before. Any other
  type (`ids` a list, for example) is still a body-shape failure and is not cached.
- GREEN: both ok. The two cases moved from the "not cached" table to the "cached as no mapping" table (1 call over 2
  polls, no `to`/`go`).

### F3 (MEDIUM-2): discriminating timeout-log redaction test

- Added `assertTitleLogsRedacted`, called at the end of `TestDownloadsGoKeepsRequestDeadline`. It needs at least one
  `upstream downloads title: timeout` line, so the check cannot pass vacuously. It fails on any line matching
  `downloads title[ :]*[0-9]`, containing `/api/v1/titles/`, or holding a fixture title id `\b40[0-9]{2}\b`.
- The behaviour already held, so RED is shown by mutation (`mutations.txt`, scratch copy only at
  `/private/tmp/claude-501/s/868787355201/scratchpad/mut/p`).
  - M1, `timedOut`: `logName(key)` → `partName(key)`. Result: `--- FAIL: TestDownloadsGoKeepsRequestDeadline`,
    `log names a HolyArrs title: "WARNING upstream downloads title 4031: timeout"` (and 4030, 4029, …). The review
    reported that this same mutation survived.
  - M0 (control, unmutated): ok.

### F4 (LOW-1): a refused key keeps its Revoke verdict (structural fix)

- RED: `TestDownloadsGoRefusedKeyDropsMapping/401` and `/403` FAIL: `refused key served the stale mapping:
  … "to":"movie:603","actions":["go"]`.
- Fix: in `downloadTitleLoad`, an upstream error of `KindAuth` is wrapped `cache.WithVerdict(err, cache.Revoke)`.
  Every other failure stays `Fallback`. Why this is safe: `cache.fly` settles `Revoke` exactly like `Fallback`.
  `settle` evicts, then `stale` finds nothing. The error never goes to `f.err`, so it never fails `Get`, never
  reaches the other titles' waiters, and never fails the Downloads answer.
- GREEN: ok. The test checks that after the 401/403 the body has no `to`, that `cache.Has("downloads title 4030")`
  is false, and that a later 500 does not bring the mapping back. `TestDownloadsGoMappedThroughCatalog` (500 still
  serves stale) still passes.

### F5 (LOW-3): exact 7 d boundary, and `source` near 30 KiB

- Added `TestDownloadsGoStaleBoundary`: read at t0, upstream 500, then at +7 d the stale mapping is served and at
  +7 d +1 s it is gone.
- Mutation proof (`mutations.txt`, run with `-run 'TestDownloadsGoStaleBoundary|TestDownloadsGoStaleWindow'`,
  without the partition pin test):
  - M2a, Stale 7 d → 7 d − 1 s: FAIL `stale mapping not served at exactly 7 d`.
  - M2b, Stale 7 d → 7 d + 1 s: FAIL `stale mapping served at 7 d + 1 s`.
  - In both runs the old `TestDownloadsGoStaleWindow` passed, which confirms the review's critique.
- `source` near the cap: the docs no longer say that `source` is always unchanged. They now say a link adds about
  15 to 20 B per row before the 30 KiB cap, so a page near the cap can lose items and turn `source` to `partial`.
  The earlier `G05-proxy/report.md` was left as the historical record. Its R2 line ("source `live`") is about
  no-mapping rows, so it is still true. No near-cap behaviour test was added. The docs-qualification option was
  taken instead.

## Gates

| Gate | Command (in `packages/holyarrs-tv-proxy-go`) | Result |
| --- | --- | --- |
| Focused | `go test -count=1 -run TestParseDownloadTitle ./internal/views/`; `go test -count=1 -v -run TestDownloadsGo ./internal/catalog/` | ok; all 9 `TestDownloadsGo*` PASS (`green-*.txt`) |
| Full suite + differential | `PYTHON=<pinned 3.14.6> go test -count=1 -timeout 30m ./...` | all 21 packages `ok`, `difftest` ok 38.4 s, views 89.5 s, exit 0 (`gates-test-all.txt`) |
| Race, catalog | `go test -race -count=1 ./internal/catalog/` | ok 29.3 s |
| Race, G-05 ×3 | `go test -race -count=3 -run 'TestDownloadsGo\|TestParseDownloadTitle\|TestDownloadsPageGo' ./internal/catalog/ ./internal/views/` | both ok |
| Race, views (full) | `go test -race -count=1 -timeout 60m ./internal/views/` | `ok` 1635.165 s, exit 0 (`gates-race-views.txt`) |
| Vet | `go vet ./...` | exit 0 |
| gofmt | `gofmt -l .` | empty |
| Pure Go builds | `CGO_ENABLED=0 go build ./cmd/holyarrs-tv-proxy-go`; same with `GOOS=linux GOARCH=arm64` | both exit 0 (`gates-race-vet-fmt-build.txt`) |
| TV focused | `npx vitest run -c vitest.svelte-spike.config.ts tests-svelte-spike/downloads{Api,Panels,Route,Compat}.test.ts` | 4 files, 101/101 (`tv-vitest.txt`) |
| TV contract parse | `python3 -c json.load` on `downloads.v2.json`, `downloads.v2.schema.json`, `upstream-map.v2.json` | parse. The edited `downloads.v2.md` is prose; no test parses it |

## Residual risks

1. LOW-2 is not addressed, by instruction. A cold start can still log one `upstream downloads title: timeout`
   line per hung title per request: up to about 70 lines every 5 s per TV, until the cache fills. The lines are
   noise and leak nothing (F3 now guards that). No minimal tested change was obvious: `told` is per key inside the
   shared `cache` package, so a per-request de-dup touches every partition's logging.
2. LOW-4 is unchanged. The 4 `downloads_go*` files are still untracked (`??`), so a flake or pi4 build needs them
   `git add`ed. The `writes.go` and docs diffs still mix G-05 and non-G-05 hunks.
3. The TrustedTMDB parity holds only against upstream @7e27952. If HolyArrs changes the rule (or starts rewriting
   `ids.tmdb` in `getTitle`), the proxy rule may become stricter than upstream, but never looser. Any mapping already
   cached when this deploys stays for up to 24 h fresh / 7 d stale. A deploy restarts the process, and the cache is in
   memory, so in practice it starts empty.
4. Near-cap `source` flip is documented, not tested.
5. Nil `SourceIDs` frequency upstream is still unknown. It is now cheap either way: one read per 24 h per title.
