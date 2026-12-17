"""Loopback proxy that lets HolyArrs TV read titles and artwork without holding the API key."""
import argparse
import collections
import concurrent.futures
import functools
import http.client
import json
import logging
import os
import re
import socket
import sys
import threading
import time
import unicodedata
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlsplit

import downloads
import explore
import media
import newpop
import search
import title as titles

# HolyArrs keys: "hak_" + base64url of 32 random bytes without padding.
KEY_PATTERN = re.compile(r"hak_[A-Za-z0-9_-]{43}")


def read_key(environ):
    """Return the key from CREDENTIALS_DIRECTORY/api-key, or None if unusable."""
    directory = environ.get("CREDENTIALS_DIRECTORY")
    if not directory:
        return None
    try:
        with open(os.path.join(directory, "api-key"), "rb") as handle:
            key = handle.read(256).decode("ascii").strip()
    except (OSError, UnicodeError):
        return None
    return key if KEY_PATTERN.fullmatch(key) else None


# status -> (code, safe message, retryable)
ERRORS = {
    400: ("bad_request", "The request is not allowed.", False),
    403: ("forbidden", "The request is not allowed.", False),
    404: ("not_found", "Not found.", False),
    405: ("method_not_allowed", "Only GET is allowed.", False),
    416: ("bad_range", "The range is not allowed.", False),
    429: ("rate_limited", "The preview limit is reached.", True),
    500: ("internal", "The proxy failed.", False),
    502: ("bad_gateway", "The video is not available.", True),
    503: ("upstream_unavailable", "Titles are temporarily unavailable.", True),
}


# The search contract's own wording for a limit that is not the preview's.
SEARCH_ERRORS = {**ERRORS, 429: ("rate_limited", "Too many searches. Try again shortly.", True)}

# The title contract's own wording for its limit.
TITLE_ERRORS = {**ERRORS, 429: ("rate_limited", "Too many titles. Try again shortly.", True)}

# The preview contract's own codes.
PREVIEW_ERRORS = {
    404: ("not_found", "No preview is available.", False),
    503: ("unavailable", "The preview cannot be resolved.", True),
}


USER_AGENT = media.USER_AGENT
JSON_CAP = 2 * 1024 * 1024
IMAGE_CAP = 5 * 1024 * 1024
IMAGE_TYPES = ("image/jpeg", "image/png", "image/webp")
TIMEOUT = 5.0  # per upstream call and for a whole refresh; the TV gives up after 6 s
RESOLVE_DEADLINE = 3.5  # a whole v2 resolve; the TV gives up after 4 s
MANIFEST_TIMEOUT = 2.0
MANIFEST_CAP = 256 * 1024
MANIFEST_TYPES = ("application/vnd.apple.mpegurl", "application/x-mpegurl", "audio/mpegurl")
PORT = 8790
FRESH_SECONDS = 120
STALE_SECONDS = 24 * 60 * 60
CACHE_ENTRIES = 512
# Searches have a cache of their own, shorter and smaller: queries are rarely repeated.
SEARCH_FRESH_SECONDS = 300
SEARCH_STALE_SECONDS = 60 * 60
SEARCH_ENTRIES = 256
TITLE_ENTRIES = 128  # up to 6 parts a title page
BROWSE_ENTRIES = 64  # about 20 MB at most: a browse answer parses to 100-300 KB
# Downloads: the view changes by the second; posters and free space rarely.
DOWNLOADS_FRESH_SECONDS = 5
DOWNLOADS_STALE_SECONDS = 120
DOWNLOADS_SLOW_FRESH_SECONDS = 300
LOG = logging.getLogger("holyarrs-tv-proxy")

# (row id, heading, upstream path). /api/v1/home is not read: its cards have no TMDB id,
# so Recently added could not keep the contract's stable ids.
ROWS = (
    ("trending", "Trending", "/api/v1/discover?row=trending"),
    ("popular", "Popular", "/api/v1/discover?row=popular"),
)

# Sizes and file names as HolyArrs' artwork routes accept them.
TMDB_ART = (r"(w92|w154|w185|w300|w342|w500|w780|w1280|h632|original)/"
            r"([A-Za-z0-9_-]{1,75}\.(?:jpg|png|webp))")
