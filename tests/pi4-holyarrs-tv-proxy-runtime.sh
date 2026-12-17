#!/usr/bin/env bash
# Runtime check for holyarrs-tv-proxy. Reads no secret.
#   no-key            start a private keyless proxy on loopback and check it
#   with-key [URL]    check the running service (default http://127.0.0.1:5410)
#   hls [URL [ID]]    probe the HLS relay of the running service (default movie:1003596)
# Tokens and the paths that carry them are never printed.
# no-key starts the implementation named by HOLYARRS_TV_IMPL: python (default,
# HOLYARRS_TV_SERVE=serve.py) or go (HOLYARRS_TV_BIN). The python mode exists for the frozen
# oracle suite in tests/holyarrs-tv-proxy, which tests this script directly; the deployed
# service always sets go.
# with-key and hls speak HTTP only.
set -u

usage() { echo "Usage: $0 no-key | with-key [URL] | hls [URL [ID]]" >&2; exit 2; }

failed=0
child=
work=$(mktemp -d)
cleanup() {
  if [ -n "$child" ]; then kill "$child" 2>/dev/null; wait "$child" 2>/dev/null; fi
  rm -rf "$work"
}
trap cleanup EXIT

# expect NAME STATUS PATH [curl options]; the body is left in $work/body.
expect() {
  name=$1 want=$2 path=$3
  shift 3
  : > "$work/body"
  got=$(curl -s --noproxy '*' --max-time 10 -o "$work/body" -w '%{http_code}' "$@" "$url$path")
  if [ "$got" = "$want" ]; then
    echo "ok   $name ($got)"
  else
    echo "FAIL $name: expected $want, got $got"
    failed=1
  fi
}

body_has() {
  if ! grep -Eq "$2" "$work/body"; then
    echo "FAIL $1: unexpected body"
    failed=1
  fi
}

body_lacks() {
  if grep -Eqi "$2" "$work/body"; then
    echo "FAIL $1: upstream data in the body"
    failed=1
  fi
}

# Only local relative URIs may appear in a playlist.
UPSTREAM='googlevideo|videoplayback|api/v1|hak_|seg/|https?:'

# What no title answer may hold. Summaries are free text, so plain links are not matched.
LEAKS='hak_|api/v1|image\.tmdb\.org|trailer_key|googlevideo'

# playlist TRACK: its playlist, then its first segment.
playlist() {
  track=$1 kind=$2
  expect "$track playlist" 200 "$base/$track.m3u8"
  body_has "$track playlist is complete" '^#EXT-X-ENDLIST$'
  body_lacks "$track playlist" "$UPSTREAM"
  if grep -v '^#' "$work/body" | grep -Evq "^($track/[0-9]+)?$"; then
    echo "FAIL $track playlist: unexpected URI"
    failed=1
  fi
  got=$(curl -s --noproxy '*' --max-time 30 -o /dev/null -w '%{http_code} %{content_type}' "$url$base/$track/0")
  case $got in
    "200 $kind/"*) echo "ok   $track segment ($got)" ;;
    *) echo "FAIL $track segment: expected 200 $kind/*, got $got"; failed=1 ;;
  esac
}

probe_hls() {
  expect resolve 200 "/tv/v2/preview/$1" -H 'Origin: null'
  master=$(sed -n 's@.*"url": *"\(/tv/v1/hls/[A-Za-z0-9_-]\{32\}/m\.m3u8\)".*@\1@p' "$work/body")
  if [ -z "$master" ]; then echo "FAIL resolve: no HLS source"; failed=1; return; fi
  grep -o '"type": *"hls"[^}]*' "$work/body" | sed 's@"url": *"[^"]*", *@@'
  body_has "resolve sound" '"type": *"hls"[^}]*"audio": *true'
  base=${master%/m.m3u8}
  expect master 200 "$master"
  body_has "master video" '^v\.m3u8$'
  body_lacks master "$UPSTREAM"
  sound=
  if grep -q 'URI="a\.m3u8"' "$work/body"; then sound=yes; fi
  playlist v video
  if [ -n "$sound" ]; then playlist a audio; fi
}

