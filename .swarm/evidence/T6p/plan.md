# T6p — HolyArrs TV proxy Go: server integration plan (read-only design)

Date 2026-12-04. Toolchain observed: `go version go1.26.1 darwin/arm64` (nix store GOROOT
`/nix/store/kh43nhaz1qcpwws2xq805lrmwpmn9i3k-go-1.26.1`). Nothing in production code, tests, Nix,
docs or protected paths was edited. This file is the only write.

## 0. Model / effort evidence

- Model: the session's system context states the runtime model is "Opus 5.5", exact id
  `claude-opus-5-5`.
- Effort: the transcript contains the local command `/effort high` with output
  "Set effort level to high (saved as your default for new sessions)".
- Not observable from inside the session: the launch argv (`claude-opus-5-5 --effort high`).
  The two observations above are consistent with it but do not prove it.

## 1. Inputs read

- `.swarm/holyarrs-go-ledger.md`: R1–R10, D1–D5, package boundaries, T6a–T6d ownership.
- `.swarm/evidence/T5c3/report.txt`: relay API for T6, plus its limits (segment opener is
  injected and missing; Media.Close is mandatory; goleak is not available).
- Python oracle, as it stands in the working tree, read in full: `serve.py`, `proxy.py`,
  `media.py`. Orchestration also read in `search.py`, `title.py`, `explore.py`, `newpop.py`
  and `downloads.py`.
- Go APIs via `go doc`: `route`, `upstream`, `cache`, `ratelimit`, `contract`, `views`,
  `media/{relay,stream,transport,token}`. Also read: `transport/{head,body,hop}.go`,
  `route/route.go` and parts of `cache.go`.
- Go 1.26.1 `net/http` source: `server.go` readRequest/serve/chunking, `request.go`,
  `transfer.go`. Read to settle parser-boundary facts. They are cited by line below.
- Pi unit `modules/pi4-holyarrs-tv-proxy.nix`: argv
  `serve.py --upstream U --listen 0.0.0.0 --port P --allow-host H:P...`, `LoadCredential`,
  `MemoryMax=128M`, `TasksMax=128`, `LimitNOFILE=256`,
  `SystemCallFilter=@system-service ~@privileged @resources`.

## 2. Challenge to the current T6a/T6b/T6c/T6d split