CACHE_ART = r"([A-Za-z0-9_-]{1,100}(?:\.[A-Za-z0-9_-]{1,20}){0,3}\.(?:jpg|jpeg|png|webp))"
UPSTREAM_ART = (
    (re.compile(r"https://image\.tmdb\.org/t/p/" + TMDB_ART), "/img/t/{}/{}"),
    (re.compile(r"/api/v1/artwork/tmdb/" + TMDB_ART), "/img/t/{}/{}"),
    (re.compile(r"/api/v1/artwork/" + CACHE_ART), "/img/c/{}"),
)


class UpstreamError(Exception):
    """kind: auth, rate_limited, timeout, unavailable or not_found. Carries nothing from upstream."""

    def __init__(self, kind, status=None):
        super().__init__(kind)
        self.kind, self.status = kind, status


STATUS_KINDS = {401: "auth", 403: "auth", 404: "not_found", 429: "rate_limited"}


# Client artwork route -> upstream route.
ART_ROUTES = (
    (re.compile("/img/t/" + TMDB_ART), "/api/v1/artwork/tmdb/{}/{}"),
    (re.compile("/img/c/" + CACHE_ART), "/api/v1/artwork/{}"),
)


def upstream_url(value):
    """argparse type: an http(s) base URL without credentials, query or fragment."""
    try:
        parts = urlsplit(value)
        usable = (parts.scheme in ("http", "https") and parts.hostname and parts.port != 0
                  and "@" not in parts.netloc and not set("?#") & set(value)
                  and all("!" <= c <= "~" for c in value))
    except ValueError:  # urlsplit and .port reject malformed hosts and ports
        usable = False
    if not usable:
        raise argparse.ArgumentTypeError("not a usable http(s) URL")
    return value


class Parser(argparse.ArgumentParser):
    def error(self, message):
        # argparse quotes bad arguments, which could be a key typed there by mistake.
        self.print_usage(sys.stderr)
        self.exit(2, "Invalid arguments. See --help. A key is never accepted as an argument.\n")


def fetch(upstream, path, key, *, cap=JSON_CAP, accept="application/json", timeout=TIMEOUT):
    """GET one upstream path and return (headers, body) of a complete 200 answer.

    http.client follows no redirect and uses no environment proxy. timeout bounds the whole exchange.
    """
    if not key:
        raise UpstreamError("unavailable")
    parts = urlsplit(upstream)
    secure = parts.scheme == "https"
    connection = (http.client.HTTPSConnection if secure else http.client.HTTPConnection)(
        parts.hostname, parts.port, timeout=timeout)
    expired = threading.Event()
    timer = None
    try:
        started = time.monotonic()
        connection.connect()
        sock = connection.sock

        def expire():
            expired.set()
            try:
                sock.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass

        timer = threading.Timer(max(0.0, timeout - (time.monotonic() - started)), expire)
        timer.start()
        connection.putrequest("GET", parts.path.rstrip("/") + path, skip_accept_encoding=True)
        connection.putheader("X-Api-Key", key)
        connection.putheader("Accept", accept)
        connection.putheader("User-Agent", USER_AGENT)
        connection.endheaders()
        # Closing the response releases the socket on the error paths too.
        with connection.getresponse() as response:
            if response.status != 200:
                raise UpstreamError(STATUS_KINDS.get(response.status, "unavailable"), response.status)
            body = response.read(cap + 1)
            # response.length is what Content-Length still promises: non-zero means cut short.
            if expired.is_set() or len(body) > cap or response.length:
                raise UpstreamError("timeout" if expired.is_set() else "unavailable")
            return response.headers, body
    except (OSError, http.client.HTTPException, ValueError) as error:
        slow = expired.is_set() or isinstance(error, TimeoutError)
        raise UpstreamError("timeout" if slow else "unavailable") from None
    finally:
        if timer:
            timer.cancel()
        connection.close()


def plain_text(value, limit):
    """Plain text of at most limit UTF-16 code units."""
    if not isinstance(value, str):
        return ""
    kept = "".join(" " if unicodedata.category(c) == "Cc" else c
                   for c in value if unicodedata.category(c) != "Cs").strip()
    return kept.encode("utf-16-le")[:limit * 2].decode("utf-16-le", "ignore").rstrip()


def artwork(value):
    if isinstance(value, str):
        for pattern, local in UPSTREAM_ART:
            match = pattern.fullmatch(value)
            if match:
                return local.format(*match.groups())
    return None