case ${1-} in
  hls)
    [ $# -le 3 ] || usage
    url=${2:-http://127.0.0.1:5410}
    probe_hls "${3:-movie:1003596}"
    [ "$failed" -eq 0 ] || exit 1
    echo "PASS hls"
    exit 0
    ;;
  no-key)
    [ $# -eq 1 ] || usage
    ready=false home=503
    # The upstream is never contacted without a key.
    case ${HOLYARRS_TV_IMPL:-python} in
      python)
        : "${HOLYARRS_TV_SERVE:?set it to the path of serve.py}"
        env -u CREDENTIALS_DIRECTORY "${PYTHON:-python3}" -s -E -B "$HOLYARRS_TV_SERVE" \
          --upstream http://127.0.0.1:9 --listen 127.0.0.1 --port 0 2> "$work/log" &
        ;;
      go)
        : "${HOLYARRS_TV_BIN:?set it to the path of holyarrs-tv-proxy-go}"
        env -u CREDENTIALS_DIRECTORY \
          "$HOLYARRS_TV_BIN" --upstream http://127.0.0.1:9 --listen 127.0.0.1 --port 0 2> "$work/log" &
        ;;
      *) usage ;;
    esac
    child=$!
    url=
    for _ in $(seq 100); do
      port=$(sed -n 's/.*listening on 127\.0\.0\.1:\([0-9]*\)$/\1/p' "$work/log")
      if [ -n "$port" ]; then url=http://127.0.0.1:$port; break; fi
      sleep 0.1
    done
    [ -n "$url" ] || { echo "FAIL the keyless proxy did not start"; exit 1; }
    ;;
  with-key)
    [ $# -le 2 ] || usage
    ready=true home=200
    url=${2:-http://127.0.0.1:5410}
    ;;
  *) usage ;;
esac

expect health 200 /healthz
body_has "health ready=$ready" "\"ready\": ?$ready"
expect "only GET" 405 /healthz -X POST
expect "bad Host" 403 /healthz -H 'Host: evil.test'
expect "bad Origin" 403 /healthz -H 'Origin: http://evil.test'
expect "query refused" 400 '/healthz?a=1'
expect "unknown path" 404 /api/v1/auth/me
expect home "$home" /tv/v1/home
body_has "home envelope" '"schema_version": ?1'
# home.v2. Only exact targets take a query; bodies are checked for upstream data and never printed.
expect "home v2" "$home" '/tv/v2/home?type=all'
body_lacks "home v2" "$LEAKS"
if [ "$home" = 200 ]; then body_has "home v2 envelope" '"schema_version": ?2'; fi
expect "home v2 rows" "$home" '/tv/v2/home/rows?type=all&page=1'
body_lacks "home v2 rows" "$LEAKS"
if [ "$home" = 200 ]; then body_has "home v2 rows envelope" '"schema_version": ?2'; fi
expect "v2 extra query refused" 400 '/tv/v2/home?type=all&a=1'
# search.v2. The probe term is a fixed two letters: never a private one. Status and schema only.
expect "search status" "$home" '/tv/v2/search?type=all&q=ab' -H 'Origin: null' -D "$work/head"
body_lacks "search" "$LEAKS"
if [ "$home" = 200 ]; then body_has "search envelope" '"schema_version": ?2'; fi
if ! grep -qi '^cache-control: no-store' "$work/head"; then echo "FAIL search: not no-store"; failed=1; fi
if ! grep -qi '^access-control-allow-origin: null' "$work/head"; then echo "FAIL search: no CORS for null"; failed=1; fi
expect "search term too short" 400 '/tv/v2/search?type=all&q=a'
expect "search extra query refused" 400 '/tv/v2/search?type=all&q=ab&x=1'
expect "search order refused" 400 '/tv/v2/search?q=ab&type=all'
expect "search plus refused" 400 '/tv/v2/search?type=all&q=a+b'
# People by name. The Library shelf is not asked for: HolyArrs may need longer than the limit to build it.
expect "search people" "$home" '/tv/v2/search?type=people&q=ab'
body_lacks "search people" "$LEAKS"
if [ "$home" = 200 ]; then body_has "search people envelope" '"people": ?\{'; fi
expect "search people extra query refused" 400 '/tv/v2/search?type=people&x=1'

# browse.v2. Fixed shapes only: a category the Pi cannot know is 404 or 503, never a body that is printed.
expect "browse genre" "$home" '/tv/v2/browse?type=movies&genre=28' -H 'Origin: null' -D "$work/head"
body_lacks "browse" "$LEAKS"
if [ "$home" = 200 ]; then body_has "browse envelope" '"schema_version": ?2'; fi
if ! grep -qi '^access-control-allow-origin: null' "$work/head"; then echo "FAIL browse: no CORS for null"; failed=1; fi
expect "browse extra query refused" 400 '/tv/v2/browse?type=all&cat=a&x=1'
expect "browse order refused" 400 '/tv/v2/browse?cat=a&type=all'
expect "browse both refused" 400 '/tv/v2/browse?type=all&cat=a&genre=28'
expect "browse bad category refused" 400 '/tv/v2/browse?type=all&cat=A'
expect "browse zero genre refused" 400 '/tv/v2/browse?type=all&genre=0'
expect "browse without query" 404 /tv/v2/browse

# browse.v2 sections: 200 (or 503 while HolyArrs cannot answer), never a printed body.
expect "browse section" "$home" '/tv/v2/browse/section?type=all&section=genres' -H 'Origin: null' -D "$work/head"
body_lacks "browse section" "$LEAKS"
if [ "$home" = 200 ]; then body_has "browse section envelope" '"schema_version": ?2'; fi
if ! grep -qi '^access-control-allow-origin: null' "$work/head"; then echo "FAIL browse section: no CORS for null"; failed=1; fi
expect "browse section unknown refused" 400 '/tv/v2/browse/section?type=all&section=nosuch'
expect "browse section order refused" 400 '/tv/v2/browse/section?section=genres&type=all'
expect "browse section extra query refused" 400 '/tv/v2/browse/section?type=all&section=genres&x=1'
expect "browse section upper case refused" 400 '/tv/v2/browse/section?type=all&section=Genres'
expect "browse section without query" 404 /tv/v2/browse/section
# new.v2 (New & Popular). Fixed targets only: status, schema and leaks, never a printed body.
expect "new" "$home" '/tv/v2/new?type=all' -H 'Origin: null' -D "$work/head"
body_lacks "new" "$LEAKS"
if [ "$home" = 200 ]; then body_has "new envelope" '"schema_version": ?2'; fi
if ! grep -qi '^access-control-allow-origin: null' "$work/head"; then echo "FAIL new: no CORS for null"; failed=1; fi
expect "new rows" "$home" '/tv/v2/new/rows?type=all&page=1'
body_lacks "new rows" "$LEAKS"
expect "new extra query refused" 400 '/tv/v2/new?type=all&x=1'
expect "new bad type refused" 400 '/tv/v2/new?type=ALL'
expect "new order refused" 400 '/tv/v2/new/rows?page=1&type=all'
expect "new page zero refused" 400 '/tv/v2/new/rows?type=all&page=0'
expect "new page six refused" 400 '/tv/v2/new/rows?type=all&page=6'
expect "new padded page refused" 400 '/tv/v2/new/rows?type=all&page=01'
expect "new without query" 400 /tv/v2/new
expect "new rows without query" 400 /tv/v2/new/rows
expect "new trailing slash refused" 404 '/tv/v2/new/?type=all'
expect "new rows trailing slash refused" 404 '/tv/v2/new/rows/?type=all&page=1'
expect "new unknown path refused" 404 '/tv/v2/new/x?type=all'
# title.v2. Fixed public titles: status, schema and leaks, never a printed body.
LIBRARY_LEAKS="$LEAKS|\"(title_id|folder_path|RelativePath|ReleaseName|asks|tags)\"|/data/"
expect "title movie" "$home" /tv/v2/title/movie:603 -H 'Origin: null' -D "$work/head"
body_lacks "title movie" "$LIBRARY_LEAKS"
if [ "$home" = 200 ]; then body_has "title movie envelope" '"schema_version": ?2'; fi
if ! grep -qi '^access-control-allow-origin: null' "$work/head"; then echo "FAIL title: no CORS for null"; failed=1; fi
expect "title show" "$home" /tv/v2/title/show:1399
body_lacks "title show" "$LIBRARY_LEAKS"
if [ "$home" = 200 ]; then body_has "title show envelope" '"seasons": ?\['; fi
expect "title season" "$home" /tv/v2/title/show:1399/season/1
body_lacks "title season" "$LIBRARY_LEAKS"
if [ "$home" = 200 ]; then body_has "title season envelope" '"episodes": ?\['; fi
expect "title query refused" 400 '/tv/v2/title/movie:603?x=1'
expect "title bad id refused" 404 /tv/v2/title/movie:0
expect "title movie season refused" 404 /tv/v2/title/movie:603/season/1
expect "title bad Origin" 403 /tv/v2/title/movie:603 -H 'Origin: http://evil.test'
# downloads.v2. What the household downloads: status, schema, headers and leaks, never a printed body.
DOWNLOAD_LEAKS="$LEAKS|\"(name|path|hash|tracker|downloader|category|live_key|title_id|requested_by|source_name|refused_why|import_folder)\"|/data/|magnet:"
expect "downloads" "$home" '/tv/v2/downloads?type=all' -H 'Origin: null' -D "$work/head"
body_lacks "downloads" "$DOWNLOAD_LEAKS"
if [ "$home" = 200 ]; then
  body_has "downloads envelope" '"schema_version": ?2'
  body_has "downloads groups" '"groups": ?\[\{"id": ?"downloading"'
fi
if ! grep -qi '^cache-control: no-store' "$work/head"; then echo "FAIL downloads: not no-store"; failed=1; fi
if ! grep -qi '^access-control-allow-origin: null' "$work/head"; then echo "FAIL downloads: no CORS for null"; failed=1; fi
expect "downloads shows" "$home" '/tv/v2/downloads?type=shows'
body_lacks "downloads shows" "$DOWNLOAD_LEAKS"
expect "downloads extra query refused" 400 '/tv/v2/downloads?type=all&x=1'
expect "downloads bad type refused" 400 '/tv/v2/downloads?type=music'
expect "downloads without query" 404 /tv/v2/downloads
expect "downloads only GET" 405 '/tv/v2/downloads?type=all' -X POST

[ "$failed" -eq 0 ] || exit 1
echo "PASS $1"