| # | Problem in the current split | Consequence | Change |
|---|---|---|---|
| X1 | No task owns the **HolyArrs segment opener**. `relay.Config.Segments` must be injected. `upstream` buffers bodies. `transport` handles Googlevideo only. Its hardened HTTP/1 head parser and streaming `Body` (`readHead`, `parseHead`, `newResponse`) are unexported. | T6a would have to write a second raw-HTTP client inside `internal/server`, or use `net/http.Transport`. That Transport deletes `Transfer-Encoding` and merges `Content-Length`, which weakens `stream.Prepare`'s framing check. | **New prerequisite T6o.** It adds files only inside `internal/media/transport` (new files, no edits) and reuses the unexported parser. |
| X2 | The **catalog/loader layer** has no name. That layer covers cache partitions, per-view deadlines, search/title buckets, slots and refusal-based 429s, Absent/Unkept handling, auth eviction, the v1 rows and downloads live/slow. The `views` builders are pure and take a `Loader` with no ctx. Python spreads this logic across `Catalog`, `Explore`, `Search`, `Titles`, `NewPopular` and `Downloads`. | This is the largest semantic surface. Hidden inside T6a it would be tested only through HTTP. | **Split T6a1 (`internal/catalog`).** It is testable without HTTP. |
| X3 | T6a also covers raw HTTP guards, media framing, abort, logging and process wiring. | It is too large for one bounded TDD task at medium effort. | **T6a2 = HTTP shell only** (`internal/server`). Run it at high effort if allowed, because it is the security boundary. |
| X4 | T6b "after T6a freezes the API". If production wiring (DNS mode, TLS, origin, key reader) sat in `cmd`, the security-relevant choices would be tested by the thinnest task. | Weak tests on DNS, TLS and credentials. | `server.Wire` and `server.KeyReader` live in `internal/server` (T6a2). `cmd` only parses argv, listens, handles signals and logs. |
| X5 | T6c waits for T6b. | No reason to: the differential drives `server.New` in-process. | **T6c depends on T6a2 only.** T6b adds one CLI smoke test of its own. |
| X6 | No owner for the **divergence allowlist** (known Go-vs-Python differences at the net/http parser boundary). Admission therefore has no defined pass rule. | "Differential passes" is not falsifiable. | T6c owns `difftest/divergences.json`. Each entry must name a Go test that proves the documented behaviour (§7). |
| X7 | Resource limits of the unit (`LimitNOFILE=256`, `TasksMax`, `MemoryMax`, seccomp `~@resources` versus Go's startup `setrlimit`) belong to no task. | The service could pass every unit test and then fail on the Pi. | Connection cap and timeouts go in T6a2. The heap gate goes in T6d. Seccomp and `GOMEMLIMIT` go to T7/T9 runtime gates (§9). |

### Dependency order and handoffs

```
T6o (origin, transport/origin*.go) ──┐
                                     ├──► T6a2 (internal/server) ──► T6b (cmd) ──┐
T6a1 (internal/catalog) ─────────────┘            │                             ├──► T6d ──► T7 ──► T8 ──► T9
                                                  └──────────► T6c (difftest) ──┘
```

T6o and T6a1 have no dependency on each other and can run in parallel. Each arrow is a frozen API
handoff (H1–H4 below). A downstream task may not edit an upstream task's files. A defect found
downstream gets a separately owned fix task.

- **H1** T6o → T6a2: `(*transport.Origin).Open` has exactly the signature of `relay.Config.Segments`.
- **H2** T6a1 → T6a2: `catalog.New`, `(*Catalog).Answer`, `(*Catalog).Close`, `catalog.Answer`.
- **H3** T6a2 → T6b/T6c: `server.Config`, `New`, `Serve`, `Shutdown`, `Wire`, `KeyReader`,
  `Logger`, `Timeouts`.
- **H4** T6c → T6d: corpus, oracle, `divergences.json`, admission command.

### Exact file ownership (all under `packages/holyarrs-tv-proxy-go/` unless noted)

| Task | May create/edit | Must not touch |
|---|---|---|
| T6o | `internal/media/transport/origin.go`, `origin_test.go`, `origin_fuzz_test.go`, `.swarm/evidence/T6o/**` | every existing transport file, all other packages, go.mod/go.sum |
| T6a1 | `internal/catalog/**`, `.swarm/evidence/T6a1/**` | views/cache/upstream/ratelimit/route sources, go.mod |
| T6a2 | `internal/server/**`, `.swarm/evidence/T6a2/**` | catalog, media/*, cmd, go.mod |
| T6b | `cmd/holyarrs-tv-proxy-go/**`, `.swarm/evidence/T6b/**` | internal/** |
| T6c | `difftest/**` (Go test package + stdlib-only Python oracle + fixtures), `.swarm/evidence/T6c/**` | internal/**, cmd/**, protected paths |
| T6d | `.swarm/evidence/T6d/**` only | everything else |

Adding `internal/catalog` needs a coordinator amendment to the ledger's package boundaries. If the
coordinator refuses, the fallback is `internal/server/catalog*.go` owned by T6a1, with T6a2 owning
every other file in `internal/server/**`. The API stays the same.

No task adds a module dependency. goleak stays out. Leak checks keep using the T5c3 goroutine-count
method, with stack dumps on failure.

## 3. Facts the design rests on (verified)

1. `route.Result` gives `Status` 400/404 but **does not say whether a 404 is "early"** (a query on a
   preview/media/HLS path, or a query under `/tv/v2/new/`) or "late" (no route). Python checks
   Transfer-Encoding and Content-Length *between* those two kinds of 404. Derivable invariant from
   `route.decide`: a 404 result is early **iff** the raw target contains `?`. A target with a query
   that is not early and not routed is always 400. T6a2 relies on this and pins it with a table
   test. `route` is not edited.
2. Go `net/http` (1.26.1) **parser boundary** (`server.go:1000–1045`, `2001–2056`;
   `request.go:1139–1152`; `transfer.go:630–700`):
   - It writes fixed plain-text replies, without calling the handler, for: malformed request
     line or URI (including bad `%` escapes in the path), invalid header name or value, missing
     Host on HTTP/1.1, malformed Host, more than one Host (400). Also headers over
     `MaxHeaderBytes` (431), Transfer-Encoding other than one `chunked` (501), an unsupported
     version (505), and a non-`100-continue` `Expect` (417). None of these replies echoes request
     bytes. `unsupportedTEError` is deliberately not echoed.
   - Absolute-form `GET http://h/x`: `req.Host = URL.Host`, and the Host header is ignored and
     deleted.
   - HTTP/1.0 with `Transfer-Encoding`: the header is deleted and ignored.
   - HTTP/1.1 with `Transfer-Encoding: chunked`: the header is deleted and
     `r.TransferEncoding == ["chunked"]`.
   - Duplicate identical `Content-Length` values are merged into one.
   - `OPTIONS *` goes to a built-in handler unless `DisableGeneralOptionsHandler`.
   - With `Header["Transfer-Encoding"]=["identity"]` and no Content-Length on HTTP/1.1, the body is
     **close-delimited**: no chunking, `closeAfterReply`, `Connection: close`, and the TE header is
     stripped (`server.go:1489`).
   - When fewer bytes than the declared Content-Length are written, the connection is never
     reused (`server.go:1697`).
   - `panic(http.ErrAbortHandler)` closes the connection, writes no chunk terminator and logs
     nothing.
   - The background read cancels the request ctx on client EOF for body-less requests
     (`server.go:769`, `2062`).
   - `ReadTimeout` would also expire that background read and so cancel long streams. It must stay
     0.
3. Python's server is HTTP/1.0 with one request per connection, a 10 s socket timeout and no Date
   header. Every parser error becomes `reply_error(405 if 501 else 400)` as JSON with default flags
   (no CORS, no `no-store`). A method without `do_X` is 405 **before** the Host guard. HEAD is 405
   with Content-Length and no body.
4. Python cache flights are never cancelled when the TV leaves. `SHELF_TIMEOUT` exists precisely so
   the people-shelf call "goes on after the request". The Go `cache.Get` **cancels a flight when
   every caller's ctx ends** (`leaveAll(..., true)`). Passing the request ctx would therefore change
   cache semantics and could leave HolyArrs holding an incomplete shelf.
5. Python `Catalog.fly`: only `explore.Missing` evicts the key. `Building`/`Pending` exceptions
   reach the waiters and leave an older copy in place. In Go this maps to cache verdicts
   `Gone` (Absent) and `Propagate` (Building/Pending).
6. Python deadlines are `time.monotonic()` plus a constant, taken at request start: home, page,
   browse, section, new, newpage and downloads 5.0 s; search 4.0 s; title and season 5.0 s; v1
   home none (each flight 5 s); preview v2 3.5 s (load ≤ 3.5 s, master ≤ min(2.0 s, time left));
   preview v1 load 5 s.
7. Python partitions (make_server):

   | Partition | Fresh | Stale | Timeout | Entries |
   |---|---|---|---|---|
   | home (explore parts and v1 rows) | 120 s | 24 h | 5 s | 512 |
   | browse (browse/section/new/newpage) | 120 s | 24 h | 5 s | 64 |
   | search | 300 s | 1 h | 5 s | 256 |
   | shelf | 300 s | 1 h | 60 s | 1 |
   | title | 120 s | 24 h | 5 s | 128 |
   | downloads-live | 5 s | 120 s | 5 s | 1 |
   | downloads-slow | 300 s | 24 h | 5 s | 2 |

   Browse and section loads map upstream 400/404 to Missing. New/newpage use the same partition's
   **plain** load (no Missing). Title maps 400/404 to Missing only on `final` paths
   (`views.TitleFinal`).
8. Search limits: bucket 6 at 1.5/s, 4 slots, a refusal counter (cleared at 1024 names). The
   people shelf takes from the bucket but no slot. Title limits: bucket 24 at 6/s, 12 slots, its
   own counter. An upstream `rate_limited` also counts as a refusal. A request answers 429 only if
   its needed part is missing **and** that part's refusal count rose during the request.
   Otherwise it answers 503.

## 4. Proposed exported APIs

### 4.1 T6o — `internal/media/transport/origin.go` (new file, same package)

```go
// Origin opens HolyArrs HLS segment paths on one operator-configured base URL: Python
// HlsRelay.open. It is path-confined, sends exactly five request headers, never follows a
// redirect (a 3xx is returned as the answer; stream refuses it) and is NOT address-filtered
// (the origin is trusted configuration, often a LAN address).
type OriginConfig struct {
    BaseURL string                 // http(s), no userinfo/query/fragment, printable ASCII; path is a prefix
    Key     func() string          // read per call; "" => ErrNoKey before any dial
    Dial    func(ctx context.Context, network, hostport string) (net.Conn, error) // e.g. (&net.Dialer{Resolver: pureGo}).DialContext
    TLS     *tls.Config            // trust only (RootCAs); ServerName forced to the base host, MinVersion TLS1.2
    Setup   time.Duration          // connect + TLS + request + head; zero => SetupTimeout (5 s)
}
type Origin struct{ /* unexported */ }

