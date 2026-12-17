"""Generate golden.json.gz: the Python search.v2 oracle (search.Search) over hand-made and seeded hostile cases.

Run:  python3 -I -B gen_golden.py [--case N]   (from this directory; never writes bytecode, never edits search.py)

The oracle is the UNCHANGED packages/holyarrs-tv-proxy/search.py and explore.py, with a fake catalog in place of the
cache: it hands each wanted part's parse the decoded upstream body of its path (a missing path is a hole), a fetched
time and a stale flag. A case is one request (kind all/movies/shows/people, raw q, or raw null for the Library shelf).
The golden keeps, for each case, the sha256 of the canonical answer (or "rejected:<status>"), its encoded size, row
count, source and the loader calls (upstream paths, in order, since part names carry a per-start key). "limit" patches
search.BYTES for one case, so trimming is covered at sizes the real cap cannot reach with a small body.
Also: "terms" (search.decode_term over raw q), "pub" (Explore.public over hostile text), "top" (search.top_matches).
"""
import copy
import gzip
import hashlib
import json
import logging
import os
import random
import sys
import time
from urllib.parse import quote

sys.dont_write_bytecode = True
HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.abspath(os.path.join(HERE, "..", "..", "..", "..", "..", ".."))
sys.path.insert(0, os.path.join(ROOT, "packages", "holyarrs-tv-proxy"))  # python -I leaves the script directory out
import explore  # noqa: E402
import proxy  # noqa: E402
import search  # noqa: E402

logging.disable(logging.CRITICAL)
BASE = 1768478400  # 2026-01-15T12:00:00Z
EX = explore.Explore(None, proxy.plain_text, proxy.artwork)


def canonical(value):
    return json.dumps(value, sort_keys=True, separators=(",", ":"), ensure_ascii=True)


def digest(value):
    return hashlib.sha256(canonical(value).encode()).hexdigest()


# ---- the oracle -------------------------------------------------------------------------------------------

class FakeCatalog:
    def __init__(self, case, calls):
        self.case, self.calls = case, calls

    def cached(self, wanted, deadline=None):
        self.calls.append([fn.args[-2] for _, fn in wanted])
        out = {}
        for name, fn in wanted:
            _, path, parse = fn.args[-3:]  # Search.read wraps (name, path, parse) in a partial (the shelf's after its catalog)
            if path not in self.case["raw"]:
                continue
            value = parse(copy.deepcopy(self.case["raw"][path]))
            if value is None:
                continue
            out[name] = (self.case["fetched"].get(path, BASE), value, path in self.case["stale"])
        return out


def run(case):
    calls = []
    catalog = FakeCatalog(case, calls)
    oracle = search.Search(catalog, catalog, EX, time.monotonic, RuntimeError)
    saved = search.BYTES
    search.BYTES = case["limit"] if case.get("limit") else saved
    try:
        answer = oracle.answer(case["kind"], case["q"])
        out = {"result": digest(answer), "size": len(explore.encode(answer)), "rows": len(answer["rows"]),
               "source": answer["source"], "limit": search.BYTES}
    except search.Rejected as error:
        out = {"result": "rejected:%d" % error.status}
    except Exception as error:  # a hostile input the oracle itself cannot answer
        out = {"result": "error: %s" % type(error).__name__}
    finally:
        search.BYTES = saved
    out["calls"] = calls
    return out


# ---- hostile values (as the other generators use) ---------------------------------------------------------

ART = ["https://image.tmdb.org/t/p/w342/p%d.jpg", "https://image.tmdb.org/t/p/w1280/b%d.jpg", "https://image.tmdb.org/t/p/original/o%d.png",
       "/api/v1/artwork/tmdb/w780/c%d.webp", "/api/v1/artwork/cache%d.jpg", "/api/v1/artwork/a.b.c%d.png",
       "https://evil.test/t/p/w342/p%d.jpg", "http://image.tmdb.org/t/p/w342/p%d.jpg", "https://image.tmdb.org/t/p/w999/p%d.jpg",
       "/api/v1/artwork/../x%d.jpg", "https://image.tmdb.org/t/p/w342/p%d.gif", "/api/v1/artwork/tmdb/w92/x%d.jpg?x=1", ""]
