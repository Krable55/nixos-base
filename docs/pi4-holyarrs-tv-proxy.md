# HolyArrs TV proxy on the Pi

Read-only proxy so the TV can show titles, artwork and trailer previews without holding the
HolyArrs API key.

| Item | Value |
| --- | --- |
| Service | `holyarrs-tv-proxy.service` |
| Listens | `0.0.0.0:5410`, firewall open on `end0` and `wlan0` only |
| Upstream | `http://192.168.50.154:6262` |
| Accepted `Host` | `pi4.local:5410`, `192.168.50.238:5410`, loopback |
| Encrypted key | `secrets/pi4/holyarrs-tv/api-key.age`, recipients `kyle` and `pi4` |
| Decrypted key | `/run/agenix/holyarrs-tv-api-key` on the Pi (root, `0400`) |

Git and the Nix store hold only the encrypted key. It is never in the SD image, arguments or
environment variables. Agenix decrypts it on the Pi with the SSH host key, and systemd passes it to
the service with `LoadCredential`.

## 1. Create the encrypted key (once, on your workstation)

Create a **read-only** key in HolyArrs. The proxy does not check the key's role, so never use an
admin key.

In your own interactive terminal, from the repository root, run:

    EDITOR='vim -N -u NONE -i NONE -n' nix run --inputs-from . agenix -- -e secrets/pi4/holyarrs-tv/api-key.age

- Vim opens an empty temporary file. Press `i`, paste the key on one line, press `Esc`, type `:wq`.
- Agenix encrypts the file for `kyle` and `pi4`, then deletes the temporary file.
- Quitting with `:q!` creates nothing.
- Type the key only inside Vim: never in the command, a shell prompt or a chat.
- Do not pipe into the command or run it without a terminal. Agenix then reads standard input.
- Clear your clipboard afterwards.

Then track the ciphertext (flakes ignore untracked files) and check that the Pi config builds:

    git add secrets/pi4/holyarrs-tv/api-key.age
    nix eval --impure --json --file tests/pi4-holyarrs-tv-proxy-deploy.nix

Until the file exists, that check and any `pi4` build fail.

## 2. Deploy

    colmena apply --on pi4

## 3. Check (on the Pi)

    holyarrs-tv-runtime-check no-key
    holyarrs-tv-runtime-check with-key

`no-key` starts its own keyless proxy on a loopback port. `with-key` checks the running service.
Both also check the two `home.v2` routes, `/tv/v2/browse` and `/tv/v2/search`, and print no body.
From another LAN machine, in a repository checkout:

    tests/pi4-holyarrs-tv-proxy-runtime.sh with-key http://pi4.local:5410

## Trailer previews

| Route | Answer |
| --- | --- |
| `GET /tv/v1/preview/{movie\|show}:{tmdb_id}` | `preview.url`, `preview.expires_in` (seconds), `preview.audio` |
| `GET /tv/v1/media/{token}` | the video, relayed from `googlevideo.com` as `video/mp4` |
| `GET /tv/v2/preview/{movie\|show}:{tmdb_id}` | `preview.expires_in`, `preview.sources` (`hls` first, then `mp4`) |
| `GET /tv/v1/hls/{token}/m.m3u8` | master playlist written by the proxy: one AVC variant, one AAC rendition |
| `GET /tv/v1/hls/{token}/v.m3u8`, `a.m3u8` | that rendition's playlist, rewritten to local paths |
| `GET /tv/v1/hls/{token}/{v\|a}/{n}`, `{v\|a}/i` | segment `n`, or the init segment if the playlist names one |

- Preview answers CORS for `Origin: null`. Media sends **no CORS headers**: use it as a video
  source, not with `fetch` or `crossorigin`.
- Both send `Cache-Control: no-store`. Any query string is 404.
- Preview errors: 404 (no preview), 503 (cannot resolve).
- Media errors: 404 (unknown or expired token), 416 (bad `Range`), 429 (limit reached),
  502 (video unavailable). A failure after the headers only closes the connection.

