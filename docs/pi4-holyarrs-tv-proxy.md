# HolyArrs TV proxy on the Pi

Proxy so the TV can show titles, artwork and trailer previews, and (Go, writes on) act on
downloads, requests, releases and titles, without holding the HolyArrs API key.

| Item | Value |
| --- | --- |
| Service | `holyarrs-tv-proxy.service` |
| Listens | `0.0.0.0:5410`, firewall open on `end0` and `wlan0` only |
| Upstream | `http://192.168.50.154:6262` |
| Implementation | Go (the only deployed one), writes on (the module's Pi choice) |
| Accepted `Host` | `pi4.local:5410`, `192.168.50.238:5410`, loopback |
| Encrypted key | `secrets/pi4/holyarrs-tv/api-key.age`, recipients `kyle` and `pi4` |
| Decrypted key | `/run/agenix/holyarrs-tv-api-key` on the Pi (root, `0400`) |

Git and the Nix store hold only the encrypted key. It is never in the SD image, arguments or
environment variables. Agenix decrypts it on the Pi with the SSH host key, and systemd passes it to
the service with `LoadCredential`.

## 1. Create the encrypted key (once, on your workstation)

Create one HolyArrs API key that can do every action in the TV write set, Hide included: an
owner or admin account's key with `read`, `write` and `admin` scope. The Go proxy probes it and
offers writes only if it allows all of them (see [Writes (Go only)](#writes-go-only)). A key short
of any one action, Hide's admin role and scope included, enables no write at all; reads still work.
This key can delete titles and remove downloads: treat it as an admin credential.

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
Both also check the two `home.v2` routes, `/tv/v2/browse`, `/tv/v2/new`, `/tv/v2/new/rows`, `/tv/v2/search`, `/tv/v2/title/...` and `/tv/v2/downloads`, and print no body.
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
2. Replace `pi4Key` in `tests/pi4-holyarrs-tv-proxy-go.nix` with the same key.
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

## New & Popular (new.v2)

Contract: `holyarrs-tv/contract/new.v2.md`. Code: `packages/holyarrs-tv-proxy/newpop.py`; tests:
`tests/holyarrs-tv-proxy/test_new.py` with fixtures in `tests/holyarrs-tv-proxy/new/`.

| Route | Upstream | Answer |
| --- | --- | --- |
| `GET /tv/v2/new?type={all\|movies\|shows}` | `explore/new?type=T&page=0` | `titles`, 0 to 6 `hero`, up to 5 `rows`, `building`, `more`; at most 256 KiB |
| `GET /tv/v2/new/rows?type={all\|movies\|shows}&page={1..5}` | `page=0` first, then `explore/new?type=T&page=N` | `titles`, `page`, up to 4 `rows`, `building`, `more`; at most 128 KiB |

- Only these exact targets take a query: `type` (and `page`, in that order), once each, case-sensitive,
  not empty, not percent-encoded; `page` is `1` to `5` with no sign or padding. Anything else is 400
  before any upstream call, and so is a bare `/tv/v2/new` or `/tv/v2/new/rows` (no query). A trailing slash or
  another path under `/tv/v2/new/` is 404, with or without a query, and is never sent upstream. The cache key is
  the validated `(T, N)`.
- A later page reads page 0 first (from its cache if fresh), so HolyArrs applies its duplicate removal
  in order. If page 0 cannot be read and has no copy, the later page is 503 and is not requested.
- Rows are the upstream `np_*` ids. `np_top_shows` and `np_top_movies` are `ranked` (at most 10, one kind,
  `rank` 1, 2, 3 ...); every other row is `wide` (at most 20). `type=movies` drops `np_top_shows`,
  `type=shows` drops `np_top_movies`, and titles of the other kind are dropped from typed answers.
- Only the named public Title fields are copied (as for home.v2). `rail`, `following`, `services_set`,
  raw `ask` data, `owned_on`, `title_id`, trailer keys and any other upstream key are never read or sent.
  Artwork stays `/img/...` paths.
- Over the size limit, rows are dropped from the end, then titles no reference needs.
- Cache: parts `explore new T N` in the browse cache, fresh 120 s, stale 24 h (`source: "stale"`, old
  `generated_at`). A `building: true` answer, and page 0 with rows but an empty hero, are served with
  `Cache-Control: no-store` and are never stored or served as stale; an older good copy is left alone.
  An empty ready page (no rows, no hero, not building) is cached like any other.
- Failures: timeout, 400, 404, 429 or 5xx serves the stale copy, else a retryable 503 `upstream_unavailable`. A refused key (401 or 403) drops the copy and is 503.
  Errors, headers and CORS (`Origin: null` only) are those of home.v2.
- Hero `badge` is derived, as HolyArrs @7e27952 `heroWhy` does (upstream sends none): "New season" (a show with
  `fresh.kind` `new_season`), else `#{rank} on {name}` for `streaming.rank` 1 to 10 with a sanitized `streaming.name` (at
  most 24 characters, the name cut to fit), else "New this week" for any `fresh` whose kind is not `coming`, else none.
  The six `fresh` kinds are `new_episode`, `new_season`, `recently_added`, `coming`, `season_coming`, `new_release`.
- Text (`title`, `summary`, `genres`, `fresh.text`, row `title` and `subtitle`) has markup and control characters
  removed; text that may hold an address or credential is omitted whole (a title or row without a name is dropped).
- A ready page with no rows and no hero is `source: live`.
- Upstream row ids are `np_watching`, `np_acclaimed`, `np_services`, `np_episodes`, `np_picks`, `np_series`,
  `np_cinema`, `np_genre`, `np_world` (all `wide`; `np_top_shows` and `np_top_movies` stay ranked). A hero item's chart place is
  `streaming: {service, name, rank}`; `rank` is not a top-level ItemView field.

## Search (search.v2)

| Route | Answer |
| --- | --- |
| `GET /tv/v2/search?type={all\|movies\|shows}&q={encodeURIComponent term}` | `q`, `titles`, `rows` (`top`, `movies`, `shows`), `more: false` |
| `GET /tv/v2/search?type=people&q={encodeURIComponent term}` | `q`, `people`, `rows` (`people`), `more: false` |
| `GET /tv/v2/search?type=people` | `people`, `rows` (`library`), `more: false` |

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

### People (search.v2)

- An addition: `schema_version` stays 2 and the other types are unchanged. `people` takes the place of
  `titles`. `all` does not search people.
- Upstream: `people/search?q=` (first page) with a term, `people/shelves/library` without one.
- `people` maps `person:{tmdb id}` to `name` (at most 60), and if known `department` (at most 24, for
  example `Acting` or `Sound`, for the Actors and Composers chips) and `portrait` (an `/img/...` path, `h632`).
- One row, `layout: portrait`, at most 96 people: `library` ("From your Library") or `people` ("People").
  A `library` item may carry `note`, the Library count (`30 titles`). No people is `rows: []`.
- Biography, dates, birthplace and credits are never sent. A person without a numeric id or a usable name
  is dropped. An answer at these caps is below 90 KiB, so it is never trimmed.
- Term rules, limits, errors, `no-store` and CORS are those of the other types, except for the shelf's
  call (below). The shelf's part is named `search people library` (it holds no term).
- HolyArrs builds the shelf with many TMDB lookups and then keeps it for 12 h. If its caller leaves during the
  build it keeps an incomplete shelf for 15 minutes, for its own web too. So the proxy's shelf call may last 60 s and
  goes on after the request, which still waits at most 4 s: it gets the old copy as `stale`, else a retryable
  503. Retries join the same call. It spends a token but takes none of the 4 fetch slots.
- Not covered: if TMDB lookups fail, or the proxy stops or 60 s pass during a build, HolyArrs still keeps an incomplete
  shelf for 15 minutes. Its answer does not say so, so the proxy serves it as `live`.

### Search cache, limits and privacy

- Searches have a cache of their own, so they cannot push home parts out: one entry per part
  (movies, shows or people) and term, fresh 300 s, stale for up to 1 h, at most 256 entries. The Library shelf
  has no term and is kept apart, as one entry with the same times.
  The key ignores case; HolyArrs gets the case that was asked first.
- A request waits at most 4 s in all. One call per part is in flight and every request shares it.
- A global token bucket (6 tokens, 1.5 refilled a second) is spent only when an upstream fetch
  starts. At most 4 search fetches run at once, the shelf's call not counted (a fifth is 429). Cache hits and shared calls cost nothing. When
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
  targets, then one people search and one refused people target. It prints no body and uses a fixed two-letter term.

## Title pages (title.v2)

Code: `packages/holyarrs-tv-proxy/title.py`; tests: `tests/holyarrs-tv-proxy/test_title.py` with the upstream
shapes of HolyArrs @7e27952 in `title_support.py`. **Not yet checked against a live HolyArrs.**

| Route | Answer |
| --- | --- |
| `GET /tv/v2/title/{movie\|show}:{tmdb_id}` | one title page: facts, art, `trailers`, `cast`, `crew`, `scores`, `reviews`, `library`, `rows` with their `titles`; a show adds `seasons` |
| `GET /tv/v2/title/show:{tmdb_id}/season/{0..999}` | one season: `season`, `count`, `episodes`, and `available` for a Library show |

- Exact targets, no query. Any query is 400. Another kind, a padded or zero id, a movie's season or a trailing slash
  is 404. Neither reaches HolyArrs. Host, Origin and CORS rules are those of home.v2.
- Only `id`, `title` (home.v2's Title), `titles` and `rows` (and `seasons` for a show) are always there. Every other
  field is left out when unknown.

| Field | Content |
| --- | --- |
| `title`, `logo`, `backdrops` | Title; `w500` logo; at most 4 more `w780` backdrops |
| `tagline`, `certification`, `runtime`, `status`, `released`, `ended` | text, minutes, `YYYY-MM-DD` |
| `studios`, `countries`, `language`, `budget`, `revenue` | at most 3; ISO codes; whole US dollars (movies) |
| `trailers` | at most 12 of `name`, `type`, `official`. **No key or URL**: `/tv/v2/preview` plays the main one |
| `cast`, `crew` | at most 20 and 4 of `name`, `role`, `id` (`person:N`), `character`, `portrait` (`h632`) |
| `members`, `scores` | TMDB `value` and `votes`; `imdb`, `rt_critics`, `rt_audience`, `metacritic` with `value` and `max` |
| `reviews` | at most 3, no spoilers: `author`, `text` (320, cut between words), `rating`, `date` |
| `library` | Library titles only: `quality` (`HD`, `4K`), `size_bytes`, `rules`, `keep_up_to_date`; a show adds `network`, `status`, `season_choice`, `new_seasons`, `episode_order`, counts and `seasons` counts |
| `rows` | `similar`, `more_from` (director or creator), `more_with` (lead actor's movies); at most 18 each, `wide` |
| `episodes` | at most 200 of `number`, `title`, `summary`, `runtime`, `aired`, `still` (`w780`), and for a Library show `state` (`available`, `downloading`, `missing`, `attention`, `upcoming`), `size_bytes`, `resolution`, `origin` |

- Upstream: `metadata/{kind}/{id}?region=US` (required), then `extras`, `more-from`, `reviews`, the lead actor's
  `people/{id}` and `titles/{title_id}`. A season reads the details, `seasons/{n}` (both required) and
  `titles/{title_id}/episodes`. All are GET. An optional part that fails makes `source` `partial`.
- **Never read or sent**: follows, asks, who asked, tags, streaming lists, folders, file and release names, Library ids,
  YouTube keys, biographies. Title history and the Add panel's folders and rules are not served: history needs HolyArrs'
  manage-library permission, and folders are private paths. Follow, Hide and Delete are Go write routes; see
  [Writes (Go only)](#writes-go-only).
- A title the key's owner has hidden is 404, as it is dropped from search.
- HolyArrs 400 or 404 for the details or the season is 404 and drops the copy. Other failures serve the stale copy, else
  503. A refused key drops the copy and is 503.
- Cache: its own, 128 parts, fresh 120 s, stale 24 h. A request waits at most 5 s. Part names hold a keyed digest, new
  at each start, so the log does not tell which titles were opened.
- Limits: 24 tokens, 6 refilled a second, one per upstream call (a page costs up to 6), and 12 calls at once. Past them, and
  for an upstream 429 on a required part, the answer is 429 "Too many titles. Try again shortly."
- Size: above 120 KiB a page's rows keep fewer items, and a season loses trailing episodes (`partial`; `count` stays).
- Known gaps: a show whose own episode order moves an episode to another season number can miss its `state`; only
  the main trailer is playable.

## Downloads (downloads.v2)

Code: `packages/holyarrs-tv-proxy/downloads.py`; tests: `tests/holyarrs-tv-proxy/test_downloads.py` with the
upstream shapes of HolyArrs @7e27952 in `downloads_support.py`. **Not yet checked against a live HolyArrs.**

| Route | Answer |
| --- | --- |
| `GET /tv/v2/downloads?type={all\|movies\|shows}` | `active_count`, `free_bytes`, four `groups` (`id`, `heading`, `count`, `items`) |

- Exact target only: `type` once, from the list. Anything else with a query (another value, order, an extra or
  repeated parameter, an escape, a trailing slash) is 400 and **never reaches HolyArrs**. Without a query the path
  is 404. GET only. Host and Origin rules are those of home.v2; `Origin: null` gets CORS.
- `Cache-Control: no-store`: the list is live and says what the household downloads.
- Writes off, this route is read only. With writes on the proxy adds the row actions (pause, remove, search
  again, pick another release) and each row's title link (`to`, `go`, below); see [Writes (Go only)](#writes-go-only).

| Group `id` | `heading` | Stages (the web's status tab) | Items |
| --- | --- | --- | --- |
| `downloading` | Downloading now | `downloading`, `stalled`, `checking`, `importing` (In progress) | 20 |
| `queued` | Queued | `queued`, `paused` (Waiting) | 20 |
| `attention` | Needs attention | `failed`, `decide` (Problems) | 20 |
| `finished` | Recently finished | `done`, `seeding` (Done), newest `finished_at` first | 10 |

- `stage` is the web's `stageOf()` and `label` its `statusWord()` (`Downloading`, `Stalled`, `Checking`, `Moving`,
  `Importing`, `Queued`, `Paused`, `Review`, `Failed`, `Seeding`, `Done`, `Done · seeding`,
  `Waiting for next episodes`). As on the web, a stalled download stays under In progress, an import refused is
  `Failed`, and a failed copy HolyArrs already replaced is finished (its label stays `Failed`).
- `count` is every matching row of the newest 100 HolyArrs downloads, before the item cap. Rows past the newest 100
  are neither listed nor counted.
- `type` narrows every group and count to movies or shows. `active_count` does not: it is the web's sidebar badge
  for both kinds, the rows whose phase is waiting, downloading, stalled, paused, waiting to import or importing.
- Music (kind `artist`) is dropped before anything is counted. So are torrents read from a Downloader's own list
  (`client_item`, `outside`): they carry release names and, unmatched, no title.
- `free_bytes`: the smallest free space a Downloader reports (the web's "free" in its status line). Left out when
  none reports one. Used space is not served: HolyArrs Downloads has none.

| Item field | Content |
| --- | --- |
| `id` | `dl-` and 16 hex: a keyed digest of the download id, new at each start. Not a HolyArrs id |
| `kind`, `title`, `year` | `movie` or `show`; the Library title's name (200); 1870 to 2100 |
| `covers` | shows: the episodes, as HolyArrs words them (`S01E04 Mirror Rain`, `S01E01-E12, 12 episodes`), 80 |
| `version` | the Library version label (`1080p`), 32 |
| `stage`, `label`, `progress` | see above; whole percent 0 to 100, rounded down |
| `note` | the web's status hint (`No data coming in; still trying` for a stall), else HolyArrs' own fixed sentence for the row |
| `size`, `speed`, `eta` | bytes; bytes a second and seconds, `downloading` only |
| `finished_at` | `done` and `seeding` only: finish (else last change) time, UTC `YYYY-MM-DDTHH:MM:SSZ` |
| `poster` | local `/img/c/...` or `/img/t/...` path of the Library title's first poster |

- **Never sent**: release names, save paths, hashes, trackers, magnet links, Downloader names, kinds and ids,
  sources, who asked, categories, live keys, refusal reasons, import folders, cleanup and clear reasons, slot
  states, episode slot ids, HolyArrs download, title and slot ids, client totals and health. A row whose title is
  empty or looks like an address or a credential is dropped, never named by its release.
- `note` passes only HolyArrs' fixed sentences (`In the library.`, `62% done.`, `2 of 3 episodes in the library; S01E03
  looks for another copy.` ...). Stall, failure and cleanup reasons can quote a Downloader or tracker, so they are
  never sent.
- Upstream, all GET with the key: `downloads/view?limit=100&outside_limit=1` (required), `titles?brief=1` (posters)
  and `downloads/clients` (free space). Without posters or free space the answer is 200, `source: "partial"`.
- Rows are those the key's account may see: a key of an account that may not manage the Library sees only the
  downloads of titles it asked for, and `downloads/clients` refuses it (no `free_bytes`). Anyone on the home LAN can
  read the list.
- HolyArrs' background reader polls the Downloaders faster while someone reads the view: a TV left on this page
  keeps it fast.
- Cache: its own two. The view: fresh 5 s, stale 120 s, so a TV polling every few seconds asks HolyArrs at most every
  5 s; one call at a time is shared by every request. Posters and free space: fresh 300 s, stale 24 h. Part names are
  `downloads view`, `downloads titles`, `downloads clients`. A request waits at most 5 s.
- Failures: no view and no copy within 120 s is 503, retryable. A refused key (401 or 403) drops the copy: 503.
- Size: at most 30 KiB (the TV reads 32 KiB). Above it, items are dropped from the end, finished first, `count`
  stays and `source` is `partial`.
- Title link (G-05, Go with writes on only): a shown row whose Library title maps to a trusted TMDB id gets
  `to: "movie:N"` or `"show:N"` and lists `go` (open the title page) in the stage order of downloads.v2. `go` is
  navigation: it needs no capability probe and is listed even when every write probe is denied.
  - Upstream: `GET /api/v1/titles/{id}` with the key, once per distinct title id among the shown rows (never the
    whole Library). Kept: the title's `kind` and `ids.tmdb` only, when `id` is the asked id, `kind` is `movie` or
    `show` and the row's kind, and `ids.tmdb` is a JSON integer or a digit string of 1 to 12 digits, first not 0,
    and trusted: as HolyArrs' `TrustedTMDB`, a show whose `ids.tmdb` equals its own `ids.tvdb` or `ids.tvmaze` has
    no usable TMDB id (that number names another show on TMDB). A title with `ids` null or missing has none either.
  - Cache: its own, `downloads-title`, 128 entries, fresh 24 h, stale 7 d (served at 7 d after the read, gone 1 s
    later). A valid title without a usable TMDB id is cached as no link; an outage, another failed status or a
    wrong body is not cached (an older copy may be served). A refused key (401 or 403) drops the copy.
  - At most 4 title reads at once across the proxy. They wait within the request's own 5 s, never longer: a read
    still running then fills the cache for the next answer, and the row goes out without `to`.
  - No link: no `to`, no `go`; the row, its other actions and `source` are unchanged. A link adds about 15 to
    20 bytes per row before the 30 KiB size cap, so a page already near the cap can lose items to it and turn
    `source` to `partial` where the same page without links would not. The HolyArrs title id and
    the rest of the title read are never sent; logs name the reads `downloads title`, without the id.
  - Writes off: no title read and the answer is byte-for-byte the read-only one.
- Known gaps: without writes on (or without a link) a row cannot open its title page; "Next up" order inside
  Queued is HolyArrs' newest first, not the Downloader's queue position.

## Writes (Go only)

`services.holyarrs-tv-proxy.writes.enable` (default `false`) lets the Go proxy offer the TV write
actions: download pause, resume, search again, keep, cancel and remove; request (add a movie or show,
ask); release search, pick, never and block group; title follow, unfollow, hide and delete. The module
sets it on for this Pi, deliberately.

- Off: no capability probe goes upstream and every write route answers 404, as if absent. The unit has
  no `HOLYARRS_TV_WRITES` line and the log says `writes off`.
- On: systemd passes `HOLYARRS_TV_WRITES=1` (not a secret) to the Go binary. Before it listens, the proxy
  probes the key: `GET /api/v1/auth/me`, then four non-mutating write gate probes that HolyArrs answers 400
  once its permission and scope gate passed.
- All or nothing. The key must allow every action in the TV write set, Hide included (Hide needs an admin
  role and `admin` scope). If any probe is refused or unclear, no write action is offered: the TV shows its
  read-only screens and every write answers 403 `not_allowed` without an upstream call. Navigation is
  not a write: a Downloads row's `go` (title link) is still listed.
- Re-probe: every 10 minutes, and at once after any upstream 401 or 403 on the proxy's API calls. A
  refusal closes writes before the next request; the new round reopens them only if every probe passes.
  The reading changes without a restart.
- Fail closed, no retry: a timeout (30 s a round), an outage or an unexpected answer closes writes until
  the next round (the next tick or refusal). The probes' own 401 and 403 start no further round.
- Write limits run before prerequisite upstream reads. One shared write budget allows six requests, refills
  one token every six seconds, permits at most two writes in flight and one per target. Release searches
  use a separate three-token budget that refills one every ten seconds and permits one search per title.
- One eight-second deadline covers each write's prerequisite reads and mutation. Shutdown allows nine
  seconds for accepted writes to finish. Title-delete plans pass the bounded `active_downloads` count to
  the TV; successful download actions invalidate Downloads, releases and affected title views.
- Log lines are fixed codes: `writes enabled`, or `writes disabled <reason>` (for example `probe_denied`,
  `upstream_refused`, `upstream_timeout`). No upstream text, role or key is logged.

Risk: pairing is variant A (proxy-only approval page, no human check beyond the page).
Any device on the home LAN can pair itself: a LAN program can start pairing, open `/pair`, approve its own code and poll
for a token, with no person involved. With the full-action key above, that device can then delete
titles, remove or cancel downloads and hide titles. Other LAN-level effects: holding the pairing start
limit blocks new pairing, filling the 32-token store evicts a TV's token, and every restart or deploy
unpairs every TV. Accept this only on a trusted home LAN.

Turn writes off (reads keep working) by adding this to the pi4 node in `flake.nix`, then deploying:

    services.holyarrs-tv-proxy.writes.enable = false;

## Limits

- Any device on `192.168.50.0/24` can read titles, artwork and previews. There is no client
  authentication.
- With writes on, any such device can also pair itself and use every TV write. See
  [Writes (Go only)](#writes-go-only).
  The `Host` and `Origin` checks block browser cross-site requests, not other LAN programs.
- Requests with an `Origin` other than `null` get 403. GET `/tv/v1/home`, the two
  `/tv/v2/home` routes, `/tv/v2/browse`, the two `/tv/v2/new` routes, `/tv/v2/search`, `/tv/v2/title/...`, `/tv/v2/downloads`, `/healthz` and
  `/tv/v1/preview/...`, `/tv/v2/preview/...` with `Origin: null` answer with `Access-Control-Allow-Origin: null`.
  Preflight (`OPTIONS`) is refused.
- Pi to HolyArrs is plain HTTP, so the key crosses the LAN unencrypted.
- Clients connect over IPv4 only. Tailscale clients are blocked by the firewall and by
  `IPAddressDeny`.
- If the Pi's LAN address changes, update `hosts` in `modules/pi4-holyarrs-tv-proxy.nix`.

## Artwork memory under load: measured on the Pi

The Go proxy caps each artwork body at `ImageCap` 5 MiB and the total in-flight artwork
bytes at `DefaultImageBudget` 32 MiB (`internal/upstream/upstream.go`). The unit's
`MemoryMax` is 128 MiB. The design invariant, asserted in `internal/upstream/budget_test.go`,
is `2*DefaultImageBudget + 32 MiB <= 128 MiB`, which leaves room for the GC's 2x heap goal.

Measured against the live service on 192.168.50.238, fetching distinct uncached
`/img/t/original/...` artwork:

| Run | Concurrency | Sources | Served | Shed (503) | Peak RSS |
| --- | --- | --- | --- | --- | --- |
| Baseline (9 days of real traffic) | normal | TVs | — | — | 18.5 MiB |
| Burst 1 | 32 attempted | 1 | 16 | 0 | 22.0 MiB |
| Burst 2 | 32 actual | 2 | 17 | 15 | 43.9 MiB |
| Burst 3 (repeat of 2) | 32 actual | 2 | 15 | 17 | 46.1 MiB |

Findings:

- **One client cannot reach 32 concurrent artwork fetches.** In burst 1 exactly 16 of 32
  connections were refused at the TCP level, because `perSourceConns` is 16
  (`internal/server/limit.go`). Reaching true 32-concurrency needed two source addresses,
  so the LAN burst was paired with a loopback burst on the Pi itself.
- **Peak RSS stays far under the cap.** 46.1 MiB against `MemoryMax` 128 MiB, about 36%,
  with roughly 2.8x headroom. `NRestarts` stayed 0 and the journal shows no OOM, kill,
  panic or fatal entry; `ActiveEnterTimestamp` never moved, so the service did not restart.
- **Excess load is shed, not queued.** 15 to 17 requests per burst answered 503 rather than
  holding bodies past the budget. Normal traffic was unaffected during the test:
  `/tv/v1/home` answered 200 in 63 ms mid-run.
- **Memory does not ratchet.** RSS is retained after a burst rather than returned promptly
  (flat at 43.4 MiB for 2 minutes with no traffic, which is ordinary Go heap retention under
  cgroup accounting). The question that matters is whether repeated bursts climb toward the
  cap: a second identical 32-concurrent burst moved the peak only 43.9 -> 46.1 MiB, +2.2 MiB,
  not the ~+43 MiB a non-reusing heap would show. The heap is reused.

Reproduce by fetching 16 distinct uncached `original` artwork paths concurrently from a LAN
host while fetching 16 more from `127.0.0.1:5410` on the Pi, sampling
`systemctl show holyarrs-tv-proxy -p MemoryCurrent`. Use artwork not already cached, or the
cache serves it and the upstream fetch path is never exercised.

## Go implementation

`packages/holyarrs-tv-proxy-go.nix` builds the static, pure-Go proxy (`CGO_ENABLED=0`, fixed
`vendorHash`, every Go package's tests in its `checkPhase`). It is the only implementation the
module deploys: `modules/pi4-holyarrs-tv-proxy.nix` has no implementation switch, and
`colmena apply --on pi4` always deploys Go (with `writes.enable = lib.mkDefault true`).

The Go tree, its Nix package and its tests must be tracked (`git add`): the flake reads Git-tracked
files only, and an untracked rollout file makes the pi4 evaluation fail.

The Go binary gets `--upstream`, `--listen`, `--port` and `--allow-host` arguments, reads the key only
from `$CREDENTIALS_DIRECTORY/api-key` (`LoadCredential`), and runs under the hardening, limits,
`IPAddressDeny`/`IPAddressAllow` and firewall above. `tests/pi4-holyarrs-tv-proxy-go.nix` checks
all of it.

After a deploy, on the Pi:

    holyarrs-tv-runtime-check no-key
    holyarrs-tv-runtime-check with-key

`no-key` starts the Go binary (`HOLYARRS_TV_IMPL=go`); `with-key` and `hls` speak HTTP to the running
service. Then repeat the T6 live gate and the TV checks.

There is no rollback to the Python proxy. `packages/holyarrs-tv-proxy/` and `tests/holyarrs-tv-proxy/`
stay in the repository, unbuilt and undeployed, only as the behavioural oracle for the Go
differential test (`packages/holyarrs-tv-proxy-go/difftest`). To turn writes off, see
[Writes (Go only)](#writes-go-only).

## Troubleshooting

    systemctl status holyarrs-tv-proxy
    journalctl -u holyarrs-tv-proxy -n 50

## Tests (in the repository, no Pi or real key needed)

    nix eval --impure --json --file tests/pi4-holyarrs-tv-proxy-go.nix
    tests/pi4-holyarrs-tv-proxy-go-runtime.sh
    (cd packages/holyarrs-tv-proxy-go && go test -race ./cmd/... ./internal/capability/)

The first runs without the encrypted key. `tests/pi4-holyarrs-tv-proxy-deploy.nix` requires it.
The Nix gates read Git-tracked files only, so `git add` new files first. To prove that an
untracked file stays out of the proxy, deploy and Couch gates (needs the encrypted key):

    tests/pi4-tracked-source.sh

## Inspect the evaluated service config

This flake has no `nixosConfigurations.pi4`; the Pi is a Colmena node. From the repository root:

    nix eval --json ".#colmenaHive.nodes.pi4.config.systemd.services.holyarrs-tv-proxy.serviceConfig"
