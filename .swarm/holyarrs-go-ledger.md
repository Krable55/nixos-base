# HolyArrs TV proxy Go conversion ledger

## Scope

Build a separate Go implementation and deliver it through the Pi service without modifying the existing Python proxy implementation or its existing Python test tree.

Protected baseline manifest: `/Users/kyle/.hermes/cache/scratch/holyarrs-old-proxy-baseline.json` (73 files; manifest SHA-256 `8c2d1a3b6b41bcaa9524937cdfe2cac88eb06eaf8066119a0d9ea176ca7fd24b`).

Protected paths:

- `packages/holyarrs-tv-proxy/`
- `packages/holyarrs-tv-proxy.nix`
- `tests/holyarrs-tv-proxy/`

Workers may read protected paths but must not edit them.

## Requirements

- R1: Preserve every documented TV route, status, header, privacy rule, response cap, fresh/stale behavior, rate/concurrency limit and media safety property.
- R2: Keep the TV API REST/JSON; no gRPC or gRPC-Web.
- R3: Keep the API key off the TV and out of argv, environment values, logs, responses and Nix store; continue systemd `LoadCredential` delivery.
- R4: Use a separate Go source tree and Nix package. The Python proxy remains available and byte-for-byte unchanged.
- R5: Use strict TDD for production behavior: each vertical slice records a failing test before implementation and a passing result after.
- R6: Pure-Go build (`CGO_ENABLED=0`), raw `RequestURI` routing, fail-closed Unicode/privacy filtering, pure-Go DNS, validated public addresses and TLS hostname verification.
- R7: Semantic JSON parity with ordered arrays and actual Go encoded-size gates; object key order and volatile timestamps/tokens are normalized by differential tests.
- R8: `go test`, race detector, leak checks, fuzz smoke tests, Python-vs-Go differential tests, Nix evaluation/build and live Pi runtime gates pass.
- R9: Pi rollout is reversible to the unchanged Python package and does not deploy unrelated dirty work.
- R10: TV gates cover HTTP/1.1 reconnect behavior, MP4 range/close-delimited playback and existing HLS G0 picture plus sound.

## Frozen design decisions

- D1: HTTP/1.1 for the Go server; keep-alive for ordinary responses; raw target routing; known-length media uses `Content-Length`; unknown-length media is close-delimited and must pass real-TV gates; abort partial streams without a clean terminator.
- D2: Written Unicode-parity contract with privacy filtering fail-closed; NFC and compatible case mapping use `golang.org/x/text`; numeric protocol syntax is ASCII.
- D3: Compare decoded JSON semantics and actual Go response sizes, not Python byte identity.
- D4: Pure-Go DNS with `CGO_ENABLED=0`; live Pi resolvers are `192.168.50.9` and `192.168.50.1`, both allowed by the unit.
- D5: Current working-tree Python title, people-search and downloads contracts passed a temporary live-upstream Pi probe; the temporary service and files were removed.

## Package boundaries

- `cmd/holyarrs-tv-proxy-go`: CLI only.
- `internal/route`: raw request target classification and refusal status.
- `internal/text`: Unicode sanitization, privacy filtering, UTF-16 limits, stable ids and colours.
- `internal/contract`: ordered response construction, errors and encoded-size trimming.
- `internal/views`: home/browse/new/search/title/downloads transformations.
- `internal/hls`: narrow HLS parser and local playlist rewriting.
- `internal/ssrf`: video URL and special-address validation.
- `internal/cache`: fresh/stale LRU, shared flights and publication rules.
- `internal/catalog`: cache partitions, view loaders, rate/concurrency limits and whole-view answer orchestration.
- `internal/upstream`: bounded HolyArrs JSON/image calls and error classification.
- `internal/media`: token lifecycle, DNS/TLS dial, MP4 and HLS relays.
- `internal/server`: HTTP guards, headers, dispatch and logging.
- `difftest`: Python-versus-Go semantic oracle.

Pure packages may not import network packages, OS state or wall-clock globals. Clocks, DNS and connections are injected.

## Task ownership

