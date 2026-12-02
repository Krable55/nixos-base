"""The search.v2 answer: HolyArrs title and show lookups, normalized to home.v2 shapes for the TV.

The search term is private. It reaches the upstream path and the answer's own "q" and nothing
else: cache and log names carry a keyed digest of it, new at each start.
"""
import collections
import functools
import hashlib
import hmac
import re
import secrets
import threading
import time
import unicodedata
from urllib.parse import quote, unquote

import explore

# The exact raw target, matched before anything is decoded: what encodeURIComponent produces.
PATTERN = re.compile(r"/tv/v2/search\?type=(all|movies|shows)&q=((?:[A-Za-z0-9_.!~*'()-]|%[0-9A-Fa-f]{2}){2,576})")
PATHS = ("/tv/v2/search",)
MIN_UNITS, MAX_UNITS = 2, 64
DEADLINE = 4.0  # a whole request; the TV gives up after 6 s
BYTES = 90 * 1024  # trailing items are dropped here: below the contract's hard 96 KiB
TOP_CAP = 6
BUCKET_CAPACITY, BUCKET_RATE = 6, 1.5  # upstream fetches, and refilled per second
FETCHES = 4  # upstream fetches at once
REFUSALS_KEPT = 1024
# Group -> (upstream path before the term, answer key and row id, row heading).
GROUPS = {"movie": ("/api/v1/titles/lookup?term=", "movies", "Movies"),
          "show": ("/api/v1/shows/lookup?term=", "shows", "TV Shows")}
SCOPES = {"all": ("movie", "show"), "movies": ("movie",), "shows": ("show",)}


class Rejected(Exception):
    """The request is answered with this status: 400, 429 or 503."""

    def __init__(self, status):
        super().__init__(status)
        self.status = status


def target(path):
    """("search", (type, raw q)) if path is exactly a search request target, else None."""
    match = PATTERN.fullmatch(path)
    return ("search", match.groups()) if match else None


def units(text):
    return len(text.encode("utf-16-le", "surrogatepass")) // 2


def normalize(text):
    """The term: no surrogate, controls as spaces, NFC, one space between words, 2 to 64 UTF-16 units."""
    if any(unicodedata.category(c) == "Cs" for c in text):
        raise Rejected(400)
    text = "".join(" " if unicodedata.category(c) in ("Cc", "Cf") else c for c in text)
    term = " ".join(unicodedata.normalize("NFC", text).split())
    if not MIN_UNITS <= units(term) <= MAX_UNITS:
        raise Rejected(400)
    return term


def decode_term(raw):
    try:
        text = unquote(raw, errors="strict")
    except UnicodeDecodeError:
        raise Rejected(400) from None
    return normalize(text)


def top_matches(term, movies, shows):
    """At most TOP_CAP of the (id, Title, extra) entries, as HolyArrs rankTop orders them: the first exact
    name of each group, then what remains of the groups in turn."""
    wanted = term.strip().lower()  # lower(), not casefold(): JS toLocaleLowerCase
    groups = [list(movies), list(shows)]
    first = [hit for hit in (next((e for e in g if e[1]["title"].strip().lower() == wanted), None) for g in groups)
             if hit]
    taken = {e[0] for e in first}
    rest = [[e for e in g if e[0] not in taken] for g in groups]
    picked = list(first)
    for rank in range(max(map(len, rest), default=0)):
        for group in rest:
            if rank < len(group) and len(picked) < TOP_CAP:
                picked.append(group[rank])
    return picked[:TOP_CAP]


class Bucket:
    """A token bucket: capacity tokens, refilled at rate a second by clock."""

    def __init__(self, capacity, rate, clock):
        self.capacity, self.rate, self.clock = capacity, rate, clock
        self.tokens, self.stamp = float(capacity), clock()
        self.lock = threading.Lock()

    def take(self):
        with self.lock:
            now = self.clock()
            self.tokens = min(float(self.capacity), self.tokens + max(0.0, now - self.stamp) * self.rate)
            self.stamp = now
            if self.tokens < 1:
                return False
            self.tokens -= 1
            return True


SALT = secrets.token_bytes(32)  # new at each start: the cache is in memory only, so nothing needs it to last