| Limit | Value |
| --- | --- |
| Live tokens | one; a different title revokes the older one |
| Token lifetime | at most 20 minutes, ending 10 minutes before the upstream URL expires |
| Upstream URL | refused if it expires in under 11 minutes |
| Media responses at once | 2 |
| Bytes | 64 MiB per response, 256 MiB per token |
| `Range` | one `bytes=N-` or `bytes=N-M` |
| Timeouts | 5 s to the start of the answer, 20 s idle |
| Redirects | 3, each re-checked |
| Service | `MemoryMax=128M`, `CPUQuota=50%`, `TasksMax=128`, `LimitNOFILE=256` |

## Explore home (home.v2)

| Route | Answer |
| --- | --- |
| `GET /tv/v2/home?type={all\|movies\|shows}` | `titles`, `hero`, `strip`, first 6 `rows` plus the streaming row, `more` |
| `GET /tv/v2/home/rows?type={all\|movies\|shows}&page={1..5}` | next 4 `rows` with their `titles`, `more` |

- These two exact targets are the only ones that may carry a query. Another order, an extra
  parameter or another value is 400. Without any query the path is 404.
- CORS, redirect, error and Host rules are those of `/tv/v1/home`, which is unchanged.
- The rows are those of the **key owner's** Explore, including "Because you have ..." rows. Anyone
  on the home LAN can read them. Use a separate HolyArrs account for the key to avoid that.
- Upstream: `explore/head`, `explore/tail?page=n`, `explore/strip` and `explore/service-top`.
  `head`, `tail` and `service-top` send `region=US`. `services` is never sent: on the head it would
  overwrite the owner's saved choice.
- HolyArrs counts the head and tail rows it answers as "shown", including tail pages the proxy
  reads only to place later rows. A head read also records the owner's hero titles as shown.
  The TV and the owner's browser share HolyArrs' service list rate limit.

### Paging

- Home and its pages are one list: the head's rows, then the tail's, in upstream order. A row sent
  by both (same upstream id) appears once. Home holds rows 1 to 6; page `n` holds the next 4 after
  page `n - 1`.
- The streaming row (`id` `top_services`) is on home only, is extra (so home holds up to 7 rows)
  and does not count in page positions.
- Follow `more`. At most 5 pages, so **26 rows plus the streaming row**. Rows after those are not
  served.
- A page is 503 if a tail page needed to place its rows is unavailable (no fresh or stale copy):
  rows are never skipped to fill it. A home with fewer than 6 rows for that reason says
  `more: false`.
- A row `id` depends only on its upstream id: it is that id if it matches
  `^[a-z0-9][a-z0-9_:-]{0,63}$`, otherwise a cleaned form with a digest.
- Positions hold while the cached upstream answers do. If HolyArrs rebuilds its rows between two
  requests, a row can move: the TV must drop a row whose `id` it already holds, and a moved row can
  be missed until the next home.

### Fields

- Titles appear once in `titles`; `hero` and `rows` refer to them by id. The YouTube trailer key
  becomes `trailer: true`. Ask ids and Library ids are not sent.
