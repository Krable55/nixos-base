# article-epub

Turns a list of article URLs into one multi-chapter, text-only EPUB 3 file.
Rust (Axum + Tokio + Reqwest/rustls + dom_smoothie + Ammonia + epub-builder).

## API

### `GET /healthz`
`200 ok`

### `POST /v1/digests`
Request (`Content-Type: application/json`, body ≤ 64 KiB):

```json
{ "title": "Morning Reads", "urls": ["https://example.com/a", "https://example.org/b"] }
```

- `title`: 1–200 characters (after trimming).
- `urls`: 1–30 absolute `http`/`https` URLs. Order is preserved; duplicates are kept.

| Status | Meaning | Body |
|---|---|---|
| `200` | At least one article succeeded | `application/epub+zip` |
| `400` | Invalid request (bad JSON, bad title, 0 or >30 URLs, non-http(s) URL) | `{"error": "..."}` |
| `413` | Body too large | – |
| `415` | `Content-Type` is not `application/json` (or `application/*+json`) | `{"error": "..."}` |
| `422` | Every URL failed | `{"error": "...", "failures": [{"url": "...", "reason": "..."}]}` |
| `500` | EPUB assembly failed | `{"error": "..."}` |
| `503` | Too many digests in flight; `Retry-After: 5` | `{"error": "..."}` |

`422` also carries `X-Digest-Succeeded: 0` and `X-Digest-Failures: <n>`. URLs with `user:pass@` are rejected with `400` (never echoed).

Success headers:

- `Content-Disposition: attachment; filename="<slug-of-title>.epub"`
- `X-Digest-Succeeded: <n>` — chapters built
- `X-Digest-Failures: <n>` — URLs that could not be included (0 when all worked)

Chapter layout: one chapter per successful article, in input order (title, byline when found,
source URL, text). If any URL failed, a final **Not included** chapter lists each failed URL and
reason. A navigation TOC lists all chapters.

Content is text-only: images are removed and their `alt` text is kept as `[Image: …]`.
Scripts, styles, iframes, forms, event handlers and `javascript:` links are stripped.

### curl

```sh
curl -sS -D headers.txt -o digest.epub \
  -H 'Content-Type: application/json' \
  -d '{"title":"Morning Reads","urls":["https://example.com/a","https://example.org/b"]}' \
  http://localhost:8080/v1/digests
grep -i '^x-digest' headers.txt
```

### n8n

HTTP Request node:

- Method `POST`, URL `http://article-epub:8080/v1/digests`
- Send Body → JSON → `{{ { title: $json.title, urls: $json.urls } }}` (expression mode)
- Options → Response → Response Format **File**, Put Output in Field `data`
- Options → Response → **Include Response Headers and Status** on
- Options → **Never Error** off for 4xx/5xx handling, or on and branch on `{{$json.statusCode}}`

n8n status handling: with **Never Error** on, branch on `{{$json.statusCode}}`: `200` → use `data` (check `x-digest-failures` > 0 for a partial digest); `422` → nothing usable, read `failures`; `503` → wait `retry-after` seconds and retry; `400`/`415` → fix the request. With it off, 4xx/5xx fail the node (use the error output / retry-on-fail for 503).

Use `{{ $json.headers['x-digest-failures'] }}` to flag partial digests. The binary `data` field
can go straight to an email, Kindle or storage node (name it `digest.epub`).

## Fetch policy (production)

Enforced on the first request **and on every redirect** (redirects are followed manually):

- Schemes: `http`, `https` only. No `user:pass@` credentials.
- Ports: 80 and 443 only.
- Hostnames: `localhost`, `*.localhost`, `*.local`, `*.localdomain`, `*.internal`, `*.home`, `*.lan` rejected.
- Addresses: only globally routable IPv4. Blocked: `0/8`, `10/8`, `100.64/10`, `127/8`,
  `169.254/16`, `172.16/12`, `192.0.0/24`, `192.0.2/24`, `192.88.99/24`, `192.168/16`,
  `198.18/15`, `198.51.100/24`, `203.0.113/24`, `224/4`, `240/4`. **All IPv6 is blocked**
  (including IPv4-mapped and NAT64). Decimal/hex/octal IPv4 forms are normalised before checking.
- DNS: a custom resolver filters results through the same classifier, and the client connects only
  to the filtered addresses (no resolve-then-reconnect gap, so DNS rebinding cannot reach private space).
- Proxies: disabled (`no_proxy`), environment proxy variables are ignored.
- Limits (defaults): 5 redirects, 2 MiB decoded response, 15 s per article, 90 s per request,
  4 concurrent fetches service-wide. Content types other than HTML/XHTML/plain are rejected.

Environment tunables (cannot relax address rules): `ARTICLE_EPUB_BIND` (default `0.0.0.0:8080`),
`ARTICLE_EPUB_MAX_REDIRECTS` (≤10), `ARTICLE_EPUB_MAX_RESPONSE_BYTES` (≤16 MiB),
`ARTICLE_EPUB_ARTICLE_TIMEOUT_SECS`, `ARTICLE_EPUB_REQUEST_DEADLINE_SECS`,
`ARTICLE_EPUB_CONCURRENCY` (1–16), `ARTICLE_EPUB_MAX_INFLIGHT_DIGESTS` (1–16, default 2).

Extraction runs in a separate `article-epub-extract` process (must sit next to `article-epub`; the Containerfile copies both): killed after a 20 s wall timeout, 10 s CPU (`RLIMIT_CPU`) and, on Linux, 1 GiB address space (`RLIMIT_AS`); other Unixes use an in-worker RSS watchdog instead. Limit-setup failure fails closed. Parsed DOM is also capped at 100,000 nodes, 50,000 attributes and depth 256 ("document too complex"). Chapter sources, failure lists and fallback titles show origin+path only (no query/fragment); same-page `#fragment` links are stripped. SIGINT and SIGTERM shut down gracefully.

Test-only constructors (`loopback_only_for_tests`, `production_with_ports_for_tests`, `Fetcher::with_static_dns_for_tests`) exist only under `cfg(test)` or the non-default `test-support` feature; address/port rules are private fields.

## Develop

```sh
cargo fmt --check
cargo clippy --all-targets -- -D warnings
cargo test
```

Tests cover the SSRF classifier, URL policy, redirect handling, size/time/concurrency caps,
extraction/sanitising, EPUB ZIP structure and the HTTP contract.

## Container

```sh
podman build -f Containerfile -t article-epub .
podman run --rm --read-only --cap-drop=ALL --security-opt no-new-privileges \
  -p 8080:8080 article-epub
```

Runtime is `gcr.io/distroless/cc-debian12:nonroot` (UID 65532, no shell, no package manager,
CA certificates included). The service writes nothing to disk, so `--read-only` works.
There is no in-image healthcheck (no shell/curl): probe `GET /healthz` externally.

## Known limits (v1)

- No JavaScript rendering; client-side-rendered pages usually fail extraction.
- No paywall/login support; text only (no cover or images); no per-request language setting.
- Resolved-address filtering relies on the system resolver; IPv6-only sites are unreachable by design.
- Egress network policy (firewalling the container) is still recommended as defence in depth.
- Digest is built in memory; no auth or rate limiting — put it behind a trusted network or proxy.