def title(raw):
    """One contract Title from a DiscoverItem, or None."""
    if not isinstance(raw, dict) or raw.get("kind") not in ("movie", "show"):
        return None
    number = raw.get("tmdb_id")
    valid = isinstance(number, str) and re.fullmatch(r"[1-9][0-9]{0,17}", number)
    ident = "%s:%s" % (raw["kind"], number) if valid else None
    name = plain_text(raw.get("name"), 200)
    if not ident or not name:
        return None
    out = {"id": ident, "title": name, "summary": plain_text(raw.get("overview"), 1000), "kind": raw["kind"]}
    year = raw.get("year")
    if type(year) is int and 1870 <= year <= 2100:
        out["year"] = year
    for field in ("poster", "backdrop"):
        path = artwork(raw.get(field))
        if path:
            out[field] = path
    return out


# One upstream call in progress: its time limit (time.monotonic) and the Future of its cache answer.
Flight = collections.namedtuple("Flight", "deadline answer")


class Catalog:
    def __init__(self, upstream, environ, now, clock, timeout, fresh=FRESH_SECONDS, stale=STALE_SECONDS,
                 entries=CACHE_ENTRIES):
        self.upstream, self.environ, self.timeout = upstream, environ, timeout
        self.fresh, self.stale_after, self.entries = fresh, stale, entries
        self.now, self.clock = now, clock
        # name -> (clock reading, wall time, value), the last good answer; least recently used first.
        self.cache = collections.OrderedDict()
        self.flights = {}  # name -> Flight
        self.lock = threading.Lock()  # guards cache and flights

    def parts(self, wanted, deadline=None, load=None):
        """cached() for (name, upstream path, parse) triples, each read by load (default: self.load)."""
        load = load or self.load
        return self.cached([(name, functools.partial(load, name, path, parse))
                            for name, path, parse in wanted], deadline)

    def row(self, row, path):
        try:
            _, body = fetch(self.upstream, path, read_key(self.environ), timeout=self.timeout)
            try:
                listed = json.loads(body.decode("utf-8"))["items"]
            except (ValueError, KeyError, TypeError, RecursionError):
                listed = None
            if not isinstance(listed, list):
                raise UpstreamError("unavailable")
        except UpstreamError as error:
            # A missing catalogue endpoint is an outage; only artwork can be "not found".
            LOG.warning("upstream %s: %s", row, "unavailable" if error.kind == "not_found" else error.kind)
            raise
        found = {}
        for raw in listed:
            entry = title(raw)
            if entry and len(found) < 20:
                found.setdefault(entry["id"], entry)
        if listed and not found:
            LOG.warning("upstream %s: unavailable", row)
            raise UpstreamError("unavailable")
        return list(found.values())

    def load(self, label, path, parse, quiet_missing=False):
        """parse() of one upstream JSON answer; None from it means the answer is unusable.

        quiet_missing: HTTP 400 and 404 are expected answers (logged at INFO, not a warning)."""
        try:
            _, body = fetch(self.upstream, path, read_key(self.environ), timeout=self.timeout)
            try:
                value = parse(json.loads(body.decode("utf-8")))
            except (ValueError, RecursionError):
                value = None
            if value is None:
                raise UpstreamError("unavailable")
        except UpstreamError as error:
            if quiet_missing and error.status in (400, 404):
                LOG.info("upstream %s: not_found", label)
            else:
                LOG.warning("upstream %s: %s", label, "unavailable" if error.kind == "not_found" else error.kind)
            raise
        return value

    def cached(self, wanted, deadline=None):
        """name -> (wall time, value, is stale) for (name, call) pairs; those with nothing to serve are absent.

        A name has one call in flight, shared by everyone who wants it. Calls run together, each
        limited to the timeout, which also covers name lookups that no socket timeout bounds.
        deadline (time.monotonic) can end the caller's wait sooner.
        """
        rows, waiting, due = {}, [], []
        with self.lock:
            now = time.monotonic()
            for row, call in wanted:
                held = self.cache.get(row)
                if held and self.clock() - held[0] < self.fresh:
                    self.cache.move_to_end(row)
                    rows[row] = held[1], held[2], False
                    continue
                flight = self.flights.get(row)
                if flight is None or now >= flight.deadline:
                    flight = self.flights[row] = Flight(now + self.timeout, concurrent.futures.Future())
                    due.append((row, call, flight))
                waiting.append((row, flight))
        for work in due:
            threading.Thread(target=self.fly, args=work, daemon=True).start()
        for row, flight in waiting:
            until = flight.deadline if deadline is None else min(deadline, flight.deadline)
            done, _ = concurrent.futures.wait([flight.answer], max(0.0, until - time.monotonic()))
            if done:
                answer = flight.answer.result()  # raises what the call raised, if not an UpstreamError
            else:
                LOG.warning("upstream %s: timeout", row)
                with self.lock:
                    answer = self.stale(row)
            if answer:
                rows[row] = answer
        return rows

    def fly(self, row, call, flight):
        """Run one call, keep its value and answer everyone waiting for it."""
        try:
            try:
                outcome = call()
            except UpstreamError as error:
                outcome = error
            with self.lock:
                answer = self.settle(row, flight, outcome)
        except BaseException as error:  # re-raised by the request threads
            with self.lock:
                if self.flights.get(row) is flight:
                    del self.flights[row]
                if isinstance(error, explore.Missing):
                    self.cache.pop(row, None)  # gone upstream: an older copy must not come back as stale
            flight.answer.set_exception(error)
        else:
            flight.answer.set_result(answer)

    def settle(self, row, flight, outcome):
        """The answer to a finished call: a cache entry as cached() gives it, or None. Holds the lock."""
        current = self.flights.get(row) is flight
        if current:
            del self.flights[row]
        # A call that was replaced or missed its limit counts as a timeout: what it returns is ignored.
        if not current or time.monotonic() > flight.deadline:
            return self.stale(row)
        if isinstance(outcome, UpstreamError):
            if outcome.kind == "auth":
                # A refused key must not keep serving what it once could read.
                self.cache.pop(row, None)
            return self.stale(row)
        fetched = self.now()
        self.cache[row] = (self.clock(), fetched, outcome)
        self.cache.move_to_end(row)
        while len(self.cache) > self.entries:
            self.cache.popitem(last=False)
        return fetched, outcome, False

    def stale(self, row):
        """The last good answer as stale, if young enough, else None. The caller holds the lock."""
        held = self.cache.get(row)
        if not held or self.clock() - held[0] > self.stale_after:
            return None
        self.cache.move_to_end(row)
        return held[1], held[2], True

    def home(self):
        rows, seen, times, stale, partial = [], {}, [], False, False
        results = self.cached([(row, functools.partial(self.row, row, path)) for row, _, path in ROWS])
        for row, heading, _ in ROWS:
            result = results.get(row)
            if result is None:
                partial = True
                continue
            fetched, items, old = result
            if not items:
                partial = True
                continue
            stale = stale or old
            times.append(fetched)
            items = [seen.setdefault(entry["id"], entry) for entry in items]
            rows.append({"id": row, "heading": heading, "items": items})
        if not rows:
            raise UpstreamError("unavailable")
        every = [entry for row in rows for entry in row["items"]]
        featured = next((entry for entry in every if "backdrop" in entry), every[0])
        stamp = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(min(times)))
        source = "stale" if stale else "partial" if partial else "live"
        return {"schema_version": 1, "generated_at": stamp, "source": source, "featured": featured, "rows": rows}