- T1 `go-foundation`: new module plus `internal/route`, `internal/text`, `internal/contract` and their tests only.
- T2 `go-hls-ssrf`: `internal/hls`, `internal/ssrf` and their tests only, after T1 creates the module.
- T3a `go-views-base`: shared view models/helpers plus home/head/tail files/tests only.
- T3b `go-views-browse-new`: browse, sections and new/popular files/tests only, after T3a.
- T3c `go-views-search`: search and people files/tests only, after T3a.
- T3d `go-views-title`: title and season files/tests only, after T3a.
- T3e `go-views-downloads`: downloads files/tests only, after T3a.
- T4 `go-cache-upstream`: cache, limits and upstream JSON/image client files/tests only.
- T5a `go-media-token`: `internal/media/token/**` only; opaque token/session lifecycle and revocation.
- T5b `go-media-transport`: `internal/media/transport/**` only; DNS/IP/TLS/redirect confinement.
- T5c1 `go-media-source`: `internal/media/source/**`; trailer-source parsing, HLS state and local playlist planning.
- T5c2 `go-media-stream`: `internal/media/stream/**`; response/framing validation and bounded/cancellable copy.
- T5c3 `go-media-relay`: `internal/media/relay/**`; token, source, transport and stream orchestration for server routes.
- T6p `go-server-plan`: read-only integration design and bounded handoffs.
- T6o `go-origin`: new `internal/media/transport/origin*.go` files, the exported-surface allowlist in `internal/media/transport/purity_test.go` only, and evidence; existing production transport files remain untouched.
- T6a1 `go-catalog`: `internal/catalog/**`; cache partitions, loaders, limits and view answer orchestration.
- T6a2 `go-server`: `internal/server/**`; HTTP guards, raw dispatch, framing, wiring and shutdown.
- T6b `go-cli`: `cmd/holyarrs-tv-proxy-go/**`; CLI/configuration and process lifecycle after T6a freezes the server API.
- T6c `go-diff`: `difftest/**` and integration fixtures; Python-vs-Go whole-handler semantic comparison after T6a/T6b.
- T6d `go-system-test`: read-only full-module race/leak/fuzz/resource gates; any fixes receive separate bounded ownership.
- T7 `go-nix`: new Go package expression, module switch/rollback option, Go-specific Nix/runtime tests and documentation. It must not edit protected paths.
- T8 `go-review`: independent Opus architecture/security review.
- T9 coordinator: isolated build/deploy, live verification and TV handoff.

## Acceptance evidence

Every worker reports exact model banner, files changed, RED command/output, GREEN command/output, full relevant test command/output, unresolved risks and descendant cleanup. Coordinator independently verifies source, tests and live state before acceptance.

## Complexity and model fit

- T5c3 | critical security boundary and coupled state orchestration | high risk | token/source/transport/stream APIs and differential evidence are available | designated and selected: Claude Opus 5.5, medium effort | bounded implementation under the frozen design, followed by independent highest-tier security review because no higher approved Claude tier is available.
- T6p | complex cross-package planning and raw HTTP/security boundaries | high risk | package APIs and T5c3 handoff are complete | designated and selected: Claude Opus 5.5, high effort Architect | read-only plan before implementation.
- T6o | critical trusted-origin streaming and raw HTTP framing | high risk | T6p plan and transport parser are available | designated and selected: Claude Opus 5.5, medium effort Implementer | new transport files only, strict TDD, later independent highest-tier review.
- T6a1 | complex state/cache/rate orchestration | high risk | T6p plan plus view/cache/upstream APIs are available | designated and selected: Claude Opus 5.5, medium effort Implementer | new catalog package, strict TDD, later independent highest-tier review.
- T6a | critical HTTP/security integration | high risk | T6p plan required | designated and selected: Claude Opus 5.5, medium effort Implementer | strict TDD and later independent highest-tier review.
- T6b | routine process integration after a frozen server API | medium risk | depends on T6a | designated and selected: Claude Opus 5.5, medium effort Implementer | strict TDD.
- T6c | complex oracle and whole-handler comparison | medium-high risk | depends on T6a/T6b | designated and selected: Claude Opus 5.5, medium effort Implementer | fixture generation separated from semantic admission checks.
- T6d | independent system verification | high risk | depends on T6a/T6b/T6c | designated: Claude Sonnet 5.5 Tester | read-only gates and diagnosis; fixes are separately owned.
