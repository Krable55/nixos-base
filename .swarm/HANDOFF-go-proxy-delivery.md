# Coordinator handoff — finish the Go TV proxy delivery (T9/T10)

Written 2026-12-16 by the outgoing coordinator (claude-opus-5, Hermes TUI pane `w4:pTB`,
cwd `/Users/kyle/Desktop/holyarrs-tv`). You own this task from now on.

## What the user asked for

Verbatim, this turn: **"Hand that work off to a new agent orchestrator, Have it use the
dev-swarm skill to complete the remaining work"**.

The work being handed off is the **Go rewrite of the HolyArrs TV proxy**, built in session
`20261203_205414_b305cf` and never finished. Its original instruction, verbatim, was
**"Use the /dev-swarm skill to complete the full delivery and conversion of the proxy to go.
Do not modify or change the old proxy"**, later reinforced with **"Ok, lets finish it
completely"**.

Load the `dev-swarm` skill first. Recover evidence before repeating any work. Begin actual
work rather than acknowledging the handoff.

## The system

- **Data path:** LG webOS TV app → proxy on `pi4:5410` → HolyArrs at `192.168.50.154:6262`.
  The API key lives encrypted at `secrets/pi4/holyarrs-tv/api-key.age`, is decrypted on `pi4`
  to `/run/agenix/holyarrs-tv-api-key`, and reaches the service by systemd `LoadCredential`.
  **It must never reach the TV.**
- **Old implementation (PROTECTED):** `packages/holyarrs-tv-proxy/`, Python, read-only. It is
  the behavioural oracle and the rollback. **Do not edit it or its tests.** A 73-file hash
  baseline was used throughout; keep checking it.
- **New implementation:** `packages/holyarrs-tv-proxy-go/`, Go 1.26, module
  `holyarrs-tv-proxy-go`. 16 internal packages: cache, capability, catalog, contract, hls,
  idmap, media (relay/source/stream/token/transport), pair, ratelimit, route, server, ssrf,
  text, upstream, views. Plus `cmd/holyarrs-tv-proxy-go/` and a `difftest/` differential
  harness with a Python oracle.
- **Deployment:** `modules/pi4-holyarrs-tv-proxy.nix` exposes
  `services.holyarrs-tv-proxy.implementation` = `"python" | "go"`, **default `"python"`**,
  and `writes.enable` (default off) for TV write routes. Package at
  `packages/holyarrs-tv-proxy-go.nix`, `CGO_ENABLED=0`, pinned vendor hash, static build.

## Repository state — verify yourself before trusting this

Repo `/Users/kyle/Desktop/nixos-base`, branch `main`, HEAD `69a400a`
("feat(pi4): add Couch TV and HolyArrs TV services").

- **486 uncommitted entries**, of which **455 are the Go package**. This is the delivery
  itself, not unrelated churn. Nothing has been committed.
- `packages/holyarrs-tv-proxy/` shows 6 entries (`downloads.py`, `newpop.py`, `title.py`
  added; `explore.py`, `proxy.py`, `search.py` modified). **I checked this: every one has an
  mtime of 2026-12-03 10:58 or earlier, before the Go conversion began at 20:54 that day.**
  They belong to the earlier Python work, not to a Go worker. The protected constraint held.
  Re-verify before you touch anything, and do not "clean them up".
- Also dirty: `docs/pi4-holyarrs-tv-proxy.md`, `flake.nix`,
  `modules/pi4-holyarrs-tv-proxy.nix`, `packages/holyarrs-tv-proxy-go.nix`.

## Completed and verified (do not redo)

Evidence directories under `.swarm/evidence/`: T3b, T3c, T3d, T3e, T4, T5a, T5b, T5c1, T5c2,
T5c3, T6a1, T6a2, T6b, T6c, T6d, T6d-final, T6f, T6g, T6o, T6p, T7, T8, T8a, T8b, T8c,
W-writes, and later G05-proxy / G05-review / G05-fix / G05-rereview. Read the relevant
`report.txt` before re-running anything.

- **T3-T6:** routing, Host/Origin guards, text normalisation, response fitting, HLS parsing,
  SSRF/address validation, all view contracts, fresh/stale cache with coalescing and auth
  eviction, bounded upstream client, opaque media-token lifecycle, pure-Go Googlevideo
  transport, HTTP server, CLI, signals and shutdown.
- **T6c:** whole-handler Python-vs-Go differential harness, 18 scenarios / 318 requests per
  run, four seeds clean.
- **T7:** Nix package plus the reversible implementation switch; both configurations
  evaluated; Python remains the production default.
- **T8 independent review:** no blocking security defect; three availability findings, all
  since fixed with evidence:
  - **F-T8-01** artwork buffering: 649 MiB → 93-96 MiB peak RSS under 64 clients × 5 MiB
    (`T8a/report.txt`).
  - **F-T8-02** quadratic privacy scan made linear, proven equivalent by Python goldens,
    differential fuzz and 6/6 mutants (`T8b/report.txt`).
  - **F-T8-03** per-source connection cap, 16 of 64 global slots (`T8c/report.txt`).

## Remaining work — your task