WORDS = ["Night", "Garden", "Heist", "Quiet", "Orbit", "Maple", "Tide", "Ember", "Harbor", "Velvet", "Zeal", "Ünï", "Café", "世界",
         "naïve", "Ångström", "Ωmega", "İstanbul", "ǅ", "Straße", "Dune", "dune", "DUNE", "Hanks", "Tom"]
HOSTILE = ["", " ", "   ", "\t\n", "\x00", "a\x00b", "\x1f\x7f", "\u0085x\u0085", "x y", " nb ", "﻿z",
           "<b>bold</b>", "a<b", "&lt;i&gt;x&lt;/i&gt;", "&amp;lt;b&amp;gt;", "&#60;b&#62;t", "&nbsp;x&nbsp;", "&#x1F600;", "&#0;",
           "http://x.test/a", "www.x.test", "a@b.test", "token=abc", "key : v", "secret=", "Bearer abc", "bearer\tx", "api/v1", "host.local",
           "10.0.0.1", "1.2.3.4", "a.b/c", "x.com/y", "hak_abc", "localhost", "localhostx", "a" * 40, "a" * 39 + "1", "a1" + "b" * 40,
           "-" * 41, "٣" * 41, "0123456789" * 5, "a" * 300, "\U0001F600" * 200, "é" * 250, "Ünï co", "ǆ", "x" * 61, "y" * 201,
           "word " * 100, "　wide　", "a b", "a\x1cb", "tab\there", "line\nbreak", "ﬁ ligature", "ß", "İ", "K", "ſ", "ı",
           "mixed <b>and</b> http://z.test", "z" * 59, "z" * 60, "z" * 61, "q" * 23, "q" * 24, "q" * 25, "😀" * 29 + "x", "😀" * 30, "😀" * 31,
           "ab ab ab ab ab ab ab ab ab ab ab ab ab ab ab ab ab ab ab ab ab ab ab ab ab ab ab ab ab ab", "Σ", "ΑΣ", "ΑΣ Β", "tmdb:603",
           "a&b=c/d", "100%", "50% off", "a+b", "q?x#y", "ünḯ"]
JUNK = [None, True, False, 0, -1, 1, 7, 603, 2020, 1869, 2101, 1.5, 2.0, 10 ** 25, -10 ** 25, "", " ", "x", "movie", "show", [], {}, [1, "a", None],
        {"a": 1}, "603", "0", "05", "9" * 19, "٣"] + HOSTILE[:10]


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
            box[key] = box[key] + rng.choice(HOSTILE)
        else:
            box[key] = rng.choice(HOSTILE)
    return value


def txt(rng):
    r = rng.random()
    if r < 0.55:
        return " ".join(rng.choice(WORDS) for _ in range(rng.randint(1, 6)))
    if r < 0.8:
        return rng.choice(HOSTILE)
    return rng.choice(WORDS) + " " + rng.choice(HOSTILE)


def art(rng, number):
    chosen = rng.choice(ART)
    return chosen % number if "%d" in chosen else chosen


LEAKS = {"api_key": "hak_topsecret", "url": "http://10.0.0.5:8989/x", "path": "/data/media/x", "biography": "Born at http://x.test",
         "trailer_key": "YTKEY", "card_art": "https://image.tmdb.org/t/p/w780/c.jpg", "fresh": {"kind": "new_season", "text": "New"},
         "streaming": {"rank": 1, "name": "Net"}, "kind": "show", "tmdb_id": "999", "imdb_id": "nm0000158", "popularity": 9.5}