- `fresh` (the card's strip) is on each `hero` entry and row item, not in `titles`: the same title
  can carry a strip in one row and none in another.
- `layout` is `wide`, `ranked` (the streaming row) or `poster` (that row when the list is not a
  ranking). `tiles` and `banner` are not sent.
- The streaming row shows the first service with a list, in HolyArrs' order.
- A `strip` tile may carry `to`, the Browse target it opens: `{"type": "movies", "cat": "superheroes"}`
  or `{"type": "all", "genre": 28}`. It is an addition: `schema_version` stays 2, and a tile without
  `to` opens nothing. The proxy fills it from the upstream tile fields, **not derived from the tile `id`**
  (the id is slugged and numbered):
  - `category` matching `^[a-z0-9-]{1,40}$` gives `cat`, with the home `type`.
  - Otherwise an integer `genre` from 1 to 999999 gives `genre`. Under `movies` and `shows` the
    `type` is the home type. Under `all` it is `all` if the tile says `both: true`, else `movies` or
    `shows` from its `kind` (as the HolyArrs web does). A tile with no usable kind gets no `to`.
  - A tile with a `mood` gets no `to` (the web opens a mood view there; the TV has none).
  - Anything else: no `to`.
- `attribution` on the streaming row is the list provider's notice. **The TV must show it with that
  row.** It is plain text of at most 120. If the upstream text holds anything like an address or a
  credential (URL, host, IP, e-mail, `key=`, bearer or long token), it is left out whole. A service
  whose name does is passed over.

| Field | Cap |
| --- | --- |
| `hero`, `strip` | 6, 12 |
| `rows` | 6 and the streaming row (home), 4 (page); `items` 20, `ranked` 10 |
| `title`, `summary`, `genres` | 200, 320 (cut between words), 3 x 24 |
| `heading`, `subtitle`, `badge`, `fresh.text` | 60, 80, 24, 24 |
| `kicker`, `label`, `service.name`, `attribution` | 32, 32, 32, 120 |
| Home answer | above 240 KiB every row keeps fewer items (contract limit 256 KiB) |
| Page answer | above 120 KiB every row keeps fewer items (contract limit 128 KiB) |

### Cache

- Each upstream answer is cached on its own: fresh 120 s, then served stale for up to 24 h if the
  refresh fails. At most 512 entries; the least recently used leaves first.
- One call per entry is in flight at a time, and every request that wants it shares it. A call is
  limited to 5 s, and so is a home or page request's total wait.
- `source` is `stale` if any part used is old, else `partial` if the tail or strip failed
  (home; an unavailable or empty top list only omits the streaming row and stays `live`), HolyArrs is still building, or items were dropped for size.
- 503 if there is no head, no needed tail page (page), or no usable home row. A page past the end
  is 200 with no rows. A key refused with 401 or 403 drops the cached part.

Known gaps: rows after the 26th are not reachable. No row is marked `partial` or `downloading`,
because Explore cards do not carry those states.

## HLS relay

Used when HolyArrs answers `type=hls` with a `proxy_url`. `/tv/v1/preview` and `/tv/v1/media`
are unchanged.

- A `sources` item has `type`, `url`, `audio`; `hls` also has `width` and `height`.
- If the master cannot be used, v2 offers MP4 only. With neither source it answers 404.
- Landscape only: if HolyArrs declares `width` and `height` with a ratio under 1.50, v2 offers
  neither source and answers 404. Without both dimensions, the MP4 is offered as before. v1 does
  not apply this rule.
- v1 and v2 share one token per title, its lifetime and its byte allowance.
- The variant is AVC with AAC, 360 to 720 lines, at most 4 Mbit/s and 60 frames per second.
  Its width / height must be at least 1.50, with no narrower fallback. Then nearest 16:9 (to one
  decimal) wins, then nearest 720 lines, then lowest bandwidth.
  VP9, AV1, HEVC and subtitles are never offered. No adaptive bitrate.
- The TV sees only relative local URIs. HolyArrs paths and its stream token stay in memory.
- Only the configured upstream is asked, with the key, and redirects are never followed.
- A segment can be requested only after its playlist.
- HolyArrs sends segments as `application/octet-stream`. The proxy sets the type from the first
  bytes (MPEG-TS, fMP4 or packed AAC) and refuses anything else with 502.
- HolyArrs ignores `Range` and sends no `Content-Length` for the segments probed. The proxy then
  sends none either, so a segment cut short is not detectable by length.
- HLS routes send `Cache-Control: no-store` and no CORS headers. Any query is 404. GET only.
- Errors: 404 (unknown path, token or index), 416, 429, 502.

| HLS limit | Value |
| --- | --- |
| v2 resolve | 3.5 s for the trailer lookup and master together |
| Playlists | 256 KiB, 2 s, 1000 segments, 900 s, VOD only, no encryption or byte ranges |
| Playlist requests at once | 2 |
| Segment responses at once | 4, counted apart from MP4 |
| Segment size | 16 MiB per response, within the 256 MiB per token |
| Segment timeouts | 5 s to the answer headers, 20 s idle |

## HLS deployment gate: PENDING

Native HLS playback with a separate audio rendition has **not** been proven on the TV (gate G0).
No v1 client uses these routes. Do not point the TV at `/tv/v2/preview` until G0 passes with
picture and sound, using MPEG-TS video and packed AAC audio. If the TV also sends `HEAD` for
playlists, the proxy answers 405 today.

## T7: live Pi HLS probe

On the Pi, after deploy (needs a title with a saved HLS trailer; prints no token):

    holyarrs-tv-runtime-check hls

Or from a LAN machine:

    tests/pi4-holyarrs-tv-proxy-runtime.sh hls http://pi4.local:5410 movie:1003596

Pass: it ends with `PASS hls`. Then run the T6 range probe, and on the Pi:

    sudo journalctl -u holyarrs-tv-proxy -b -o cat | grep -c 'hls seg: 200'
    sudo journalctl -u holyarrs-tv-proxy -b -o cat |
      grep -ciE 'hak_|/tv/v1/(media|hls)/|https?://|googlevideo|videoplayback|api/v1/trailer/stream|[A-Za-z0-9_-]{32}'

Pass: the first count is above `0` and the second is `0`.

## Network egress

The proxy fetches video from public addresses, so systemd no longer denies every address.

- `IPAddressAllow`: `localhost`, `192.168.50.0/24`.
- `IPAddressDeny`: `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10`,
  `169.254.0.0/16`, `fc00::/7`, `fe80::/10`.
- An Allow match wins over Deny. So HolyArrs on the LAN passes although `192.168.0.0/16` is denied.
- Every other address passes this filter, including all public ones.
- The proxy itself connects for video only over HTTPS to `googlevideo.com` subdomains, only to
  public addresses, with the certificate verified. It never sends the API key there.
- The filter also applies to incoming connections. Public source addresses are no longer refused by
  systemd, only by the firewall (`end0`, `wlan0`). Do not forward port 5410 on the router.
- Name lookups go through `nscd`, outside this filter.

## T4 waiver (approved)

The originally planned T4 test, a NixOS VM with a fake `googlevideo` server, is **waived**.
The substitute is the deterministic unit/eval suite (see Tests) **plus** the mandatory T6 live Pi
range probe. Only the live probe validates the real target path: Pi kernel, systemd, TLS, DNS and
Google's IP binding of video URLs. The unit/eval suite alone does not replace T4.

## T6: live Pi gate (mandatory, after deploy)

T6 passes only if every check below passes. Run it again after a change to the proxy or its service.

### Resolve and range (on a LAN machine)

Needs `curl` and `python3`, and no key. Use a title that has a saved trailer.

    base=http://pi4.local:5410
    body=$(mktemp)
    curl -sS -o "$body" -w 'resolve %{http_code}\n' -H 'Origin: null' "$base/tv/v1/preview/movie:603"
    path=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["preview"]["url"])' "$body")
    curl -sS -D - -o /dev/null -H 'Origin: null' -H 'Range: bytes=0-1023' "$base$path"
    rm -f "$body"