def read_manifest(catalog, path, timeout):
    """The bytes of one upstream playlist."""
    headers, body = fetch(catalog.upstream, path, read_key(catalog.environ), cap=MANIFEST_CAP,
                          accept=MANIFEST_TYPES[0], timeout=timeout)
    types = headers.get_all("Content-Type", [])
    if (len(types) != 1 or headers.get_content_type() not in MANIFEST_TYPES
            or headers.get("Content-Encoding", "identity") != "identity"):
        raise UpstreamError("unavailable")
    return body


def known(load):
    """load, but a category or genre that HolyArrs does not have (404, or 400 for a genre of another type)
    raises explore.Missing, which no cache keeps."""
    def call(name, path, parse):
        try:
            return load(name, path, parse, quiet_missing=True)
        except UpstreamError as error:
            if error.status in (400, 404):
                raise explore.Missing from None
            raise
    return call


def routed(path):
    """(view, arguments) if path is exactly a request target that may carry a query, else None."""
    return explore.target(path) or search.target(path) or downloads.target(path)


class Handler(BaseHTTPRequestHandler):
    timeout = 10
    cors = False  # set for a GET the TV page may read
    no_store = False
    answered = False  # headers are on their way: nothing else may be written as a new answer

    def do_GET(self):
        try:
            self.route()
        except Exception as error:
            LOG.error("internal error: %s", type(error).__name__)
            self.reply_error(500)

    def route(self):
        # The TV page's Origin is "null". Decided before the guards, so it can read their errors too.
        target = self.requestline.split()[1].partition("?")[0]
        preview = target.startswith(("/tv/v1/preview/", "/tv/v2/preview/"))
        # Paths that never take a query: any query on them names nothing.
        bare = preview or target.startswith(("/tv/v1/media/", "/tv/v1/hls/"))
        # A search answer is never kept: the TV's HTTP cache would hold the query.
        # Downloads are live and say what the household fetches: never kept either.
        self.no_store = bare or target in search.PATHS or target == downloads.PATH
        self.cors = (self.allowed_host() and self.headers.get_all("Origin", []) == ["null"]
                     and (preview or target.startswith(titles.PREFIX)
                          or target in ("/healthz", "/tv/v1/home", downloads.PATH) + explore.PATHS + search.PATHS))
        if self.forbidden():
            return self.reply_error(403)
        # Any query on a preview, media or HLS path, even a bare "?", names nothing: answered before the other refusals.
        if bare and "?" in self.requestline.split()[1]:
            return self.reply_preview_error(404) if preview else self.reply_error(404)
        # Under /tv/v2/new/ only the two exact paths exist: a trailing slash or another path is not found,
        # whatever query it carries. (The exact paths with a bad or missing query are 400, in refusal().)
        if target.startswith("/tv/v2/new/") and target not in newpop.PATHS and "?" in self.requestline.split()[1]:
            return self.reply_error(404)
        refusal = self.refusal()
        if refusal:
            return self.reply_error(refusal)
        # The raw target: self.path has repeated leading slashes collapsed.
        path = self.requestline.split()[1]
        found = routed(path)
        if found:
            if found[0] == "downloads":
                return self.downloads(*found[1])
            return self.search(*found[1]) if found[0] == "search" else self.explore(*found)
        found = titles.target(path)
        if found:
            return self.title(*found)
        if path == "/healthz":
            return self.reply_json(200, {"status": "ok", "ready": read_key(self.server.environ) is not None})
        if path == "/tv/v1/home":
            try:
                answer = self.server.catalog.home()
            except UpstreamError:
                return self.reply_error(503)
            return self.reply_json(200, answer)
        match = media.PREVIEW_PATH.fullmatch(path)
        if match:
            return self.preview(1, *match.groups())
        match = media.PREVIEW2_PATH.fullmatch(path)
        if match:
            return self.preview(2, *match.groups())
        for pattern, upstream_path in ART_ROUTES:
            match = pattern.fullmatch(path)
            if match:
                return self.image(upstream_path.format(*match.groups()))
        match = media.MEDIA_PATH.fullmatch(path)
        if match:
            entry = self.server.tokens.get(match[1])
            if entry and entry.url:
                return self.server.relay.serve(self, entry)
        match = media.HLS_PATH.fullmatch(path)
        if match:
            entry = self.server.tokens.get(match[1])
            if entry:
                return self.server.segments.route(self, entry, match[2])
        if preview:
            return self.reply_preview_error(404)
        self.reply_error(404)

    def explore(self, view, arguments):
        owner = self.server.newpop if view in newpop.VIEWS else self.server.explore
        try:
            answer = getattr(owner, view)(*arguments)
        except explore.Missing:
            return self.reply_error(404)
        if answer is None:
            return self.reply_error(503)
        # A page that is still being built, or has rows but no hero yet, must not be kept by anyone.
        if view in newpop.VIEWS and not newpop.NewPopular.kept(answer):
            self.no_store = True
        self.reply(200, "application/json; charset=utf-8", explore.encode(answer))

    def downloads(self, kind):
        answer = self.server.downloads.answer(kind)
        if answer is None:
            return self.reply_error(503)
        self.reply(200, "application/json; charset=utf-8", explore.encode(answer))

    def search(self, kind, raw):
        try:
            answer = self.server.search.answer(kind, raw)
        except search.Rejected as error:
            return self.reply_error(error.status, SEARCH_ERRORS)
        self.reply(200, "application/json; charset=utf-8", explore.encode(answer))

    def title(self, view, arguments):
        try:
            answer = getattr(self.server.titles, view)(*arguments)
        except explore.Missing:
            return self.reply_error(404)
        except search.Rejected as error:
            return self.reply_error(error.status, TITLE_ERRORS)
        self.reply(200, "application/json; charset=utf-8", explore.encode(answer))

    def preview(self, version, kind, number):
        catalog = self.server.catalog
        title = "%s:%s" % (kind, number)
        deadline = time.monotonic() + self.server.resolve_deadline

        def load():
            timeout = catalog.timeout if version == 1 else min(catalog.timeout, self.server.resolve_deadline)
            return fetch(catalog.upstream, "/api/v1/trailer/%s/%s" % (kind, number), read_key(catalog.environ),
                         cap=media.BODY_CAP, timeout=timeout)[1]

        def find(path):
            left = min(self.server.manifest_timeout, deadline - time.monotonic())
            if left <= 0:
                LOG.warning("upstream hls master: timeout")
                return None
            try:
                body = read_manifest(catalog, path, left)
            except UpstreamError as error:
                LOG.warning("upstream hls master: %s", error.kind)
                return None
            return media.offer_hls(path, body)

        try:
            if version == 1:
                found = self.server.tokens.resolve(title, load)
            else:
                found = self.server.tokens.offer(title, load, find)
        except UpstreamError as error:
            LOG.warning("upstream preview: %s", error.kind)
            return self.reply_preview_error(404 if error.status in (403, 404, 409) else 503)
        except media.PreviewError as error:
            LOG.warning("upstream preview: %s", PREVIEW_ERRORS[error.status][0])
            return self.reply_preview_error(error.status)
        self.reply_json(200, {"schema_version": version, "preview": found})

    def reply_preview_error(self, status):
        code, message, retryable = PREVIEW_ERRORS[status]
        error = {"code": code, "message": message, "retryable": retryable}
        self.reply_json(status, {"schema_version": 1, "error": error})

    def image(self, path):
        catalog = self.server.catalog
        try:
            headers, body = fetch(catalog.upstream, path, read_key(catalog.environ), cap=IMAGE_CAP,
                                  accept=", ".join(IMAGE_TYPES), timeout=catalog.timeout)
            content_type = headers.get_content_type() if "Content-Type" in headers else ""
            if content_type not in IMAGE_TYPES or headers.get("Content-Encoding", "identity") != "identity":
                raise UpstreamError("unavailable")
        except UpstreamError as error:
            LOG.warning("upstream artwork: %s", error.kind)
            return self.reply_error(404 if error.kind == "not_found" else 503)
        self.reply(200, content_type, body)

    def allowed_host(self):
        hosts = self.headers.get_all("Host", [])
        return len(hosts) == 1 and hosts[0] in self.server.allowed_hosts

    def forbidden(self):
        """Whether the Host or Origin guard rejects this request."""
        return not self.allowed_host() or self.headers.get_all("Origin", []) not in ([], ["null"])

    def refusal(self):
        """Status to refuse an allowed caller's request with, or None."""
        # Only the exact v2 targets may carry a query.
        raw = self.requestline.split()[1]
        query = "?" in raw and not routed(raw)
        # new.v2 answers a missing query with 400, not 404.
        if query or raw in newpop.PATHS or "Transfer-Encoding" in self.headers:
            return 400
        if self.headers.get_all("Content-Length", []) not in ([], ["0"]):
            return 400
        return None

    def send_error(self, code, message=None, explain=None):
        # The stdlib page echoes the method and request line. 501 means "no do_<method>".
        self.reply_error(405 if code == 501 else 400)

    def reply_error(self, status, errors=ERRORS):
        code, message, retryable = errors[status]
        error = {"code": code, "message": message, "retryable": retryable}
        self.reply_json(status, {"schema_version": 1, "error": error})

    def reply_json(self, status, value):
        self.reply(status, "application/json; charset=utf-8", json.dumps(value, ensure_ascii=False).encode())

    def end_headers(self):
        self.answered = True  # first: a failed write may still have sent part of them
        super().end_headers()

    def reply(self, status, content_type, body):
        if self.answered:
            return  # HTTP/1.0: returning closes the connection
        self.send_response_only(status)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("X-Content-Type-Options", "nosniff")
        if self.no_store:
            self.send_header("Cache-Control", "no-store")
        if self.cors:
            # Literals only: nothing from the request reaches a response header.
            self.send_header("Access-Control-Allow-Origin", "null")
            self.send_header("Vary", "Origin")
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(body)

    def log_message(self, format, *args):
        pass  # request lines and headers are never logged


