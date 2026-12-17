"""Shared pieces of the title.v2 golden generator: the Python oracle's wiring, hostile values and mutation.

Never writes bytecode. Run the generator as  python3 -I -B gen_golden.py  from this directory.
"""
import copy
import functools
import gzip
import hashlib
import json
import logging
import os
import sys

sys.dont_write_bytecode = True
HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.abspath(os.path.join(HERE, "..", "..", "..", "..", "..", ".."))
sys.path.insert(0, os.path.join(ROOT, "packages", "holyarrs-tv-proxy"))
import explore  # noqa: E402
import newpop  # noqa: E402
import proxy  # noqa: E402
import search  # noqa: E402
import title  # noqa: E402

logging.disable(logging.CRITICAL)
KEY = b"0123456789abcdef0123456789abcdef"
search.SALT = KEY  # the labels are keyed; the Go test uses the same key
BASE = 1768478400  # 2026-01-15T12:00:00Z
EX = explore.Explore(None, proxy.plain_text, proxy.artwork)
PAGE = newpop.NewPopular(EX)
DEFAULT_BYTES, DEFAULT_SEASON_BYTES = title.BYTES, title.SEASON_BYTES


class Err(Exception):
    """The upstream error of the oracle's catalog: a status, and a kind as UpstreamError has."""

    def __init__(self, status, kind="unavailable"):
        super().__init__(status)
        self.status, self.kind = status, kind


class Fake:
    """A Catalog with nothing but the two methods Titles uses: it records the calls, and answers from the case."""

    def __init__(self, case):
        self.case, self.calls, self.paths = case, [], []

    def cached(self, wanted, deadline=None):
        self.calls.append([name for name, _ in wanted])
        self.paths.append([call.args[1] for _, call in wanted])
        rows = {}
        for name, call in wanted:
            try:
                value = call()
            except Err:
                continue  # an upstream error leaves the part out; explore.Missing goes on up
            if value is not None:
                path = call.args[1]
                fetched = self.case["fetched"].get(path, BASE)
                rows[name] = (fetched, value, path in self.case["stale"])
        return rows

    def load(self, name, path, parse):
        status = self.case["status"].get(path)
        if status:
            raise Err(status)
        if path not in self.case["raw"]:
            raise Err(503)
        return parse(copy.deepcopy(self.case["raw"][path]))


def titles_for(case):
    fake = Fake(case)
    return title.Titles(fake, EX, PAGE, lambda: 0.0, Err), fake


def numbers(value):
    """value with every integral float as an int: the form the two sides compare."""
    if isinstance(value, float) and value.is_integer():
        return int(value)
    if isinstance(value, dict):
        return {k: numbers(v) for k, v in value.items()}
    if isinstance(value, list):
        return [numbers(v) for v in value]
    return value


def integral_floats(value):
    """How many floats of value Python writes as x.0, where Go writes x: two bytes each."""
    if isinstance(value, float):
        return 1 if value.is_integer() else 0
    if isinstance(value, dict):
        return sum(integral_floats(v) for v in value.values())
    if isinstance(value, list):
        return sum(integral_floats(v) for v in value)
    return 0


def canonical(value):
    return json.dumps(numbers(value), sort_keys=True, separators=(",", ":"), ensure_ascii=True)


def digest(value):
    return hashlib.sha256(canonical(value).encode()).hexdigest()


def encoded_size(answer):
    return len(explore.encode(answer))


def write_gz(path, value):
    with gzip.GzipFile(path, "wb", mtime=0) as handle:
        handle.write(json.dumps(value, separators=(",", ":"), ensure_ascii=True).encode())


# ---- hostile values -------------------------------------------------------------------------------