| Check | Pass |
| --- | --- |
| Resolve endpoint | `resolve 200` |
| Media range | status `206` |
| Media type | `Content-Type: video/mp4` |
| Media length | `Content-Length: 1024` or less |
| CORS | no `Access-Control-Allow-Origin` on the media answer |

### TV playback and rapid-focus cleanup (at the TV)

1. Focus a title that has a trailer and wait. Its preview plays.
2. Move focus across at least five such titles within about five seconds, then stop.
   Only the last focused title plays, with no picture or sound from an earlier one.
3. Repeat step 2 three times. The last title still plays each time.
4. Leave the title screen. Playback and sound stop.
5. Wait 30 seconds, then run this on the Pi. It prints no connection:

       ss -Htn state established '( sport = :5410 )'

### Service logs (on the Pi, after the checks above)

    sudo journalctl -u holyarrs-tv-proxy -b -o cat | grep -c 'media: 206'
    sudo journalctl -u holyarrs-tv-proxy -b -o cat |
      grep -ciE 'hak_|/tv/v1/media/|https?://|googlevideo|videoplayback|[A-Za-z0-9_-]{32}'

Pass: the first count is above `0` (the log covers the probe) and the second is `0`: no token, URL
or key. If the second is not `0`, T6 fails. Do not paste the matching lines anywhere.