class Server(ThreadingHTTPServer):
    def handle_error(self, request, client_address):
        # The default prints a traceback, whose message could carry request or upstream data.
        LOG.warning("connection error: %s", sys.exc_info()[0].__name__)


def make_server(address, upstream, *, environ=os.environ, now=time.time, clock=time.monotonic, timeout=TIMEOUT,
                resolve=media.system_resolve, connect=media.tls_connect):
    server = Server(address, Handler)
    server.environ = environ
    server.resolve_deadline, server.manifest_timeout = RESOLVE_DEADLINE, MANIFEST_TIMEOUT
    server.catalog = Catalog(upstream, environ, now, clock, timeout)
    # Browse has its own small cache, so walking every category cannot evict home's parts or exhaust memory.
    server.browses = Catalog(upstream, environ, now, clock, timeout, FRESH_SECONDS, STALE_SECONDS, BROWSE_ENTRIES)
    server.explore = explore.Explore(server.catalog.parts, plain_text, artwork, timeout, known(server.browses.load),
                                     server.browses.parts)
    server.newpop = newpop.NewPopular(server.explore, now, server.browses.load)
    server.searches = Catalog(upstream, environ, now, clock, timeout, SEARCH_FRESH_SECONDS, SEARCH_STALE_SECONDS,
                              SEARCH_ENTRIES)
    server.shelves = Catalog(upstream, environ, now, clock, search.SHELF_TIMEOUT, SEARCH_FRESH_SECONDS,
                             SEARCH_STALE_SECONDS, 1)
    server.search = search.Search(server.searches, server.shelves, server.explore, clock, UpstreamError)
    # Title pages too: opening many titles cannot evict home's parts.
    server.pages = Catalog(upstream, environ, now, clock, timeout, FRESH_SECONDS, STALE_SECONDS, TITLE_ENTRIES)
    server.titles = titles.Titles(server.pages, server.explore, server.newpop, clock, UpstreamError)
    # Downloads have caches of their own, so a TV left on that page cannot evict home's parts.
    server.downloads_live = Catalog(upstream, environ, now, clock, timeout, DOWNLOADS_FRESH_SECONDS,
                                    DOWNLOADS_STALE_SECONDS, 1)
    server.downloads_slow = Catalog(upstream, environ, now, clock, timeout, DOWNLOADS_SLOW_FRESH_SECONDS,
                                    STALE_SECONDS, 2)
    server.downloads = downloads.Downloads(server.downloads_live.parts, server.downloads_slow.parts,
                                           server.newpop.plain, artwork, timeout)
    server.tokens = media.Tokens(now, clock)
    server.relay = media.Relay(server.tokens, resolve, connect)

    def load(path):
        try:
            return read_manifest(server.catalog, path, server.manifest_timeout)
        except UpstreamError as error:
            LOG.warning("upstream hls playlist: %s", error.kind)
            return None

    server.segments = media.HlsRelay(server.tokens, upstream, lambda: read_key(environ), load)
    port = server.server_address[1]
    server.allowed_hosts = {"127.0.0.1:%d" % port, "localhost:%d" % port}
    return server


def main(argv=None, *, serve=ThreadingHTTPServer.serve_forever):
    parser = Parser(description=__doc__, allow_abbrev=False)
    parser.add_argument("--upstream", required=True, type=upstream_url, help="HolyArrs base URL")
    parser.add_argument("--port", type=int, default=PORT, choices=range(65536), metavar="PORT")
    args = parser.parse_args(argv)
    logging.basicConfig(level=logging.INFO, format="%(levelname)s %(message)s")
    with make_server(("127.0.0.1", args.port), args.upstream) as server:
        serve(server)
    return 0


if __name__ == "__main__":
    sys.exit(main())
