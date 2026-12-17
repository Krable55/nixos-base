"""The search.v2 answer: HolyArrs title, show and people lookups, normalized to home.v2 shapes for the TV.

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
PATTERN = re.compile(r"/tv/v2/search\?type=(all|movies|shows|people)&q=((?:[A-Za-z0-9_.!~*'()-]|%[0-9A-Fa-f]{2}){2,576})")
SHELF = "/tv/v2/search?type=people"  # without a term: the people of the Library
PATHS = ("/tv/v2/search",)
MIN_UNITS, MAX_UNITS = 2, 64
DEADLINE = 4.0  # a whole request; the TV gives up after 6 s
# The shelf's upstream call, which goes on after the request. HolyArrs may need far longer than DEADLINE to build the
# shelf, and it keeps an incomplete one for everybody if its caller leaves.
SHELF_TIMEOUT = 60.0
BYTES = 90 * 1024  # trailing items are dropped here: below the contract's hard 96 KiB
TOP_CAP = 6
BUCKET_CAPACITY, BUCKET_RATE = 6, 1.5  # upstream fetches, and refilled per second
FETCHES = 4  # upstream fetches at once
REFUSALS_KEPT = 1024
# Group -> (upstream path before the term, answer key and row id, row heading).
GROUPS = {"movie": ("/api/v1/titles/lookup?term=", "movies", "Movies"),
          "show": ("/api/v1/shows/lookup?term=", "shows", "TV Shows")}
SCOPES = {"all": ("movie", "show"), "movies": ("movie",), "shows": ("show",)}
# People: a whole answer at these caps is always below BYTES, so it is never trimmed.
PEOPLE_CAP = 96  # HolyArrs sends at most 48 counted people, and the composers of the newest titles
PERSON_NAME_CAP, DEPARTMENT_CAP = 60, 24
PERSON_ID = re.compile(r"[1-9][0-9]{0,17}")
COUNT_NOTE = re.compile(r"[1-9][0-9]{0,5} titles?")
PORTRAIT = "/img/t/h632/"  # TMDB's own profile size that fills a tile


class Rejected(Exception):
    """The request is answered with this status: 400, 429 or 503."""

    def __init__(self, status):
        super().__init__(status)
        self.status = status


def target(path):
    """("search", (type, raw q)) if path is exactly a search request target, else None. The shelf's raw q is None."""
    if path == SHELF:
        return "search", ("people", None)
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

    shelves is the Catalog of the Library shelf alone, whose calls may last SHELF_TIMEOUT.
    error makes the exception that a refused fetch raises inside catalog. The bucket is spent
    only when an upstream fetch really starts: cache hits and shared calls are free.
    """

    def __init__(self, catalog, shelves, source, clock, error, deadline=DEADLINE):
        self.catalog, self.shelves, self.source, self.error, self.deadline = catalog, shelves, source, error, deadline
        self.bucket = Bucket(BUCKET_CAPACITY, BUCKET_RATE, clock)
        self.slots = threading.BoundedSemaphore(FETCHES)
        self.refusals = collections.Counter()  # part name -> fetches refused
        self.lock = threading.Lock()

    def answer(self, kind, raw):
        """The search.v2 answer for the request's type and raw q. Raises Rejected."""
        if kind == "people":
            return self.people(raw)
        term = decode_term(raw)
        wanted, names = [], {}
        for group in SCOPES[kind]:
            prefix = GROUPS[group][0]
            name = label(group, term)
            names[group] = name
            wanted.append((name, prefix + quote(term, safe=""), self.parser(group)))
        parts = self.read(self.catalog, self.fetch, wanted)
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

    def people(self, raw):
        """The people of the Library (raw is None) or those whose name matches raw q. Raises Rejected."""
        if raw is None:
            echo, name, path = {}, "search people library", "/api/v1/people/shelves/library"
            row, heading = "library", "From your Library"
            # One shared call at a time, so it needs no slot: a long build must not hold one.
            catalog, fetch = self.shelves, functools.partial(self.load, self.shelves)
        else:
            term = decode_term(raw)
            echo, name, path = {"q": term}, label("people", term), "/api/v1/people/search?q=" + quote(term, safe="")
            row, heading = "people", "People"
            catalog, fetch = self.catalog, self.fetch
        parts = self.read(catalog, fetch, [(name, path, self.persons)])
        entries = parts[name][1]
        rows = [(row, {"type": "search_" + row, "layout": "portrait", "heading": heading}, entries)] if entries else []
        people = {}
        listed = explore.assemble(rows, people)
        return {**explore.envelope("people", parts, False), **echo, "people": people, "rows": listed, "more": False}

    def read(self, catalog, fetch, wanted):
        """The parts of the (name, upstream path, parse) triples, at least one, from catalog or fetch. Raises Rejected."""
        names = [name for name, _, _ in wanted]
        with self.lock:
            before = {name: self.refusals[name] for name in names}
        parts = catalog.cached([(spec[0], functools.partial(fetch, *spec)) for spec in wanted],
                               time.monotonic() + self.deadline)
        if not parts:
            with self.lock:
                refused = any(self.refusals[name] > before[name] for name in names)
            raise Rejected(429 if refused else 503)
        return parts

    def fetch(self, name, path, parse):
        """One upstream lookup, if the limits allow it."""
        if not self.slots.acquire(blocking=False):
            self.refuse(name)
        try:
            return self.load(self.catalog, name, path, parse)
        finally:
            self.slots.release()

    def load(self, catalog, name, path, parse):
        """One upstream call of catalog, if the bucket allows it."""
        if not self.bucket.take():
            self.refuse(name)
        try:
            return catalog.load(name, path, parse)
        except self.error as error:
            if error.kind == "rate_limited":  # HolyArrs' own limit (a Kid key's lookups too) is a 429 here as well
                self.refuse(name)
            raise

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

    def persons(self, raw):
        """The usable (id, Person, extra) entries of a people answer, or None if it is unusable.

        Only the name, department, portrait and Library count are copied: no biography, dates or credits."""
        if not isinstance(raw, dict) or "people" not in raw:
            return None
        listed = [] if raw["people"] is None else raw["people"]
        if not isinstance(listed, list):
            return None
        found = {}
        for item in explore.objects(listed):
            number, name = item.get("id"), self.source.public(item.get("name"), PERSON_NAME_CAP)
            if len(found) == PEOPLE_CAP or not name or not isinstance(number, str) or not PERSON_ID.fullmatch(number):
                continue
            person = {"name": name}
            department = self.source.public(item.get("department"), DEPARTMENT_CAP)
            if department:
                person["department"] = department
            path = self.source.art(item.get("profile"))
            if path:
                person["portrait"] = explore.TMDB_SIZE.sub(PORTRAIT, path)
            note = item.get("note")
            extra = {"note": note} if isinstance(note, str) and COUNT_NOTE.fullmatch(note) else {}
            ident = "person:" + number
            found.setdefault(ident, (ident, person, extra))
        return list(found.values())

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