For a 502, read the reason on the Pi:

    journalctl -u holyarrs-tv-proxy -n 20
    systemctl show holyarrs-tv-proxy -p IPAddressAllow -p IPAddressDeny -p TasksMax

## Rotate the key

Run the command from step 1 again. It needs your `kyle` private key to open the existing file; add
`-i <path to that key>` if it is not `~/.ssh/id_ed25519`. Replace the line, save, deploy, then:

    sudo systemctl restart holyarrs-tv-proxy

## After reinstalling the Pi

A reinstalled Pi has a new SSH host key and cannot decrypt the old file.

1. Replace the `pi4` public key in `secrets.nix`.
2. Replace `pi4Key` in `tests/pi4-holyarrs-tv-proxy.nix` with the same key.
3. In your own interactive terminal, from the repository root, rekey with your `kyle` private key:

       nix run --inputs-from . agenix -- -r -i ~/.ssh/id_ed25519

4. Deploy, then restart the service on the Pi:

       colmena apply --on pi4
       sudo systemctl restart holyarrs-tv-proxy

Rekeying re-encrypts every existing file listed in `secrets.nix`, not only this one. Without a
terminal, agenix reads standard input instead of keeping the old contents.

## Browse (browse.v2)

| Route | Answer |
| --- | --- |
| `GET /tv/v2/browse?type={all\|movies\|shows}&cat={id}` | `name`, `titles`, `rows` (`browse-1`, `browse-2`), `more: false` |
| `GET /tv/v2/browse?type={all\|movies\|shows}&genre={id}` | `name`, `titles`, up to 6 genre `rows`, `more: false` |

- Exact targets only, `type` first and then one of `cat` (`^[a-z0-9-]{1,40}$`) or `genre`
  (`^[1-9][0-9]{0,5}$`). Both, neither, another order, another value, an extra or repeated
  parameter, or an escape is 400 and **never reaches HolyArrs**. Without a query the path is 404.
- `cat` reads `explore/browse/category?type=T&id=ID`. Items 1 to 20 are the row `browse-1` under
  the category's `name`; items 21 to 40 are `browse-2`, headed `More in {name}` (cut to 60).
  Titles are those of home.v2: card art, marks and `fresh` are kept, `layout` is `wide`.
- `genre` reads `explore/genre?type=T&genre=N`. Rows are the first 6 usable rows (the streaming
  marker, hidden and empty rows and repeats are skipped); the hero is not read. `name` is the
  genre's name. `source` is `partial` if HolyArrs says its answer is partial.
- HolyArrs 404 (an unknown category) and 400 (a genre that is not one of that type, for example
  `type=all` with a movie-only genre) are 404 `not_found`, not retryable. Other failures are 503,
  retryable. A missing answer is not cached, drops any older copy of that target, and is logged at
  INFO (not a warning).
