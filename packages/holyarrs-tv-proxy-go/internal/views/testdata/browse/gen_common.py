"""Shared pieces of the browse/sections and new.v2 golden generators: the Python oracle, hostile values and mutation.

Never writes bytecode. Run the generators as  python3 -I -B gen_golden.py  from their own directory.
"""
import copy
import gzip
import hashlib
import html
import json
import logging
import os
import random
import sys

sys.dont_write_bytecode = True
HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.abspath(os.path.join(HERE, "..", "..", "..", "..", "..", ".."))
sys.path.insert(0, os.path.join(ROOT, "packages", "holyarrs-tv-proxy"))
import explore  # noqa: E402
import newpop  # noqa: E402
import proxy  # noqa: E402

logging.disable(logging.CRITICAL)
BASE = 1768478400  # 2026-01-15T12:00:00Z
NOW = BASE + 33  # the oracle's clock, for pages that are not kept
KINDS = ("all", "movies", "shows")


def canonical(value):
    return json.dumps(value, sort_keys=True, separators=(",", ":"), ensure_ascii=True)


def digest(value):
    return hashlib.sha256(canonical(value).encode()).hexdigest()


def encoded_size(answer):
    return len(explore.encode(answer))


def write_gz(path, value):
    with gzip.GzipFile(path, "wb", mtime=0) as handle:
        handle.write(json.dumps(value, separators=(",", ":"), ensure_ascii=True).encode())


# ---- hostile values -------------------------------------------------------------------------------

ART = ["https://image.tmdb.org/t/p/w342/p%d.jpg", "https://image.tmdb.org/t/p/w1280/b%d.jpg", "https://image.tmdb.org/t/p/original/o%d.png",
       "/api/v1/artwork/tmdb/w780/c%d.webp", "/api/v1/artwork/cache%d.jpg", "/api/v1/artwork/a.b.c%d.png",
       "https://evil.test/t/p/w342/p%d.jpg", "http://image.tmdb.org/t/p/w342/p%d.jpg", "https://image.tmdb.org/t/p/w999/p%d.jpg",
       "/api/v1/artwork/../x%d.jpg", "https://image.tmdb.org/t/p/w342/p%d.gif", "/api/v1/artwork/tmdb/w92/x%d.jpg?x=1", ""]
WORDS = ["Night", "Garden", "Heist", "Quiet", "Orbit", "Maple", "Tide", "Ember", "Harbor", "Velvet", "Zeal", "Ünï", "Café", "世界",
         "naïve", "Ångström", "Ωmega", "İstanbul", "ǅ", "Straße"]
HOSTILE_TEXT = ["", " ", "   ", "\t\n", "\x00", "a\x00b", "\x1f\x7f", "\u0085x\u0085", "x y", " nb ", "﻿z",
                "<b>bold</b>", "a<b", "a>b", "<<b>>x", "&lt;i&gt;x&lt;/i&gt;", "&amp;lt;b&amp;gt;", "&#60;b&#62;t&#60;/b&#62;", "&amp;amp;amp;amp;", "&nbsp;x&nbsp;",
                "&#x1F600;", "&#0;", "&#x80;&#x9f;", "&#xD800;", "&#1114112;", "&#99999999999999999999;", "&copy 2020", "&notit;", "&ampx", "&AMP;",
                "http://x.test/a", "www.x.test", "a@b.test", "token=abc", "key : v", "secret=", "Bearer abc", "bearer\tx", "api/v1", "host.local", "10.0.0.1",
                "1.2.3.4", "a.b/c", "x.com/y", "hak_abc", "localhost", "localhostx", "a" * 40, "a" * 39 + "1", "a1" + "b" * 40, "-" * 41, "٣" * 41,
                "0123456789" * 5, "a" * 300, "\U0001F600" * 200, "é" * 250, "Ünï co", "ǆ", "x" * 61, "y" * 201, "word " * 100, "　wide　",
                "a b", "a\x1cb", "tab\there", "line\nbreak", "ﬁ ligature", "ß", "İ", "K", "ſ", "ı", "mixed <b>and</b> http://z.test"]
JUNK = [None, True, False, 0, -1, 1, 7, 28, 999999, 1000000, 2020, 1869, 2101, 1.5, 1e5, 2.0, 10 ** 25, -10 ** 25, "", " ", "x", "movie", "show",
        "movies", "shows", "all", "both", [], {}, [1, "a", None], {"a": 1}, "new_season", "top_services", "hidden", "building",
        "streaming-availability", "cozy", "Cozy Night", "a-b_c", "A" * 41] + ART[:6] + HOSTILE_TEXT[:12]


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


def mutate(rng, value, times, junk=None):
    junk = junk or JUNK
    value = copy.deepcopy(value)
    for _ in range(times):
        box, key = walk(rng, value)
        if box is None:
            break
        op = rng.random()
        if op < 0.5:
            box[key] = copy.deepcopy(rng.choice(junk))
        elif op < 0.62:
            if isinstance(box, dict):
                del box[key]
            else:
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


def text(rng):
    r = rng.random()
    if r < 0.55:
        return " ".join(rng.choice(WORDS) for _ in range(rng.randint(1, 6)))
    if r < 0.8:
        return rng.choice(HOSTILE_TEXT)
    return rng.choice(WORDS) + " " + rng.choice(HOSTILE_TEXT)


def art(rng, number):
    """A random artwork address: allowlisted or not."""
    chosen = rng.choice(ART)
    return chosen % number if "%d" in chosen else chosen


def item(rng, number, kind=None, rich=False):
    """A synthetic upstream ItemView."""
    kind = kind or rng.choice(("movie", "show"))
    out = {"tmdb_id": str(number), "kind": kind, "name": text(rng) if rng.random() < 0.7 else "Title %d" % number}
    if rng.random() < 0.6:
        out["overview"] = text(rng) if not rich else " ".join(rng.choice(WORDS) for _ in range(rng.randint(10, 80)))
    if rng.random() < 0.6:
        out["year"] = rng.choice((1869, 1870, 1999, 2020, 2100, 2101, "2020", 2020.0, True, None))
    if rng.random() < 0.6:
        out["genres"] = [text(rng) for _ in range(rng.randint(0, 6))]
    for field in ("poster", "backdrop", "card_art", "card_logo"):
        if rng.random() < 0.5:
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


def fetched_for(rng, paths):
    """fetched times (oldest to newest around BASE) and stale paths."""
    fetched = {p: BASE + rng.choice((0, 0, 0, -1, 1, 59, -3600, 86400, 0.9)) for p in paths if rng.random() < 0.5}
    fetched = {p: int(v) if v == int(v) else v for p, v in fetched.items()}
    stale = [p for p in paths if rng.random() < 0.2]
    return fetched, stale