def label(kind, term):
    """The part name: what the cache keeps and the log shows. Case-insensitive, keyed, and never the term."""
    return "search %s %s" % (kind, hmac.new(SALT, term.lower().encode("utf-8"), hashlib.sha256).hexdigest()[:16])


class Search:
    """Answers search requests from catalog, a Catalog of its own, so that searches never evict home parts.

    error makes the exception that a refused fetch raises inside catalog. The bucket is spent
    only when an upstream fetch really starts: cache hits and shared calls are free.
    """

    def __init__(self, catalog, source, clock, error, deadline=DEADLINE):
        self.catalog, self.source, self.error, self.deadline = catalog, source, error, deadline
        self.bucket = Bucket(BUCKET_CAPACITY, BUCKET_RATE, clock)
        self.slots = threading.BoundedSemaphore(FETCHES)
        self.refusals = collections.Counter()  # part name -> fetches refused
        self.lock = threading.Lock()

    def answer(self, kind, raw):
        """The search.v2 answer for the request's type and raw q. Raises Rejected."""
        term = decode_term(raw)
        wanted, names = [], {}
        for group in SCOPES[kind]:
            prefix = GROUPS[group][0]
            name = label(group, term)
            names[group] = name
            path = prefix + quote(term, safe="")
            wanted.append((name, functools.partial(self.fetch, name, path, self.parser(group))))
        with self.lock:
            before = {name: self.refusals[name] for name in names.values()}
        parts = self.catalog.cached(wanted, time.monotonic() + self.deadline)
        if not parts:
            with self.lock:
                refused = any(self.refusals[name] > before[name] for name in names.values())
            raise Rejected(429 if refused else 503)
        found = {group: parts[name][1] for group, name in names.items() if name in parts}
        rows = []
        if kind == "all" and found.get("movie") and found.get("show"):
            rows.append(("top", {"type": "search_top", "layout": "poster", "heading": "Top matches"},
                         top_matches(term, found["movie"], found["show"])))
        for group in SCOPES[kind]:
            if found.get(group):
                _, row, heading = GROUPS[group]
                rows.append((row, {"type": "search_" + row, "layout": "poster", "heading": heading}, found[group]))
        titles = {}
        listed = explore.assemble(rows, titles)
        partial = len(parts) < len(wanted)
        return explore.fit({**explore.envelope(kind, parts, partial), "q": term, "titles": titles,
                            "rows": listed, "more": False}, BYTES)

    def fetch(self, name, path, parse):
        """One upstream lookup, if the limits allow it."""
        if not self.slots.acquire(blocking=False):
            self.refuse(name)
        try:
            if not self.bucket.take():
                self.refuse(name)
            try:
                return self.catalog.load(name, path, parse)
            except self.error as error:
                if error.kind == "rate_limited":  # HolyArrs' own limit (a Kid key's lookups too) is a 429 here as well
                    self.refuse(name)
                raise
        finally:
            self.slots.release()

    def refuse(self, name):
        with self.lock:
            if len(self.refusals) >= REFUSALS_KEPT:
                self.refusals.clear()
            self.refusals[name] += 1
        raise self.error("rate_limited")

    def parser(self, group):
        key = GROUPS[group][1]

        def parse(raw):
            """The usable (id, Title, extra) entries of one lookup answer, or None if it is unusable."""
            if not isinstance(raw, dict) or key not in raw:
                return None
            listed = [] if raw[key] is None else raw[key]  # an empty Go slice may be sent as null
            if not isinstance(listed, list):
                return None
            found = {}
            for item in explore.objects(listed):
                entry = self.item(group, item)
                if entry and len(found) < explore.ITEM_CAP:
                    found.setdefault(entry[0], entry)
            return list(found.values())

        return parse

    def item(self, group, raw):
        """(id, Title, extra) from a lookup item, or None. Hidden items and items without a TMDB id are dropped."""
        if raw.get("hidden") is True:
            return None
        ids = raw.get("ids")
        number = ids.get("tmdb") if isinstance(ids, dict) else None
        if type(number) is int:
            number = str(number)
        owned = raw.get("title_id")
        owned = (type(owned) is int and owned > 0) or (isinstance(owned, str) and bool(owned))
        view = {"kind": group, "tmdb_id": number, "in_library": owned}
        for field in ("name", "overview", "year", "genres", "poster", "backdrop", "owned_on", "ask"):
            view[field] = raw.get(field)
        return self.source.title(view)