TMDB = "https://image.tmdb.org/t/p/"
ART = [TMDB + "w342/p%d.jpg", TMDB + "w1280/b%d.jpg", TMDB + "original/o%d.png", "/api/v1/artwork/tmdb/w780/c%d.webp",
       "/api/v1/artwork/cache%d.jpg", "/api/v1/artwork/a.b.c%d.png", "https://evil.test/t/p/w342/p%d.jpg", "http://image.tmdb.org/t/p/w342/p%d.jpg",
       TMDB + "w999/p%d.jpg", "/api/v1/artwork/../x%d.jpg", TMDB + "w342/p%d.gif", "/api/v1/artwork/tmdb/w92/x%d.jpg?x=1", "https://assets.example.test/x%d.png", ""]
WORDS = ["Night", "Garden", "Heist", "Quiet", "Orbit", "Maple", "Tide", "Ember", "Harbor", "Velvet", "Zeal", "Ünï", "Café", "世界",
         "naïve", "Ångström", "Ωmega", "İstanbul", "ǅ", "Straße"]
HOSTILE_TEXT = ["", " ", "   ", "\t\n", "\x00", "a\x00b", "\x1f\x7f", "\u0085x\u0085", "x y", " nb ", "﻿z", "<b>bold</b>", "a<b", "a>b", "<<b>>x",
                "&lt;i&gt;x&lt;/i&gt;", "&amp;lt;b&amp;gt;", "&#60;b&#62;t&#60;/b&#62;", "&amp;amp;amp;amp;", "&nbsp;x&nbsp;", "&#x1F600;", "&#0;", "&#x80;&#x9f;",
                "&#xD800;", "&#1114112;", "&#99999999999999999999;", "&copy 2020", "&notit;", "&ampx", "&AMP;", "http://x.test/a", "www.x.test", "a@b.test",
                "token=abc", "key : v", "secret=", "Bearer abc", "bearer\tx", "api/v1", "host.local", "10.0.0.1", "1.2.3.4", "a.b/c", "x.com/y", "hak_abc",
                "localhost", "localhostx", "a" * 40, "a" * 39 + "1", "a1" + "b" * 40, "-" * 41, "٣" * 41, "0123456789" * 5, "a" * 300, "\U0001F600" * 200,
                "é" * 250, "Ünï co", "ǆ", "x" * 61, "y" * 201, "word " * 100, "　wide　", "a b", "a\x1cb", "tab\there", "line\nbreak", "ﬁ ligature", "ß", "İ", "K",
                "ſ", "ı", "mixed <b>and</b> http://z.test", "two  spaces", "a b", "a b", "é", "Dr. Who?"]
JUNK = [None, True, False, 0, -1, 1, 2, 7, 9, 10, 11, 28, 100, 101, 999, 1000, 9999, 10000, 99999, 100000, 2020, 1869, 1870, 2100, 2101, 1.5, 7.25, 0.04, 0.05,
        10.04, 1e5, 2.0, 10 ** 15, 10 ** 15 + 1, 10 ** 16, 10 ** 16 + 1, 10 ** 25, -10 ** 25, "", " ", "x", "movie", "show", "actor", "director", "creator",
        "available", "in_library", "HD", "4K", "US", "en", "imdb", "2026-01-02", "2026-13-45", "20260102", [], {}, [1, "a", None], {"a": 1}, "tmdb:5", "5", "05"] + HOSTILE_TEXT[:14]


def walk(rng, value, depth=0):
    if isinstance(value, dict) and value:
        key = rng.choice(sorted(value))
        child = value[key]
        if isinstance(child, (dict, list)) and child and rng.random() < 0.7 and depth < 7:
            return walk(rng, child, depth + 1)
        return value, key
    if isinstance(value, list) and value:
        key = rng.randrange(len(value))
        child = value[key]
        if isinstance(child, (dict, list)) and child and rng.random() < 0.7 and depth < 7:
            return walk(rng, child, depth + 1)
        return value, key
    return None, None