- Cache: its own, apart from home's and search's (fresh 120 s, stale 24 h, 64 entries, about 20 MB
  at most), one part per target, named for example
  `browse cat movies superheroes`. These names are public, so they are logged as they are. A
  request waits at most 5 s. The answer is cut at 120 KiB (contract limit 128 KiB), trimming items per row.
- Headers and CORS are those of home.v2 (`Origin: null` only). No search term is involved, so the
  answer is not `no-store`.

### Sections (browse.v2)

The empty Search screen's Browse grid, one section a request.

| Route | Answer |
| --- | --- |
| `GET /tv/v2/browse/section?type={all\|movies\|shows}&section={genres\|moods\|stories\|worlds\|eras\|world\|collections}` | `type`, `section`, `building`, `sections` (`id`, `heading`), `tiles` (`id`, `label`, `hue`, `art`, `to`) |

- Exact target only: `type`, then `section`, both from the lists. Anything else with a query is 400
  and **never reaches HolyArrs**. Without a query the path is 404. 21 pairs are served.
- Two upstream calls, each its own part: `explore/browse?type=T` (the section list and the fast
  genre tiles) and `explore/browse/section?type=T&section=S`. Parts are named for example
  `browse section movies genres` and `browse index movies` (public names, logged as they are),
  in the browse cache (fresh 120 s, stale 24 h, 64 entries; at most 24 section parts).
- `sections`: the upstream list in its order, known ids only. `tiles`: at most 60, in upstream
  order, never sorted or deduplicated by art. `genres` is the fast tiles (only the tab's kind under
  `movies` and `shows`), then the category tiles. A tile with no label, no usable art or no `to`
  is dropped; a `mood` tile is dropped. `to` is as in the strip (`{type, cat}` or `{type, genre}`).
  `art` is `w780`. `hue` is the web's `tileHue` (FNV-1a over the lowercased name, 12 colours).
- `building: true` when HolyArrs is still building the section: `tiles` holds the fast tiles
  (`genres`) or none. It is never kept: the next request asks HolyArrs again.
- Failures: no index is 503. `genres` with a failed section call is 200, `source: "partial"`,
  fast tiles only. Another section failing with no copy is 503. HolyArrs 400 or 404 for the
  section is 404 `not_found`. An older copy is served as `stale` if both calls fail; a refused
  key drops it. Errors, headers and CORS (`Origin: null` only) are those of browse.v2.
- Answers stay under the TV's 32 KiB read cap (60 tiles with 32-character labels is about 11 KiB).

## Search (search.v2)

| Route | Answer |
| --- | --- |
| `GET /tv/v2/search?type={all\|movies\|shows}&q={encodeURIComponent term}` | `q`, `titles`, `rows` (`top`, `movies`, `shows`), `more: false` |

- Shapes are those of home.v2: the same `titles` and Reference fields, `layout: poster`, artwork
  paths only (`poster` w342, `backdrop` w1280). No `card_art`, `trailer` or `fresh`.
- The raw target is matched before anything is decoded, parameters in this order only. A `+`, raw
  space, bad `%` escape, extra or repeated parameter, fragment, or a raw `q` over 576 characters or `%XX` escapes, or a term outside 2 to 64 UTF-16
  units after normalization is 400 and **never reaches HolyArrs**. Without a query the path is 404.
- Normalization: strict UTF-8 decode, controls and format characters become spaces, NFC, runs of
  whitespace collapse, trim. `q` in the answer is that normalized term.
- Upstream: `titles/lookup?term=` (movies) and `shows/lookup?term=` (shows), one each for `all`.
  Nothing else is sent. Items without a TMDB id, hidden items and repeats are dropped.
- `top` (at most 6) is there for `all` when both groups have hits: exact names first (one per
  group), then what remains of the groups in turn (HolyArrs `rankTop`). `movies` and `shows` hold at most 20 each, in upstream order.
  An empty group has no row; `rows: []` is a valid "nothing found".