var ErrNoKey = &Error{reason: "no key"}  // declared in origin.go

func NewOrigin(cfg OriginConfig) (*Origin, error)          // invalid config => ErrDestination; never echoes the URL
func (o *Origin) Open(ctx context.Context, path, rangeValue string) (*Response, error)
// Fixed-marker String/GoString/Format/LogValue/MarshalJSON/MarshalText, as on Client.
```

How Open behaves:
- `path` must start with `/`, be printable ASCII with no space, `?`, `#` or `\`, and have no
  `..` segment. Otherwise it fails with `ErrRequest` and makes no dial.
- `rangeValue` must pass the existing `rangeOK` or be empty.
- Request bytes are exactly `GET <basepath-without-trailing-slash><path> HTTP/1.1\r\nHost: <host[:port]>\r\nX-Api-Key: <key>\r\n[Range: <r>\r\n]Accept-Encoding: identity\r\nUser-Agent: holyarrs-tv-proxy/1\r\n\r\n`.
  This is the order Python sends. The port appears only when it is not the scheme default, and
  IPv6 hosts are bracketed.
- A key containing CR, LF or any non-printable byte fails with `ErrRequest`.
- The head is read with the existing `readHead`/`parseHead`, so headers are kept as sent.
- The body comes from the existing `newResponse`: ctx end closes the connection, `Close` does not
  drain, and `SetReadDeadline` goes to the connection.
- Every error is a fixed-reason `*Error`. None contains the key, path, host or port.

### 4.2 T6a1 — `internal/catalog`

```go
package catalog

type Config struct {
    Upstream    *upstream.Client
    Clock       cache.Clock                 // the ONE Mono/Wall/AfterFunc shared by caches, buckets, deadlines
    Log         func(level Level, msg string)
    SearchLabel views.SearchLabeler         // per-start keys, made by server.New from Rand
    TitleLabel  views.TitleLabeler
    DownloadIDs views.DownloadIDs
}
type Level uint8 // Info, Warning, Error (shared meaning with server.Level)

type Answer struct {
    Status  int            // 200, or 400/404/429/500/503
    Body    []byte         // encoded 200 body (views' bytes, already within the contract cap)
    Errors  contract.Table // table for a non-200: General, Search or Title
    NoStore bool           // new.v2 answer that is not Kept()
}

var ErrConfig = errors.New("catalog: incomplete config")

func New(cfg Config) (*Catalog, error)
// Answer serves the JSON view kinds: Home, HomePage, Browse, Section, New, NewPage, Downloads,
// Search, Title, Season, HomeV1. Any other kind => Status 500 (invariant violation, logged).
// ctx is the request context: Answer detaches it with context.WithoutCancel (flights outlive
// the TV, as in Python) and derives the per-kind deadline from Clock.Mono.
func (c *Catalog) Answer(ctx context.Context, r route.Result) Answer
func (c *Catalog) Close() // Close + Wait every partition; idempotent
```

Internals T6a1 must implement (not exported):
- **Part loader.** Each `views.Spec` becomes a `cache.Item` whose Load does `upstream.Do` with the
  partition timeout (shelf 60 s), then `views.Decode`, then `Spec.Parse`.
  - A decode error or `nil` from Parse becomes `&upstream.Error{Kind: unavailable}`, verdict
    Fallback.
  - `*upstream.Error` errors pass through unchanged. Its own `CacheVerdict` maps auth to Revoke
    and anything else to Fallback.
  - A limit refusal becomes `cache.WithVerdict(&upstream.Error{Kind: rate_limited}, Fallback)` and
    increments `ratelimit.Refusals`.
  - A 400/404 on an absent-capable spec (browse/section/index, or title paths where
    `views.TitleFinal`) returns `unkept{key, views.Absent{}}` with verdict **Gone**.
  - A Parse result that implements `views.Unkept` (Building, PopularPending) returns
    `unkept{key, v}` with verdict **Propagate**.
  - When the views `Loader` gets a `cache.Get` error that wraps `unkept`, it returns
    `{key: Part{Fetched: Wall(), Value: v}}`.
  - Any other Get error (`PanicError`, `ErrClosed`) is stored in the loader's per-request state.
    `Answer` then returns 500 whatever the builder produced. No panic crosses package lines.
- **Limiter** for the search and title families: `ratelimit.Bucket` taken inside Load (only a real
  fetch pays), `ratelimit.Slots` (search parts and title only, never the shelf), and
  `ratelimit.Refusals`. 429 versus 503 comes from refusal counts before and after the request.
  Names come from `views.SearchSpecs`, `PeopleSearchSpec`, `TitleMainSpec`, or the season spec
  name for the required part.