def lookup_item(rng, n):
    out = {"name": txt(rng) if rng.random() < 0.7 else "Title %d" % n}
    r = rng.random()
    if r < 0.7:
        out["ids"] = {"tmdb": n, "imdb": "tt%d" % n}
    elif r < 0.8:
        out["ids"] = {"tmdb": str(n)}
    elif r < 0.9:
        out["ids"] = {"tmdb": rng.choice(JUNK)}
    elif r < 0.95:
        out["ids"] = rng.choice(JUNK)
    if rng.random() < 0.6:
        out["overview"] = txt(rng) if rng.random() < 0.6 else " ".join(rng.choice(WORDS) for _ in range(rng.randint(10, 90)))
    if rng.random() < 0.6:
        out["year"] = rng.choice((1869, 1870, 1999, 2020, 2100, 2101, "2020", 2020.0, True, None))
    if rng.random() < 0.6:
        out["genres"] = [txt(rng) for _ in range(rng.randint(0, 6))]
    for field in ("poster", "backdrop"):
        if rng.random() < 0.5:
            out[field] = art(rng, n)
    if rng.random() < 0.3:
        out["title_id"] = rng.choice((7, 0, -3, True, False, "abc", "", 3.0, None, 10 ** 22))
    if rng.random() < 0.15:
        out["hidden"] = rng.choice((True, False, "true", 1, None))
    if rng.random() < 0.2:
        out["owned_on"] = rng.choice(([], ["plex"], "plex", [None], {}))
    if rng.random() < 0.3:
        out["ask"] = rng.choice((None, {"state": "asked"}, {"state": "approved"}, {"state": "turned_down"}, {"state": "available"}, {"state": "x"}, {"state": 3}, "asked"))
    for _ in range(rng.randint(0, 3)):
        key = rng.choice(sorted(LEAKS))
        out[key] = LEAKS[key]
    return out


NOTES = ["1 title", "3 titles", "12 titles", "999999 titles", "0 titles", "07 titles", "1234567 titles", " 3 titles", "3 Titles", "3 titles http://x.test", "", None, 5, "3 titles\n"]


def person_item(rng, n):
    out = {"id": rng.choice([str(n)] * 8 + [n, "0", "05", None, "x" * 20, "9" * 19, " 5", "٣"]), "name": txt(rng) if rng.random() < 0.7 else "Person %d" % n}
    if rng.random() < 0.6:
        out["department"] = rng.choice(("Acting", "Directing", txt(rng), "Visual Effects Supervisor Extra", "", None, 5))
    if rng.random() < 0.6:
        out["profile"] = art(rng, n)
    if rng.random() < 0.5:
        out["note"] = rng.choice(NOTES)
    for _ in range(rng.randint(0, 3)):
        key = rng.choice(sorted(LEAKS))
        out[key] = LEAKS[key]
    return out


def body(rng, group, count, first=1, hostile=0.3):
    items = [lookup_item(rng, first + i) for i in range(count)]
    if rng.random() < 0.25 and items:  # duplicates, first copy wins
        items.insert(rng.randrange(len(items)), copy.deepcopy(rng.choice(items)))
    value = {group: items}
    return mutate(rng, value, rng.randint(1, 4)) if rng.random() < hostile else value


def people_body(rng, count, hostile=0.3):
    items = [person_item(rng, i + 1) for i in range(count)]
    if rng.random() < 0.25 and items:
        items.insert(rng.randrange(len(items)), copy.deepcopy(rng.choice(items)))
    value = {"people": items}
    return mutate(rng, value, rng.randint(1, 4)) if rng.random() < hostile else value


# ---- cases ------------------------------------------------------------------------------------------------

SAFE = "_.-~!*'()"


def encode_term(term):
    return quote(term, safe=SAFE)


def paths(kind, q):
    """The upstream paths of a request (none if the term is refused)."""
    if kind == "people" and q is None:
        return {"people": "/api/v1/people/shelves/library"}
    try:
        term = search.decode_term(q)
    except search.Rejected:
        return {}
    if kind == "people":
        return {"people": "/api/v1/people/search?q=" + quote(term, safe="")}
    return {g: search.GROUPS[g][0] + quote(term, safe="") for g in search.SCOPES[kind]}


