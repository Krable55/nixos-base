# QR pairing for the TV app — plan (not started)

Status: **parked**. Design settled, nothing built. This file records the decision
and the open questions so the work can restart without re-deriving it.

## Problem

`docs/pi4-holyarrs-tv-proxy.md` (Limits) states it plainly: any device on
`192.168.50.0/24` can read titles, artwork and previews. There is no client
authentication. The `Host` and `Origin` checks block browser cross-site requests,
not other LAN programs.

Goal: give the TV a per-device credential for **the proxy**, provisioned by a QR
code, approved by a signed-in person on their phone.

Non-goal: changing how the proxy authenticates to HolyArrs. The upstream API key
stays in `secrets/pi4/holyarrs-tv/api-key.age` and keeps arriving through agenix.

## Shape

RFC 8628 (OAuth Device Authorization Grant), the pattern Spotify/YouTube/Netflix
use. The QR carries a **URL, never a credential**. The token comes back over the
TV's own polling channel, so photographing the screen gains nothing.

    TV              shows QR of the verification URL + short user code
    phone           opens it, already signed in to HolyArrs, taps Approve
    approval        travels to the proxy
    TV              has been polling; poll flips to approved and returns a token

## Two variants

### A. Proxy-only (simpler)

QR points at `http://pi4.local:5410/pair?code=XXXX`. The phone opens the proxy
directly: same LAN, `Host` already allowlisted, and a top-level GET navigation
sends no `Origin`, so `proxy.py:615` admits it with no guard changes.

Cost: approval means "someone on the LAN opened the URL". No identity. A speed
bump, not SSO — but still strictly better than today's nothing.

### B. HolyArrs plugin as the approval surface (stronger)

A dev-installed plugin adds a page under Plugins. The phone opens it already
signed in, so HolyArrs knows **who** approved. The page reaches its backend
through the API bridge, and the backend POSTs the approval to the proxy.

This is the variant that earns the identity Spotify gets from its auth server.

**Decision: build A first.** It is self-contained in code we own and already
test. B is a later upgrade that swaps the approval surface without changing the
token model or the TV side.

## Why not other routes

Ruled out against the published plugin docs, all four load-bearing:

- A plugin cannot listen on a port. "It talks to HolyArrs over plain HTTP, never
  by listening on a port." So it cannot be what the TV polls.
- A plugin cannot mint API keys. Accounts, sign-in and **API keys** are in the
  always-closed set; any such request answers 403, whatever it asks for.
- A plugin cannot open a camera. Sandbox filesystem access is enumerated and
  excludes `/dev/video*`; the page iframe is `sandbox="allow-scripts allow-forms"`
  with `allow=""`.
- Nothing needs to scan. The TV has no camera, the server has no camera, the Pi
  has no camera. The phone's OS scanner is the only scanner, which forces the
  direction: TV displays, phone scans.

Forking HolyArrs was considered and rejected. AGPL-3.0 permits it, but the repo
is ~104 MB / 8,632 files and would carry a permanent rebase burden to add one
button — and a fork does not help, because the sandbox limits are enforced by
Landlock and cgroups in the host kernel, not by HolyArrs code. `dev-mode` +
`dev-install` already allow an unsigned local plugin, so variant B needs no fork,
no PR to their repo and no signing review.

## Work

### Proxy (`packages/holyarrs-tv-proxy/`)

New module, likely `pair.py`, plus route registration in `proxy.py`:

- `POST /tv/v2/pair/start` — TV asks. Returns `user_code` (short, screen-safe
  alphabet), `device_code` (secret, TV only), `verification_uri`, `expires_in`,
  `interval`.
- `GET /tv/v2/pair/poll` — TV polls with `device_code`. Answers
  `authorization_pending`, `slow_down`, `expired_token`, `denied`, or the token.
- `GET /pair?code=XXXX` — the phone-facing approval page. Serves HTML, which is
  new for this proxy; everything else is JSON.
- `POST /pair/approve` — the button target.
- Token store in memory, same discipline as the existing preview-token store in
  `media.py`.
- Every later `/tv/v2/*` request carries the device token once pairing exists.
  **Needs a compatibility window** so an unpaired TV is not locked out mid-rollout.

Follow the conventions already in the proxy: exact-target query matching, 400
before any upstream call, `Cache-Control: no-store`, keyed digests in log lines,
and no secret in any log.

### TV app (`/Users/kyle/Desktop/holyarrs-tv`)

- Pairing screen: QR plus the short code as fallback.
- QR generation must be ES5, no dependencies, drawn to canvas — the bundle is a
  single ES5 IIFE against a Chrome 38 floor with no polyfills.
- Poll loop honouring `interval` and `slow_down`.
- Token persistence across app restarts; re-pair path when it is rejected.

### Tests

- Unit tests in `tests/holyarrs-tv-proxy/` for the full grant state machine,
  including expiry, replay and the denied path.
- Extend `holyarrs-tv-runtime-check` with a pairing probe.
- A T6-style live gate: pair the real TV end to end, then grep the journal to
  confirm no token or code was logged.

## Open questions

- Q1 — Token lifetime, and whether it refreshes or is permanent until revoked.
- Q2 — Revocation surface. Probably a list of paired devices somewhere, but the
  proxy has no UI today and adding one is its own decision.
- Q3 — Rate limiting on `/pair/approve` so the LAN exposure in variant A is
  bounded. At minimum: short expiry, one outstanding code at a time.
- Q4 — Does the compatibility window default open (unpaired TVs still work) or
  closed? Open is safer to roll out, weaker as a security control.
- Q5 (variant B only) — Is the bridge restricted to the owner, as the media
  player is in 1.3.0? Unverified; would decide whether household members can pair
  their own devices. Check `app/backend/internal/plugins/hooks/pages.go`.

## Risk on variant B

The API bridge it depends on is **undocumented**. `plugin-api.md` describes only
the player `postMessage` protocol. The general bridge was read out of `main` at
`app/frontend/src/routes/plugins/[plugin]/[page]/+page.svelte:74-78`:

    const call = bridgeCall(e, win);
    api.post(`/plugin-pages/${plugin}/call`, { method, path, body })

Undocumented means unversioned — it can change in a point release with no
deprecation. Do not build B on it without pinning a HolyArrs version and adding a
test that fails loudly when the bridge moves.