def mutate(rng, value, times):
    value = copy.deepcopy(value)
    for _ in range(times):
        box, key = walk(rng, value)
        if box is None:
            break
        op = rng.random()
        if op < 0.5:
            box[key] = copy.deepcopy(rng.choice(JUNK))
        elif op < 0.62:
            del box[key]
        elif op < 0.72 and isinstance(box, list):
            box.insert(key, copy.deepcopy(box[rng.randrange(len(box))]))
        elif op < 0.8 and isinstance(box, list):
            rng.shuffle(box)
        elif op < 0.9 and isinstance(box[key], str):
            box[key] = box[key] + rng.choice(HOSTILE_TEXT)
        else:
            box[key] = rng.choice(HOSTILE_TEXT)
    return value


def words(rng):
    r = rng.random()
    if r < 0.6:
        return " ".join(rng.choice(WORDS) for _ in range(rng.randint(1, 5)))
    if r < 0.85:
        return rng.choice(HOSTILE_TEXT)
    return rng.choice(WORDS) + " " + rng.choice(HOSTILE_TEXT)


def art(rng, number):
    chosen = rng.choice(ART)
    return chosen % number if "%d" in chosen else chosen


def item(rng, number, kind=None):
    """A synthetic upstream ItemView."""
    kind = kind or rng.choice(("movie", "show"))
    out = {"tmdb_id": str(number), "kind": kind, "name": words(rng) if rng.random() < 0.7 else "Title %d" % number}
    if rng.random() < 0.6:
        out["overview"] = words(rng) if rng.random() < 0.6 else " ".join(rng.choice(WORDS) for _ in range(rng.randint(10, 80)))
    if rng.random() < 0.6:
        out["year"] = rng.choice((1869, 1870, 1999, 2020, 2100, 2101, "2020", 2020.0, True, None))
    if rng.random() < 0.6:
        out["genres"] = [words(rng) for _ in range(rng.randint(0, 5))]
    for field in ("poster", "backdrop", "card_art", "card_logo"):
        if rng.random() < 0.4:
            out[field] = art(rng, number)
    if "card_art" in out and rng.random() < 0.7:
        out["art_has_title"] = rng.choice((True, False, "yes", None, 1))
    if rng.random() < 0.3:
        out["in_library"] = rng.choice((True, False, 1, "true"))
    if rng.random() < 0.2:
        out["owned_on"] = rng.choice(([], ["plex"], "plex", [None], {}))
    if rng.random() < 0.3:
        out["ask"] = rng.choice((None, {"state": "asked"}, {"state": "approved"}, {"state": "turned_down"}, {"state": "available"}, {"state": "x"}, {"state": 3}, "asked"))
    if rng.random() < 0.3:
        out["trailer_key"] = rng.choice(("KEY%d" % number, "", None, 5, "x" * 20))
    if rng.random() < 0.4:
        out["fresh"] = {"kind": rng.choice(("new_episode", "new_season", "recently_added", "coming", "season_coming", "new_release", "Bad Kind", "", None, 5, "x" * 33)),
                        "text": rng.choice(("New", "Coming Feb 3", "", "  ", "see http://x.test", "<b>New</b>", "x" * 40, None, 7, "Ünï"))}
    return out


def clean_known(body):
    """The movies of a people body with their free text made the same under the two readings of it.

    The Python proxy reads a known title as a search lookup item (explore.title: controls only), the Go view
    as every other title of the page (newpop.plain: markup, folded spaces and private text out). The two
    agree on text that the second leaves alone, so that is what the parity corpus keeps; the difference
    itself is the divergence test's subject.
    """
    if not isinstance(body, dict):
        return body

    def same(text, limit):
        return PAGE.plain(text, limit) == EX.text(text, limit) and PAGE.plain(text, explore.JSON_UNITS) == EX.text(text, explore.JSON_UNITS)

    def fix(text, limit):
        return text if not isinstance(text, str) or same(text, limit) else "Clean text"

    for key in ("known_for", "movies"):
        for movie in explore.objects(body.get(key)):
            if "name" in movie:
                movie["name"] = fix(movie["name"], 200)
            if "overview" in movie:
                movie["overview"] = fix(movie["overview"], explore.JSON_UNITS)
            if isinstance(movie.get("genres"), list):
                movie["genres"] = [fix(g, 24) for g in movie["genres"]]
    return body