def make(name, kind, q, raw_by_group, fetched=None, stale=(), limit=None):
    """raw_by_group: group ("movie", "show", "people") -> body (a hole if absent)."""
    where = paths(kind, q)
    raw = {where[g]: b for g, b in raw_by_group.items() if g in where}
    case = {"name": name, "kind": kind, "q": q, "raw": raw, "fetched": {}, "stale": [], "limit": limit}
    for g, when in (fetched or {}).items():
        if g in where:
            case["fetched"][where[g]] = when
    case["stale"] = [where[g] for g in stale if g in where]
    case["want"] = run(case)
    case["pub"] = []
    if kind == "people":
        body_of = raw_by_group.get("people")
        listed = body_of.get("people") if isinstance(body_of, dict) else None
        for item in listed if isinstance(listed, list) else []:
            if isinstance(item, dict):
                for field, cap in (("name", search.PERSON_NAME_CAP), ("department", search.DEPARTMENT_CAP)):
                    if isinstance(item.get(field), str):
                        case["pub"].append([item[field], cap, EX.public(item[field], cap)])
    return case


def rand_q(rng):
    r = rng.random()
    if r < 0.4:
        term = rng.choice(["dune", "Dune", "Dune Part Two", "tmdb:603", "アニメ", "ab", "a" * 64, "😀" * 32, "tom hanks"])
    elif r < 0.9:
        term = " ".join(rng.choice(WORDS + HOSTILE[2:30]) for _ in range(rng.randint(1, 4)))
    else:
        term = rng.choice(["", "a", "  ", "x" * 65, "\x00\x00", "​​", "😀" * 33, "a​b", "ée", "A  B"])
    return encode_term(term)


def rich_titles(rng, group, n, first, long_text=False):
    out = []
    for i in range(n):
        item = {"name": "%s %d %s" % (group, i, "w" * rng.randint(0, 150) if long_text else ""),
                "overview": " ".join(rng.choice(WORDS) for _ in range(rng.randint(40, 90))) if long_text else "About %d." % i,
                "year": 2000 + i % 25, "genres": ["Drama", "Epic", "Quiet"], "poster": ART[0] % (first + i), "backdrop": ART[1] % (first + i),
                "ids": {"tmdb": first + i}}
        out.append(item)
    return {"movies" if group == "movie" else "shows": out}