- **Status mapping:**
  - `ErrMissing` → 404.
  - `ErrUnavailable` → 503, or 429 when refused.
  - `text.ErrBadTerm` → 400 with the Search table.
  - Title/season 429 use the Title table, search 429 the Search table.
  - Grammar errors (`ErrBadType`, `ErrBadPage`, `ErrBadKind`, …) cannot happen behind
    `route.Classify` → 500 with a log line.
  - Any other error → 500.

### 4.3 T6a2 — `internal/server`

```go
package server

type Level uint8
const ( Info Level = iota; Warning; Error )
// Logger receives "<words>" built only from fixed words and numbers; it formats
// "%LEVEL %msg" to stderr in production (Python's "%(levelname)s %(message)s").
type Logger func(level Level, msg string)

type Clock struct {
    Wall      func() time.Time
    Mono      func() time.Duration
    AfterFunc func(time.Duration, func()) (stop func() bool)
}

// Timeouts: zero fields mean the defaults below. Tests shorten them; production never sets them.
type Timeouts struct {
    ReadHeader    time.Duration // 10 s  (Python Handler.timeout)
    Idle          time.Duration // 10 s  keep-alive wait
    ReplyWrite    time.Duration // 10 s  deadline for writing one non-media reply
    MediaWrite    time.Duration // 20 s  head write; Copy sets its own per-chunk deadlines (stream.Idle)
    Drain         time.Duration // 5 s   Shutdown grace before force close
    ResolveV2     time.Duration // 3.5 s preview v2 whole resolve (RESOLVE_DEADLINE)
    Manifest      time.Duration // 2 s   playlist read (MANIFEST_TIMEOUT)
}
const (
    MaxHeaderBytes = 64 << 10 // request line + headers
    MaxConns       = 64       // accepted connections at once (LimitNOFILE=256 minus upstream sockets)
    PreviewBodyCap = 64 << 10 // media.BODY_CAP
)

type Config struct {
    Upstream   *upstream.Client                                                  // JSON, image, manifest
    Media      relay.Opener                                                       // *transport.Client (Googlevideo)
    Segments   func(ctx context.Context, path, rangeValue string) (*transport.Response, error) // (*transport.Origin).Open
    Key        func() string     // same reader the upstream client uses; "" => /healthz ready=false
    Clock      Clock
    Rand       io.Reader         // token table + per-start label/id keys; nil => crypto/rand
    Log        Logger
    AllowHosts []string          // exact extra Host values (--allow-host)
    Timeouts   Timeouts
}

var ErrConfig = errors.New("server: incomplete config")

func New(cfg Config) (*Server, error)                // builds token table, relay, catalog; no goroutines, no I/O
// Serve wraps l in a MaxConns limiter, takes the bound port from l.Addr() to form the
// allowed set {"127.0.0.1:P", "localhost:P"} ∪ AllowHosts, and runs the frozen http.Server:
// HTTP/1 only (Protocols), DisableGeneralOptionsHandler, ReadHeaderTimeout, IdleTimeout,
// ReadTimeout=0, WriteTimeout=0, MaxHeaderBytes, sanitising ErrorLog, no ServeMux.
func (s *Server) Serve(l net.Listener) error         // http.ErrServerClosed after Shutdown
func (s *Server) Shutdown(ctx context.Context) error // idempotent; see §6
// String/GoString/Format/LogValue/MarshalJSON/MarshalText: fixed markers.

// Wire builds the production Config (minus Log/AllowHosts/Timeouts): upstream.New(base, key);
// transport.New{Resolver: &net.Resolver{PreferGo: true}, Dialer: &net.Dialer{}, TLS: &tls.Config{}};
// transport.NewOrigin{base, key, pure-Go dialer, TLS}; Clock from time.Now and a process-start
// monotonic base. Errors never echo base.
func Wire(baseURL string, key func() string) (Config, error)

// KeyReader is Python read_key: re-read $CREDENTIALS_DIRECTORY/api-key on every call, at most
// 256 bytes, ASCII only, strip Python's ASCII whitespace set (\t\n\v\f\r\x1c-\x1f and space),
// then require ^hak_[A-Za-z0-9_-]{43}$; anything else => "".
func KeyReader(lookup func(string) (string, bool), open func(name string) (io.ReadCloser, error)) func() string
```

### 4.4 T6b — `cmd/holyarrs-tv-proxy-go`

```go
func main() { os.Exit(run(signalContext(), os.Args[1:], os.LookupEnv, os.Stderr, net.Listen)) }
// run is the whole process: argv => Wire => listen "tcp4" => New => Serve; SIGTERM/SIGINT => Shutdown.
func run(ctx context.Context, args []string, env func(string) (string, bool), stderr io.Writer,
         listen func(network, addr string) (net.Listener, error)) int
```

- Argv grammar is serve.py's: `--upstream` (required), `--listen` (required), `--port` (required,
  0–65535), `--allow-host` (repeatable). Both `--x v` and `--x=v` are accepted. There are no
  abbreviations and no single-dash forms.
- Any argv error prints the usage line plus
  `Invalid arguments. See --help. A key is never accepted as an argument.` and exits 2. It never
  echoes a value.
- `--help` exits 0.
- It listens on `tcp4`, because Go's `tcp` on `0.0.0.0` would also take IPv6, unlike Python's
  AF_INET. Then it logs `INFO listening on <ip>:<port>`.
- Exit codes: 0 after a signal-driven Shutdown; 1 on a listen failure, logged as a fixed word with
  no syscall text that names files.
- No key is ever read from argv or from an environment *value*. Only the `CREDENTIALS_DIRECTORY`
  path is used.

## 5. Request pipeline in T6a2 (Python order kept)

`ServeHTTP(w, r)`:

0. Wrap `w` in a `reply` with `answered`, `cors` and `noStore` flags.
   `defer recoverPanic` re-panics `http.ErrAbortHandler`. Any other panic logs
   `ERROR internal error: panic`, then either replies 500 with the current flags or aborts if
   already answered.
1. `r.Method != "GET"` → **405** General, flags off. This comes before every guard, including
   HEAD, OPTIONS, CONNECT and lowercase `get`.
2. `raw := r.RequestURI`. Never use `r.URL`. `res := route.Classify(raw)`.
   `noStore = res.NoStore`.
   `hostOK = strings.HasPrefix(raw, "/") && r.Host ∈ allowed` (exact, case-sensitive).
   Absolute-form fails closed: divergence P4.
   `origins := r.Header.Values("Origin")`.
   `cors = hostOK && origins == ["null"] && res.CORSPath`.
3. `!hostOK || origins ∉ {[], ["null"]}` → **403** General.
4. `res.Status == 404 && strings.Contains(raw, "?")` → early **404**. Use the Preview table if
   `res.PreviewShape`, else General.
5. `res.Status == 400 || len(r.TransferEncoding) > 0 || r.Header["Content-Length"] ∉ {nil, ["0"]}`
   → **400** General.
6. `res.Status == 404` → late **404**, Preview table if `res.PreviewShape`.
7. Dispatch on `res.Kind`:
   - **View kinds** → `catalog.Answer(r.Context(), res)`. The JSON reply carries `noStore` OR
     `a.NoStore`. Errors use `a.Errors`.
   - **KindHealth** → `{"status":"ok","ready": Key() != ""}`.
   - **KindArtworkTMDB/Cache** → `Upstream.Image(r.Context(), "/api/v1/artwork/tmdb/{size}/{file}" | "/api/v1/artwork/{file}")`.
     On success, 200 with the media type (no parameters). `not_found` → 404. Any other error →
     503. Log `upstream artwork: <kind>`.
   - **KindPreviewV1/V2** → see the preview steps below.
   - **KindMedia** → `relay.MP4(r.Context(), args[0], r.Header.Values("Range"))`, then the media
     write (§6).
   - **KindHLS** → `relay.HLS(r.Context(), token, name, ranges)`.
     `a.Playlist` gives 200 `relay.PlaylistType` (no-store via route). `a.Media` gives the media
     write.

Preview steps:
- `ctx = context.WithoutCancel(r.Context())`. v2 adds `WithTimeout(ResolveV2)`.
- `loader` calls `Upstream.Do` with Path `/api/v1/trailer/<kind>/<n>`, Cap 64 KiB and Timeout
  5 s (v1) or ResolveV2 (v2), and returns `*upstream.Error` unchanged.
- `ResolveV1` or `OfferV2` then runs. On success, 200
  `{"schema_version": 1|2, "preview": {...}}`, with HLS sources first in v2.
- Errors: `*relay.Error` with Status 404/503 → the Preview table. Status 0 cannot happen here; if
  it does, abort with zero bytes.
- Log `upstream preview: <reason>`.
- Why the ctx is detached: Python completes `hold` even after the TV leaves, which affects
  revocation and overtaking. Detaching keeps the token table identical.

Relay construction in `New`:
- `relay.New(Config{Tokens, MP4: cfg.Media, Segments: cfg.Segments, Playlist: playlistFn, Now: Clock.Wall, ManifestTimeout: Timeouts.Manifest})`.
- `playlistFn` calls `Upstream.Do` with `{Path, Cap: ManifestCap, Accept: "application/vnd.apple.mpegurl", Types: MANIFEST_TYPES, SingleType: true, Timeout: Manifest}`
  and logs `upstream hls playlist: <kind>`.

Reply writer (`reply.json(status, body)`):
- Do nothing if already answered.
- Set the write deadline to now+ReplyWrite through `http.ResponseController`.
- Headers: `Content-Type: application/json; charset=utf-8`, `Content-Length: len`,
  `X-Content-Type-Options: nosniff`. Add `[Cache-Control: no-store]` and
  `[Access-Control-Allow-Origin: null, Vary: Origin]` as flagged. Set `w.Header()["Date"] = nil`.
- Body: skipped for HEAD (net/http also suppresses it).
- No header value ever comes from the request.

## 6. Exact failure and abort behaviour

`abort()` means `panic(http.ErrAbortHandler)`. Every path below has a test (§8).

| Situation | What goes on the wire | Log (fixed words) |
|---|---|---|
| net/http parser rejects (§3.2) | net/http fixed `text/plain` 400/431/501/505/417, `Connection: close` | none |
| Method ≠ GET | 405 General JSON, no CORS, no no-store | none |
| Host/Origin guard | 403 General (+no-store on bare paths); never CORS | none |
| Early/late 404, 400 refusals | per §5, Preview table under preview paths | none |
| View Missing / unavailable / refused / bad term / internal | 404 / 503 / 429 (Search/Title text) / 400 / 500 | catalog's `upstream <label>: <kind>`, `internal error: <word>` |
| Artwork | 200 / 404 (`not_found`) / 503 | `upstream artwork: <kind>` |
| Preview upstream 403/404/409 → else | 404 / 503 Preview table | `upstream preview: <kind>` |
| MP4/HLS refused before head (404/416/429/502) | General JSON with no-store | `upstream media: <reason>` / `upstream hls seg: <reason>` (502 only) |
| MP4/HLS `Status()==0` before head (TV left, revoked before head) | **zero bytes**, connection closed via abort, never an empty 200 | `media: client left` (Info) |
| Head (Known) | status, `Content-Type`, `Content-Length`, `[Content-Range]`, `[Accept-Ranges]`, `Cache-Control: no-store`, `X-Content-Type-Options: nosniff`; flushed under MediaWrite deadline | `media: <status>` (Info) |
| Head (CloseDelimited) | same minus Content-Length; `Transfer-Encoding: identity` set internally, so the wire has no TE, no CL and `Connection: close` | same |
| Copy returns nil (Known) | exactly Length bytes; connection reusable | none |
| Copy returns nil (CloseDelimited, incl. `Capped`) | bytes, then the server closes | none |
| Copy returns error (always Status 0) | abort: Known gives fewer than Content-Length bytes then FIN; CloseDelimited gives FIN, indistinguishable from the end (R10 TV gate); never a chunk terminator | `media stream ended: <reason>` (Info) |
| `Media.Close` | always `defer`red right after a successful MP4/HLS call. It runs on success, error, abort and panic | none |
| Panic before head / after head | 500 with current flags / abort | `internal error: panic` (Error) |
| Reply write hits deadline / TV gone | net/http closes the connection | none |
| net/http ErrorLog line | rewritten by the sanitiser to `WARNING connection error` or `WARNING accept error`; the original text is dropped | as stated |
| Shutdown | (1) `http.Server.Shutdown` with Drain: stop accepting, close idle keep-alives, wait for in-flight replies; (2) on timeout `http.Server.Close`; (3) `token.Table.Close` revokes, so streams end through stream's watcher, which also covers hijack-free media; (4) `catalog.Close`; (5) `upstream.Close`. Serve returns `http.ErrServerClosed`. Goroutines return to baseline. | `INFO shutting down` |