1. **Verify the three T8 fixes integrated.** They were produced by separate concurrent
   workers that edited overlapping trees; each report notes the others' files appearing in its
   `git status`. One cross-task flake was recorded: a standalone difftest gave Go 503 where
   Python gave 404 on a title request, in `views/title`, which T8a/T8b were editing during
   T8c's run. **The same tree passed difftest inside full-module and on its own.** Confirm
   this is genuinely a flake, not a live parity defect.
2. **Final independent T8 review of the corrected candidate** (the earlier review predates
   the fixes).
3. **Commit the delivery.** 455 uncommitted Go files is the single largest risk here; it is
   one `rm` from gone. Scope commits to the Go package, Nix, module and docs. Never
   `git add -A`. Leave the protected Python untouched.
4. **T9: isolated Pi build and deployment**, live HTTP/MP4/HLS checks against the real
   service, rollback proof back to Python, and the physical LG TV gates (OLED83C2PUA,
   sdkVersion 11.2.0, Chrome 38 floor).
5. **T10: final protected-file hash check and delivery report.**

Known open item from T8c: one host using 4 spoofed source addresses can still fill all 64
slots. Judge whether that is acceptable for a LAN service or needs work before T9.

## Not in scope

- Do not touch `/Users/kyle/Desktop/holyarrs-tv` — a separate repo, and its playback work is
  committed and complete (`6939277`, `c563c9a`, `45ac12a`).
- Do not add playback routes to the proxy. The user and I considered it; it is deferred until
  this delivery is finished. `internal/route` has 34 route kinds and no play route; that is
  expected, playback was never in the conversion's scope.
- Do not switch production to Go without explicit user approval. `implementation` stays
  `"python"` until the user says otherwise.

## Related but separate context

A parallel effort hardened Ferrofin (the Rust media server) with a playback ordering guard.
Its ledger is `/Users/kyle/.hermes/artifacts/holyarrs-playback-ordering/A3-ledger.md`. The
only thing you need from it: decision **D16** says Ferrofin-specific wire fields stay on the
proxy-to-server hop and never on the TV-to-proxy hop, and `contract/play.v2.schema.json` sets
`additionalProperties: false`. That constrains any future proxy playback work, not this task.

## Permissions and gates

- No deployment or production cutover without explicit user approval.
- No force pushes, no invented remotes, no merges.
- The TV must never receive the API credential.
- Credentials were present in earlier sessions; all values are **[REDACTED]**. Never print
  keys, tokens or connection strings.
- Verify any worker's PASS by re-running its command yourself. A prior worker in this project
  fabricated a failure count while reporting totals correctly.

## Workers

No swarm workers are live. I closed all of mine. `tvbrief3` was noted as unrelated in an
earlier session; verify ownership before touching it.

## Status update — 2026-12-16, incoming coordinator (Hermes TUI, claude-opus-5)

Took over. Full evidence: `.swarm/evidence/T9a/report.txt`.

Done:
- Three T8 fixes verified present in one tree (upstream.go ImageBudget, text/private.go
  linear scan, server/limit.go perSourceConns=16).
- Protected Python verified byte-identical to the pre-conversion freeze: 64 files, 0 changed
  against T6a1-before, T8a and T8c frozen listings, re-checked after committing.
- Delivery committed without `git add -A`:
  `074ba5e` 455 Go files, `1eacfc5` Nix package + implementation switch.
  The 455-file loss risk is closed.
- Host gates by this coordinator: gofmt clean, go vet rc 0, static linux/arm64 build rc 0.

Three blockers are waiting on a user decision (asked, no answer yet):
- **B-1** The protected baseline manifest was pruned from scratch and no copy survives.
  `difftest/harness_test.go:52-75` hard-gates the whole differential on that exact file
  (pinned SHA, 73 entries), so `TestDifferential` now fails for every runner and the T8c
  title 503-vs-404 parity question is still unresolved. Needs a decision on re-establishing
  the guard (in-repo baseline vs re-based scratch manifest vs targeted fixtures).
- **B-2** `TestImageLoadHeapIsBounded` failed in the parallel full-module run at 105.3 MiB
  against its 96 MiB bound; 10/10 PASS isolated at 70-85 MiB. Test-tolerance flake under CPU
  contention, but thin against the Pi's 128 MiB MemoryMax. F-T8-01 must not be accepted
  without T8a's residual N-4 Pi check.
- **B-3** `modules/pi4-holyarrs-tv-proxy.nix:68-75` sets `implementation = mkDefault "go"`
  and `writes.enable = mkDefault true` in its config block. The handoff's "default python" is
  true only of the `mkOption` defaults. The effective pi4 value in this tree is Go with TV
  writes on, so deploying it IS the unapproved cutover. Committed as-is with the discrepancy
  stated in the commit message; nothing deployed. Needs a decision before T9.

Also open: O-3 final independent review of the corrected candidate, O-5 the 4-spoofed-source
slot exhaustion judgement, O-6 the remaining mixed dirty files (docs, Python gate,
`flake.nix` targetHost `pi4.local` -> `192.168.50.238` which is unrelated to this delivery).

`HERDR_ENV` is unset in this pane, so visible dev-swarm worker panes cannot be spawned from
here. No workers are live.

## Who answers questions now

You do, in your own pane. The user was told results and questions appear there. The outgoing
coordinator keeps its pane but stops issuing implementation commands for this task.