def build(seed=20260723):
    rng = random.Random(seed)
    cases = []

    def add(*args, **kw):
        cases.append(make("case %d" % len(cases), *args, **kw))

    # Hand-made scenarios.
    q = "dune"
    movies = {"movies": [{"name": "Dune", "ids": {"tmdb": 1}}, {"name": "Dune Part Two", "ids": {"tmdb": 2}}, {"name": "dune", "ids": {"tmdb": 3}}]}
    shows = {"shows": [{"name": "Dune: Prophecy", "ids": {"tmdb": 5}}, {"name": "DUNE", "ids": {"tmdb": 6}}]}
    for kind in ("all", "movies", "shows"):
        add(kind, q, {"movie": movies, "show": shows})
        add(kind, q, {"movie": movies})
        add(kind, q, {"show": shows})
        add(kind, q, {})
        add(kind, q, {"movie": {"movies": []}, "show": {"shows": None}})
        add(kind, q, {"movie": movies, "show": shows}, stale=["movie"], fetched={"show": BASE - 3600})
        add(kind, q, {"movie": movies}, stale=["movie"])
        add(kind, q, {"movie": {"movies": "x"}, "show": {"shows": {}}})
        add(kind, q, {"movie": movies, "show": shows}, fetched={"movie": BASE + 0.9, "show": BASE - 1})
    people = {"people": [{"id": "1", "name": "Tom Hanks", "department": "Acting", "profile": ART[0] % 1, "note": "3 titles"}, {"id": "2", "name": "Rita Wilson"}]}
    add("people", q, {"people": people})
    add("people", q, {"people": people}, stale=["people"], fetched={"people": BASE - 99})
    add("people", q, {})
    add("people", None, {"people": people})
    add("people", None, {})
    add("people", None, {"people": {"people": []}})
    add("people", q, {"people": {"people": None}})
    for bad in ("%C3%28", "a", "%20%20", "a" * 65, "%00%00", "%F0%9F%98%80" * 33, "%E2%80%8B%E2%80%8B"):
        for kind in ("all", "movies", "shows", "people"):
            add(kind, bad, {})
    # Caps: 20/21 titles per group, 96/97 people, name and department edges.
    for n in (19, 20, 21, 25, 40):
        add("all", q, {"movie": rich_titles(rng, "movie", n, 1), "show": rich_titles(rng, "show", n, 500)})
    for n in (95, 96, 97, 150):
        add("people", q, {"people": {"people": [{"id": str(i + 1), "name": "P%d" % i} for i in range(n)]}})
    dupes = {"movies": [{"name": "A", "ids": {"tmdb": 1}}] * 3 + [{"name": "B", "ids": {"tmdb": 2}}]}
    add("movies", q, {"movie": dupes})
    # Limit boundaries: S - 1, S, S + 1 and a spread, over a body that is large enough to trim.
    for long_text in (False, True):
        bodies = {"movie": rich_titles(rng, "movie", 20, 1, long_text), "show": rich_titles(rng, "show", 20, 500, long_text)}
        whole = make("probe", "all", q, bodies, limit=1 << 30)["want"]["size"]
        for limit in (whole - 1, whole, whole + 1, whole * 9 // 10, whole // 2, whole // 3, whole // 5, 3000, 1000, 10):
            add("all", q, bodies, limit=limit)
            add("all", q, bodies, limit=limit, stale=["show"])
            add("all", q, {"movie": bodies["movie"]}, limit=limit)
        add("movies", q, bodies, limit=whole // 2)
        add("shows", q, bodies, limit=whole // 4)
    # Seeded random cases.
    for _ in range(1300):
        kind = rng.choice(("all", "all", "movies", "shows", "people", "people-lib"))
        raw_q = rand_q(rng) if kind != "people-lib" else None
        kind = "people" if kind == "people-lib" else kind
        have, when, stale = {}, {}, []
        groups = ("people",) if kind == "people" else {"all": ("movie", "show"), "movies": ("movie",), "shows": ("show",)}[kind]
        for g in groups:
            if rng.random() < 0.85:
                count = rng.choice((0, 1, 2, 5, 12, 20, 21, 30))
                if g == "people":
                    have[g] = people_body(rng, rng.choice((0, 1, 3, 20, 96, 97, 120)))
                else:
                    have[g] = body(rng, "movies" if g == "movie" else "shows", count, first=(1 if g == "movie" else 300))
                if rng.random() < 0.5:
                    when[g] = BASE + rng.choice((0, 0, -1, 1, 59, -3600, 86400, 0.9))
                if rng.random() < 0.25:
                    stale.append(g)
        limit = rng.choice((None, None, None, 2000, 5000, 9000)) if kind != "people" else None
        add(kind, raw_q, have, fetched=when, stale=stale, limit=limit)
    return cases


def terms_and_pub(seed=20260724):
    rng = random.Random(seed)
    terms = []
    raws = ["", "a", "ab", "%41%42", "%C3%28", "%ED%A0%80", "%ED%A0%80%ED%B0%80", "%F0%9F%98%80", "%00", "%0A%0A", "a%20b", "%20", "%E2%80%8B%E2%80%8B", "%C2%A0%C2%A0",
            "e%CC%81e", "%E3%82%A2", "%FF", "%C0%AF", "%F4%90%80%80", "%e3%82%a2%e3%83%8b", "a" * 64, "a" * 65, "%F0%9F%98%80" * 32, "%F0%9F%98%80" * 33,
            "%E2%80%A8%E2%80%A8", "a%E2%80%A8b", "%C2%85%C2%85", "a%1Cb", "%1F%1F"]
    for _ in range(4000):
        r = rng.random()
        if r < 0.5:
            term = " ".join(rng.choice(WORDS + HOSTILE) for _ in range(rng.randint(1, 4)))
        else:
            term = "".join(chr(rng.choice((rng.randint(0, 0x7f), rng.randint(0x80, 0x7ff), rng.randint(0x800, 0xd7ff), rng.randint(0xe000, 0xffff), rng.randint(0x10000, 0x10ffff))))
                           for _ in range(rng.randint(1, 8)))
        raws.append(encode_term(term))
        raws.append(quote(term, safe=""))
    for raw in raws:
        try:
            terms.append([raw, search.decode_term(raw)])
        except search.Rejected as error:
            terms.append([raw, "rejected:%d" % error.status])
    pub = []
    pool = WORDS + HOSTILE
    for _ in range(4000):
        s = rng.choice(pool) if rng.random() < 0.6 else txt(rng)
        for cap in (search.PERSON_NAME_CAP, search.DEPARTMENT_CAP):
            pub.append([s, cap, EX.public(s, cap)])
    return terms, pub


def top_cases(seed=20260725):
    rng = random.Random(seed)
    cases = []
    names = ["Dune", "dune", " Dune ", "DUNE", "Straße", "STRASSE", "strasse", "İstanbul", "i̇stanbul", "Σ", "ς", "σ", "ΑΣ", "ας", "ǅ", "ǆ", "x", "X", "A B", "a  b", "K", "k", "ß", "ſ", "ı", "I", "　dune　", "dune\x1c"]
    for _ in range(1500):
        term = rng.choice(names + ["zzz", "Dune Part Two"])
        movies, shows = [], []
        for i in range(rng.choice((0, 1, 2, 3, 5, 8, 20))):
            movies.append(["movie:%d" % (i + 1), rng.choice(names + ["M%d" % i])])
        for i in range(rng.choice((0, 1, 2, 3, 5, 8, 20))):
            shows.append(["show:%d" % (i + 1), rng.choice(names + ["S%d" % i])])
        entry = lambda e: (e[0], {"title": e[1]}, {})  # noqa: E731
        want = [e[0] for e in search.top_matches(term, [entry(e) for e in movies], [entry(e) for e in shows])]
        cases.append({"term": term, "movies": movies, "shows": shows, "want": want})
    return cases


def write_gz(path, value):
    with gzip.GzipFile(path, "wb", mtime=0) as handle:
        handle.write(json.dumps(value, separators=(",", ":"), ensure_ascii=True).encode())


def main():
    if "--case" in sys.argv:
        number = int(sys.argv[sys.argv.index("--case") + 1])
        case = build()[number]
        print(json.dumps(case, indent=1, ensure_ascii=False))
        return
    cases = build()
    terms, pub = terms_and_pub()
    tops = top_cases()
    write_gz(os.path.join(HERE, "golden.json.gz"), {"cases": cases, "terms": terms, "pub": pub, "top": tops})
    kinds = {}
    for c in cases:
        kinds[c["want"]["result"][:8] if not c["want"]["result"].startswith("rejected") and not c["want"]["result"].startswith("error") else c["want"]["result"]] = 1
    print("cases:", len(cases), "terms:", len(terms), "pub:", len(pub), "top:", len(tops))
    print("rejected:", sum(c["want"]["result"].startswith("rejected") for c in cases), "errors:", sum(c["want"]["result"].startswith("error") for c in cases),
          "trimmed:", sum(1 for c in cases if c["want"].get("source") == "partial" and c.get("limit")))


if __name__ == "__main__":
    main()