Cancellation rules (single source of truth):
- **Request ctx** goes to `relay.MP4`, `relay.HLS` and `Upstream.Image`. Per-request work stops
  when the TV leaves.
- **WithoutCancel(request ctx)** goes to `catalog.Answer` (cache flights publish as in Python) and
  to previews (the token table matches Python).
- Waits still end at the per-kind deadline.

## 7. Python differential admission (T6c)

- **Preconditions.**
  - The SHA-256 of the protected manifest at
    `/Users/kyle/.hermes/cache/scratch/holyarrs-old-proxy-baseline.json` equals
    `8c2d1a3b…7fd24b`, and all 73 files match. This is checked before and after every run.
  - The Python interpreter is the one the Pi module uses. Record its version.
- **Oracle** (`difftest/oracle/server.py`, stdlib only). It imports the unchanged `proxy` from
  `packages/holyarrs-tv-proxy/`, then calls
  `make_server(("127.0.0.1",0), upstream, environ={CREDENTIALS_DIRECTORY: tmp}, now=fake, clock=fake, resolve=fake, connect=fake_tls)`.
  A line-JSON control channel on stdin moves the fake clocks.
  - Limitation: Python reads `time.monotonic()` directly for request deadlines and flight limits.
    So the whole-handler differential covers **tiers, buckets and outcomes, not deadline timing**.
    Deadline timing stays covered by the T4 cache corpus and the T6a1/T6a2 unit gates.
- **Go side:** `server.New` with the same fake upstream (a recording `httptest` HolyArrs serving
  scripted scenario bodies) and a fake Clock, served on 127.0.0.1:0.