- `source` is `partial` if one part failed, `stale` if a part was served old, else `live`.
  503 (retryable) if every part failed with no copy to serve. An upstream 429 is answered 429. A key refused with 401 or 403 is a
  503 and drops the cached part.
- A card's `turned_down` ask state is shown as the mark `declined`, as in home.v2. The HolyArrs web
  search cards show no mark for it; that is intended parity, not a bug.
- The answer is cut to 90 KiB (contract limit 96 KiB), is `Cache-Control: no-store`, and has the
  same CORS rule as home.v2 (`Origin: null` only).

### Search cache, limits and privacy

- Searches have a cache of their own, so they cannot push home parts out: one entry per part
  (movies or shows) and term, fresh 300 s, stale for up to 1 h, at most 256 entries.
  The key ignores case; HolyArrs gets the case that was asked first.
- A request waits at most 4 s in all. One call per part is in flight and every request shares it.
- A global token bucket (6 tokens, 1.5 refilled a second) is spent only when an upstream fetch
  starts. At most 4 search fetches run at once (a fifth is 429). Cache hits and shared calls cost nothing. When
  neither a fetch nor a copy can be had the answer is 429 `rate_limited` with the message
  "Too many searches. Try again shortly." (a copy that is merely old is served stale instead).
- The term is never logged. Cache and log names carry a keyed digest, new at each start (`search movie 0123456789abcdef`),
  error labels are constant, and the term is not in any response header. The term is in the body
  only as the normalized `q`. After some searches this must print `0`:

      journalctl -u holyarrs-tv-proxy | grep -ci 'a-word-you-searched'

- Anyone on the home LAN can search on the key owner's account, as they can read home.v2. The
  bucket and the slots cap what it costs HolyArrs. A Kid key gets age-limited results. Its per-minute lookup limit (HolyArrs 429) is answered
  429 `rate_limited`.
- Pi smoke test: `holyarrs-tv-runtime-check` checks one search, its headers and four refused
  targets, prints no body and uses a fixed two-letter term.

## Limits

- Any device on `192.168.50.0/24` can read titles, artwork and previews. There is no client
  authentication.
  The `Host` and `Origin` checks block browser cross-site requests, not other LAN programs.
- Requests with an `Origin` other than `null` get 403. GET `/tv/v1/home`, the two
  `/tv/v2/home` routes, `/tv/v2/browse`, `/tv/v2/search`, `/healthz` and
  `/tv/v1/preview/...`, `/tv/v2/preview/...` with `Origin: null` answer with `Access-Control-Allow-Origin: null`.
  Preflight (`OPTIONS`) is refused.
- Pi to HolyArrs is plain HTTP, so the key crosses the LAN unencrypted.
- Clients connect over IPv4 only. Tailscale clients are blocked by the firewall and by
  `IPAddressDeny`.
- If the Pi's LAN address changes, update `hosts` in `modules/pi4-holyarrs-tv-proxy.nix`.

## Troubleshooting

    systemctl status holyarrs-tv-proxy
    journalctl -u holyarrs-tv-proxy -n 50

## Tests (in the repository, no Pi or real key needed)

    python3 -B -m unittest discover -s tests/holyarrs-tv-proxy
    nix eval --impure --json --file tests/pi4-holyarrs-tv-proxy.nix

The first two run without the encrypted key. `tests/pi4-holyarrs-tv-proxy-deploy.nix` requires it.
The Nix gates read Git-tracked files only, so `git add` new files first. To prove that an
untracked file stays out of the proxy, deploy and Couch gates (needs the encrypted key):

    tests/pi4-tracked-source.sh

## Inspect the evaluated service config

This flake has no `nixosConfigurations.pi4`; the Pi is a Colmena node. From the repository root:

    nix eval --json ".#colmenaHive.nodes.pi4.config.systemd.services.holyarrs-tv-proxy.serviceConfig"