- **Comparison per request:**
  - Status.
  - Normalized header set: drop `Date`, `Connection` and `Server`; compare `Content-Type`,
    `Cache-Control`, ACAO, `Vary`, `X-Content-Type-Options`, `Content-Range` and `Accept-Ranges`
    exactly. On each side, Content-Length must equal the body length.
  - Decoded JSON, semantically, with arrays in order. Normalize: tokens to `T<n>` by first
    appearance; `dl-…` ids and keyed labels likewise; `generated_at` compared after mapping both
    sides through the fake wall clock.
  - The Go encoded size must be ≤ the contract cap.
  - The multiset of upstream calls (path and header names; the key compared only as "equals the
    test key").
  - Media: body sha256, framing mode, bytes received before EOF on abort scenarios.
- **Corpus.** Every `route.Kind`, crossed with:
  - fresh, stale and expired tiers;
  - each upstream error kind (401/403/404/400/409/429/5xx/timeout-as-unavailable);
  - unusable body;
  - Building/Pending/Absent;
  - bucket and slot refusals;
  - guard matrix (method, Host, Origin, query, TE chunked on 1.1, Content-Length);
  - preview v1/v2 sequences, reusing the T5c3 oracle seeds;
  - MP4 and HLS master/playlist/segment, including range, 3xx and type sniffing.

  Each scenario is generated from a seed. The committed seed plus three fresh coordinator seeds.
- **Admission rule.** Zero differences outside `difftest/divergences.json`. Each allowlist entry
  has an id, a class, a rationale and the Go test that pins the Go behaviour. An allowlist entry
  that the corpus never hits is reported, not silently kept. The initial allowlist:

| Id | Input class | Python | Go | Why admitted |
|---|---|---|---|---|
| P1 | malformed request line (tabs, extra spaces, non-ASCII whitespace), bad `%` escape in path, invalid header name/value, URI or headers over the limit, HTTP/0.9, version ≥ 2 | JSON 400 (or routed) | net/http plain 400/431/505 | refused either way, no echo, no upstream call (G13) |
| P2 | HTTP/1.1 without Host / with two Host headers | 403 JSON | plain 400 | refused either way |
| P3 | TE other than one `chunked` on 1.1; non-100 `Expect` | 400/403 JSON or routed | plain 501 / 417 | refused, no echo |
| P4 | absolute-form target | 403 or 404 depending on the Host header | 403 always (fail-closed; net/http hides the Host header) | never routable; status only |
| P5 | duplicate identical `Content-Length: 0` | 400 | served | no body, no smuggling (net/http frames by CL) |
| P6 | `Transfer-Encoding` on HTTP/1.0 | 400 | header dropped, served | net/http ignores TE on 1.0 and frames by CL |
| P7 | trailing spaces in Host/Origin values | 403 | trimmed, may pass | a browser cannot produce it; the DNS-rebinding defence holds |
| P8 | HTTP/1.1 keep-alive / response status line version | HTTP/1.0 close | HTTP/1.1 keep-alive | D1 frozen decision |
| C1 | MP4/segment revocation during open | 404 after setup timeout | 404 sooner | T5c3 report; same status |

## 8. Bounded strict-TDD slice order

Each slice has three steps:
1. A failing test against a compiling stub, recorded as `red-<n>.txt`. The failure must be
   behavioural, not a compile error.
2. Minimal code.
3. `green-<n>.txt` with the package suite.

Commands run from `packages/holyarrs-tv-proxy-go` with `-timeout 60s`.

**T6o (6 slices)**
1. Config validation and fixed errors (bad base URLs never echoed; nil Key/Dial → ErrConfig-style refusal).
2. Exact request bytes golden for an http base with a path prefix. Empty key → `ErrNoKey` with zero dials.
3. Head as sent: duplicates kept, chunked/CL flags. Body `SetReadDeadline`, no-drain `Close`, ctx end closes the connection.
4. TLS: https base with a test CA, `ServerName` = host, a bad certificate → `ErrTLS`.
5. Setup timeout and cancellation (connect hang, head hang). A 302 is returned, not followed.
6. Fuzz `path`/`rangeValue`: no dial for refused input, no CR/LF injection, error text never holds key/path/host.

**T6a1 (9 slices)**
1. Partition table pinned to §3.7. `New` refuses incomplete Config.
2. Part loader: decode/parse/nil → stale fallback; auth evicts; `upstream.Error` passthrough.
3. Absent (Gone, evicts older copy) and Unkept (Propagate, older copy kept, `Fetched` = Wall).
4. Deadlines per kind. `WithoutCancel`: a cancelled ctx still fetches and publishes. Loader error state → 500.
5. Home, HomePage, HomeV1 (same partition, keys `trending`/`popular`), Browse, Section, New/NewPage (+`NoStore` from `!Kept()`).
6. Search, people search, shelf: bucket paid only on a real fetch, 4 slots (none for the shelf), refusal 429 vs 503, upstream 429 counts as refused, bad term 400. The shelf flight outlives the 4 s request and publishes.
7. Title/Season: own bucket 24 at 6/s, 12 slots, own counter, final-path Absent → 404, non-final 404 → partial/503.
8. Downloads live/slow concurrency and partitions.
9. Race churn plus `Close` leak test (goroutines back to baseline, every fake body closed).

**T6a2 (11 slices)**
1. Frozen `http.Server` settings: Protocols HTTP/1 only, `DisableGeneralOptionsHandler`, timeouts, `MaxHeaderBytes`, ErrorLog sanitiser, `MaxConns` listener.
2. Reply writer: exact header sets, Date suppressed, HEAD, `answered` guard.
3. Guard and ordering table over raw TCP (G1, G17), including the early-404 invariant from §3.1.
4. Catalog dispatch, health, artwork (G2, G3).
5. Preview v1/v2: detached ctx, v2 3.5 s bound, Preview table (G9).
6. MP4 write: Known/CloseDelimited/Capped, abort, status-0 zero bytes (G4–G6).
7. HLS playlist and segment through `Segments` (G10).
8. Cancellation, leak, connection cap, view flight survives a TV disconnect (G7, G8, G15).
9. Panic, log sanitisation, parser-boundary fuzz, h2c refused (G11–G13, G16).
10. `Wire` and `KeyReader`: Python `read_key` parity table (256-byte cap, ASCII, strip set, pattern; rotation picked up on the next call).
11. Shutdown (G14).

**T6b (4 slices)**
1. Argv grammar and no-echo errors.
2. `tcp4` listen, bound port in the allowed set (port 0), startup log.
3. Signals → Shutdown → exit 0.
4. Key only through `CREDENTIALS_DIRECTORY`. A missing key starts with `ready:false`. `CGO_ENABLED=0 go build`.

**T6c (4 slices)**
1. Oracle plus manifest precondition.
2. Recording fake upstream and normalisers (red: a deliberately different Go answer must be flagged).
3. JSON-view corpus.
4. Preview/media/HLS corpus, allowlist enforcement, three-seed rerun.

**T6d (read-only)**
- gofmt, vet, `CGO_ENABLED=0 go build ./...`.
- `go test -race -count=3 ./...`.
- Fuzz smoke: server request bytes 60 s, origin 45 s, catalog loader 45 s.
- Goroutine-baseline sweeps.
- Log-marker sweep across the full suite.
- Heap gate: every partition filled to capacity with cap-size bodies, `HeapInuse` < 96 MiB.
- Connection/FD gate.
- Differential rerun.
- Protected-manifest check.

Fixes found here become new, separately owned tasks.

Rough size: T6o 6 slices, T6a1 9, T6a2 11, T6b 4, T6c 4. The T5c3 pace was about 7 slices plus
gates in one long session. On that basis, expect about one session each for T6o, T6b and T6c, and
1–2 sessions each for T6a1 and T6a2. This is uncertain.

## 9. Falsifiable gates

**Server (T6a2)**
- **G1 Guard order.** Each fails if any row differs:

  | Request (GET unless noted) | Expected |
  |---|---|
  | HEAD with a bad Host | 405 |
  | bad Host + `/tv/v1/media/x?` | 403 |
  | good Host + `/tv/v1/preview/movie:1?` + `TE: chunked` | 404 with the **Preview** body |
  | good Host + `/nope` + `TE: chunked` | 400 |
  | `/tv/v2/new` with no query | 400 |
  | `/tv/v2/new/x?a` | 404 |
  | `Origin: null` sent twice | 403 |
  | `Origin: https://a` | 403 |
  | `Host: LOCALHOST:P` | 403 |
  | `--allow-host` value | accepted |
  | `Content-Length: 0` | accepted |
  | `Content-Length: 5` with body | 400 |
  | `//healthz`, `/healthz/`, `/tv/v2/title/movie:1/../x` | 404 with no redirect |
- **G2 Header sets.** The exact header-name set per reply class (JSON 200/err, playlist,
  Known media, CloseDelimited media) has nothing extra. CORS appears iff host allowed ∧ Origin
  exactly `["null"]` ∧ CORS path, and also on refusals of CORS paths.
- **G3 no-store.** Set iff `route.NoStore` or a non-kept new.v2 answer.
- **G4 Framing.** A Known full copy is followed by a second request on the same connection that
  succeeds. CloseDelimited: the wire has no CL and no TE, has `Connection: close`, and EOF follows
  the body. A tiny (10 B) CloseDelimited body still has no CL. Capped stops at exactly the cap.
- **G5 Abort.** Upstream fails after N bytes, so the client reads N < CL bytes then EOF. The bytes
  `0\r\n\r\n` never appear after the head. The connection is not reused. Captured ErrorLog is
  empty.
- **G6 Status 0.** Status 0 before the head gives zero bytes on the wire.
- **G7 Disconnect.** Client closes mid-copy. Within 1 s: `Media.Close` ran, relay slots `InUse()==0`,
  fake upstream body closed, goroutines back to baseline. A stream longer than ReadHeader+Idle
  (shortened Timeouts) is **not** cut.
- **G8 Flight survives.** Client disconnects during a view fetch. The upstream call completes,
  the next identical request is a cache hit, and the upstream call count is unchanged.
- **G9 Preview.** A hanging upstream on v2 gives 503 Preview at 3.5 s ± 0.3 s (shortened
  ResolveV2 scaled likewise). A disconnect during v1 still leaves the token held, matching the
  oracle state.
- **G10 Segments.** The segment opener receives only `source.Request.Path()` values. A
  request-supplied path never reaches it (fuzz). Range is forwarded verbatim.
- **G11 Logs.** Across the full suite, every captured log line matches the fixed allowlist
  regexes, and none contains the key, a token, a query term, a request path beyond fixed words,
  the upstream host/path, or the client address.
- **G12 Panic.** A panic before the head gives 500 JSON with the flags. A panic after the head
  aborts.
- **G13 Parser-boundary fuzz.** Random request bytes carrying a secret marker get either a contract
  JSON reply or a net/http fixed reply in {400, 431, 501, 505, 417}. The marker is never echoed.
  The upstream call count is 0 for every non-routed or refused request.
- **G14 Shutdown.** With an active stream and an idle keep-alive, Shutdown returns within
  Drain + 1 s. Serve returns `ErrServerClosed`. The token table is closed. Goroutines return to
  baseline.
- **G15 Connection cap.** With MaxConns+10 concurrent connections, at most MaxConns are served at
  once, and the process's open FDs stay under 200.
- **G16 HTTP/2.** The `PRI * HTTP/2.0` preface is not served as h2.
- **G17 Absolute-form.** 403, never CORS.

**Catalog (T6a1)**
- **C1 Partition isolation.** 65 distinct browse categories leave every home key `Has()`.
- **C2 Data pin.** The partition table equals §3.7 exactly.
- **C3 Absent.** Absent evicts the stale copy, so no stale serve follows.
- **C4 Unkept.** Unkept does not evict, does not cache, and its `Fetched` equals the injected
  Wall.
- **C5 Auth.** An auth failure means no stale copy is ever served afterwards.
- **C6/C7 Refusals.** Bucket and slot refusal arithmetic matches Python's `Bucket` with the
  injected clock. The two wording tables are used.
- **C8 Deadlines.** Each deadline matches the injected Mono to the millisecond.
- **C9 Detached ctx.** A cancelled ctx still publishes.
- **C10 Parser panic.** A panic inside a parser gives 500, not 503.

**Origin (T6o)**
- **O-gold.** The request bytes are byte-identical to the golden.
- **O-nokey.** With no key, zero dials.
- **O-3xx.** A 3xx is returned with the status kept, and nothing is followed.
- **O-err.** An error string never contains the key, path or host.

**Process (T6b)**
- **B-argv.** Bad argv exits 2, and stderr contains no argv byte.
- **B-tcp4.** `--listen 0.0.0.0` does not accept on `[::1]`.
- **B-port0.** With port 0, the Host `127.0.0.1:<bound>` passes the guard.

**Pi (T7/T9, recorded here so they get an owner)**
- The service starts and serves under the exact unit hardening. Go's startup `setrlimit`
  (`~@resources`) must fail only with EPERM.
- `GOMEMLIMIT` ≈ 96 MiB stays under `MemoryMax=128M`.
- Pure-Go DNS through 192.168.50.9/.1.
- TLS roots from `/etc/ssl/certs` under `ProtectSystem=strict`.
- The R10 TV gates: MP4 range, close-delimited playback, HLS G0 picture and sound.

## 10. Risks

1. **net/http parser divergences (P1–P7).** Accepted in place of a custom HTTP/1.1 parser, which
   would be a larger attack surface. Mitigated by G13 and the allowlist. Not verified yet: whether
   Go 1.26 still accepts obs-fold continuation lines in request headers. T6a2 slice 3 must add a
   row for it.
2. **CloseDelimited abort looks like a clean end.** This is inherent to the framing. Only the
   real-TV R10 gate can accept it.
3. **Detached contexts keep upstream work going after the TV leaves.** This matches Python.
   Bounded by flight dedup, partitions, limits and deadlines.
4. **`MaxConns=64` is new behaviour.** Python was limited only by `TasksMax`. Too low a cap stalls
   a TV that opens many keep-alives. Mitigated by the 10 s Idle timeout and G15. Revisit with live
   numbers.
5. **The oracle cannot fake Python deadlines.** Timing semantics are therefore proven by Go unit
   tests and the T4 corpus, not by the whole-handler differential.
6. **Leak checks count goroutines** (no goleak). They can be flaky. Use bounded polling with a
   full stack dump on failure.
7. **The T5c2 head-normalisation gap** (trailing whitespace, obs-fold in upstream responses) now
   also applies to segments, because T6o reuses the parser. One fix in the shared parser would
   cover both, but it needs separate ownership.
8. **Heap under `MemoryMax=128M`.** The worst case is several cache partitions full of parsed
   cap-size bodies. The T6d heap gate decides. If it fails, the fix is entry sizing, not timeouts.
9. **The `internal/catalog` boundary needs a ledger amendment.** Fallback in §2.
