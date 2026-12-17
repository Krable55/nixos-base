"""Generate golden.json.gz: the Python browse.v2 and browse-section.v2 oracle over fixtures and seeded hostile variants.

Run:  python3 -I -B gen_golden.py [--case N]   (from this directory; never writes bytecode)

Browse/section cases hold the raw upstream bodies by path (a missing path is a hole), the paths HolyArrs answers
404/400 for (explore.Missing), fetched times and stale paths. For each op the golden keeps the sha256 of the canonical
answer, null if the oracle answers None (503), "missing" for explore.Missing (404), the loader calls (part names, in
order) and the size explore.encode gives. Routes are the exact request targets explore.ROUTES accepts.
"""
import copy
import json
import os
import random
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))  # python -I leaves the script directory out
import gen_common as g  # noqa: E402
from gen_common import BASE, explore, proxy  # noqa: E402

HERE = g.HERE


def fixture(name):
    with open(os.path.join(HERE, name + ".json")) as handle:
        return json.load(handle)


def paths_for(kind):
    return {"cat": lambda c: "/api/v1/explore/browse/category?type=%s&id=%s" % (kind, c),
            "genre": lambda n: "/api/v1/explore/genre?type=%s&genre=%s" % (kind, n),
            "index": "/api/v1/explore/browse?type=" + kind,
            "section": lambda s: "/api/v1/explore/browse/section?type=%s&section=%s" % (kind, s)}


def oracle(case):
    raw, calls = case["raw"], []
    missing = set(case["missing"])

    def browsed(wanted, deadline, load):
        calls.append([name for name, _, _ in wanted])
        out = {}
        for name, path, parse in wanted:
            if path in missing:
                raise explore.Missing
            if path not in raw:
                continue
            value = parse(copy.deepcopy(raw[path]))
            if value is None:
                continue
            out[name] = (case["fetched"].get(path, BASE), value, path in case["stale"])
        return out

    ex = explore.Explore(browsed, proxy.plain_text, proxy.artwork, 5.0, None, browsed)
    try:
        if case["op"] == "cat":
            answer = ex.browse(case["kind"], case["arg"], None)
        elif case["op"] == "genre":
            answer = ex.browse(case["kind"], None, case["arg"])
        else:
            answer = ex.section(case["kind"], case["arg"])
        result = None if answer is None else g.digest(answer)
        size = None if answer is None else g.encoded_size(answer)
        source = None if answer is None else answer["source"]
    except explore.Missing:
        result, size, source = "missing", None, None
    except Exception as error:  # a hostile input the oracle itself cannot answer
        result, size, source = "error: %s" % type(error).__name__, None, None
    return {"result": result, "calls": calls, "size": size, "source": source}


def make_case(name, op, kind, arg, raw, rng=None, missing=(), fetch=True):
    case = {"name": name, "op": op, "kind": kind, "arg": arg, "raw": raw, "missing": list(missing), "fetched": {}, "stale": []}
    if rng is not None and fetch:
        case["fetched"], case["stale"] = g.fetched_for(rng, list(raw))
    case["want"] = oracle(case)
    return case


# ---- synthetic bodies -------------------------------------------------------------------------------------

CATEGORIES = ["cozy", "a", "a-b", "-", "x" * 40, "scary-night", "k-drama", "0", "9-lives"]
NAMES = ["Cozy", "Cozy Night In", "世界", "x" * 61, "x" * 59 + "é", "A <b>b</b>", "With http://x.test", "  Spaced  ", "Ünï", "\U0001F600" * 40, "a" * 58 + "\U0001F600"]


def category_body(rng, kind):
    count = rng.choice((0, 1, 2, 19, 20, 21, 39, 40, 41, 42, 60, 90))
    items, number = [], rng.randint(1, 5000)
    for n in range(count):
        if items and rng.random() < 0.12:
            items.append(copy.deepcopy(rng.choice(items)))
            if rng.random() < 0.5:
                items[-1]["name"] = "dup " + str(n)
            continue
        items.append(g.item(rng, number + n, rng.choice((None, kind[:-1] if kind != "all" else None))))
    body = {"id": "cozy", "type": kind, "name": rng.choice(NAMES), "section": "genres", "items": items}
    if rng.random() < 0.05:
        del body["name"]
    return body


def row_body(rng, n, kind):
    ids = ["r%d" % rng.randint(0, 8), "dup", "np_x", "", "id with space"]
    row = {"id": rng.choice(ids), "type": rng.choice(("row", "row", "taste", "top_services", "hidden", "Bad Type", "x" * 33, "a_b", None, 5)),
           "title": rng.choice(("Row %d" % n, g.text(rng), "  ", "", "x" * 70)), "items": []}
    if rng.random() < 0.4:
        row["subtitle"] = rng.choice(("sub", g.text(rng), "y" * 90, "", None, 4))
    for i in range(rng.choice((0, 1, 3, 7, 20, 20, 25))):
        row["items"].append(g.item(rng, 100 * n + i + 1, rng.choice((None, "movie"))))
    if rng.random() < 0.1:
        row["id"] = rng.choice((5, None, ["x"], {}))
    return row


def genre_body(rng, kind):
    body = {"type": kind, "partial": rng.choice((False, False, True, "true", None)), "genre": {"id": 28, "name": rng.choice(NAMES), "x": 1},
            "hero": [], "rows": [row_body(rng, n, kind) for n in range(rng.choice((0, 1, 3, 6, 7, 9, 12)))]}
    if rng.random() < 0.05:
        del body["genre"]
    return body


def tile_body(rng, kind, count=None, named=None):
    tiles = []
    for n in range(count if count is not None else rng.choice((0, 1, 4, 12, 70))):
        tile = {"kind": rng.choice(("movie", "show", "movie", "show", None, 5)), "name": named or rng.choice(("Action", "Drama", "Action", g.text(rng), "  ", "")),
                "backdrop": g.art(rng, n)}
        r = rng.random()
        if r < 0.45:
            tile["genre"] = rng.choice((28, 35, 999999, 1000000, 0, -5, True, "28", 2.0, 18))
        elif r < 0.7:
            tile["category"] = rng.choice(("cozy", "Cozy", "a-b", "x" * 41, "", None, "a_b", 5))
        elif r < 0.8:
            tile["mood"] = rng.choice(("cozy", "", None, 3))
            tile["genre"] = 28
        if rng.random() < 0.25:
            tile["both"] = rng.choice((True, False, "yes"))
        if rng.random() < 0.1:
            del tile["backdrop"]
        tiles.append(tile)
    return tiles


def index_body(rng, kind):
    sections = [{"id": rng.choice(list(explore.KICKERS) + ["nope", 5, None]), "title": rng.choice(("Genres", "Moods", g.text(rng), "S" * 40, "", "  "))}
                for _ in range(rng.choice((0, 3, 7, 10)))]
    body = {"type": kind, "sections": sections, "tiles": tile_body(rng, kind), "partial": rng.choice((False, False, True, "true"))}
    if rng.random() < 0.05:
        del body["tiles"]
    return body


def section_body(rng, kind, name):
    body = {"type": kind, "section": name, "tiles": tile_body(rng, kind), "building": rng.choice((False, False, False, True, "true", None))}
    if rng.random() < 0.05:
        del body["tiles"]
    return body


# ---- cases ---------------------------------------------------------------------------------------------------

SECTIONS = list(explore.KICKERS)


def build(seed=20260715):
    rng = random.Random(seed)
    cases = []
    fx = {n: fixture(n) for n in ("category", "genre", "index", "section")}

    def add(*args, **kwargs):
        cases.append(make_case("c%d" % len(cases), *args, **kwargs))

    # Fixtures as served.
    for kind in g.KINDS:
        p = paths_for(kind)
        add("cat", kind, "cozy", {p["cat"]("cozy"): fx["category"]})
        add("genre", kind, "28", {p["genre"]("28"): fx["genre"]})
        for section in SECTIONS:
            add("section", kind, section, {p["index"]: fx["index"], p["section"](section): fx["section"]})
    # Mutated fixtures.
    for n in range(220):
        kind = rng.choice(g.KINDS)
        p = paths_for(kind)
        which = rng.choice(("cat", "genre", "section", "section"))
        times = rng.choice((1, 2, 4, 8))
        if which == "cat":
            add("cat", kind, "cozy", {p["cat"]("cozy"): g.mutate(rng, fx["category"], times)}, rng)
        elif which == "genre":
            add("genre", kind, "28", {p["genre"]("28"): g.mutate(rng, fx["genre"], times)}, rng)
        else:
            section = rng.choice(SECTIONS)
            add("section", kind, section, {p["index"]: g.mutate(rng, fx["index"], times), p["section"](section): g.mutate(rng, fx["section"], times)}, rng)
    # Synthetic bodies.
    for n in range(260):
        kind = rng.choice(g.KINDS)
        p = paths_for(kind)
        which = rng.choice(("cat", "genre", "section", "section"))
        arg = rng.choice(CATEGORIES)
        if which == "cat":
            add("cat", kind, arg, {p["cat"](arg): category_body(rng, kind)}, rng)
        elif which == "genre":
            genre = rng.choice(("28", "1", "999999", "12345"))
            add("genre", kind, genre, {p["genre"](genre): genre_body(rng, kind)}, rng)
        else:
            section = rng.choice(SECTIONS)
            raw = {p["index"]: index_body(rng, kind), p["section"](section): section_body(rng, kind, section)}
            add("section", kind, section, raw, rng)
    # Holes, 404s and unusable parts.
    for n in range(160):
        kind = rng.choice(g.KINDS)
        p = paths_for(kind)
        which = rng.choice(("cat", "genre", "section", "section", "section"))
        if which == "cat":
            raw, path, arg = {}, p["cat"]("cozy"), "cozy"
            if rng.random() < 0.6:
                raw[path] = category_body(rng, kind)
            add("cat", kind, arg, raw, rng, missing=[path] if rng.random() < 0.5 else [])
        elif which == "genre":
            raw, path, arg = {}, p["genre"]("28"), "28"
            if rng.random() < 0.6:
                raw[path] = genre_body(rng, kind)
            add("genre", kind, arg, raw, rng, missing=[path] if rng.random() < 0.5 else [])
        else:
            section = rng.choice(SECTIONS)
            raw = {}
            if rng.random() < 0.7:
                raw[p["index"]] = index_body(rng, kind)
            if rng.random() < 0.7:
                raw[p["section"](section)] = section_body(rng, kind, section)
            missing = [path for path in (p["index"], p["section"](section)) if rng.random() < 0.25]
            add("section", kind, section, raw, rng, missing=missing)
    # Numbering and the 60-tile cap: many tiles with the same names, in both parts.
    for n in range(40):
        kind = rng.choice(g.KINDS)
        p = paths_for(kind)
        section = rng.choice(SECTIONS)
        shared = rng.choice((None, "Same"))
        raw = {p["index"]: dict(index_body(rng, kind), tiles=tile_body(rng, kind, rng.choice((0, 5, 30, 59, 60, 61)), shared), partial=False),
               p["section"](section): dict(section_body(rng, kind, section), tiles=tile_body(rng, kind, rng.choice((0, 5, 30, 59, 60, 61, 90)), shared), building=False)}
        add("section", kind, section, raw, rng)
    # The 60-tile cap with only usable tiles (the random ones are mostly refused), in both parts.
    def valid(kind, count, start):
        one = {"movies": "movie", "shows": "show"}.get(kind, "movie")
        return [{"kind": one, "genre": 1 + (start + i) % 900, "name": "Tile %d" % (start + i), "backdrop": "https://image.tmdb.org/t/p/w1280/t%d.jpg" % (start + i)}
                for i in range(count)]

    for fast_count, section_count in ((0, 59), (0, 60), (0, 61), (59, 1), (59, 2), (30, 30), (30, 31), (40, 40), (60, 5), (61, 0), (70, 70)):
        for kind in g.KINDS:
            p = paths_for(kind)
            for section in ("genres", "moods"):
                raw = {p["index"]: {"sections": [{"id": "genres", "title": "Genres"}], "tiles": valid(kind, fast_count, 0), "partial": False},
                       p["section"](section): {"tiles": valid(kind, section_count, 500), "building": False}}
                add("section", kind, section, raw)
    # Size gate: a genre of six full rows, with summaries swept across the cap so each trim point is reached.
    for k in range(40, 321):
        kind = rng.choice(g.KINDS)
        p = paths_for(kind)
        rows = []
        for r in range(6):
            items = []
            for i in range(20):
                it = {"tmdb_id": str(1000 * r + i + 1), "kind": "movie", "name": "世" * 100 + " %d" % (r * 20 + i), "overview": ("世界 " * 200)[:k],
                      "genres": ["Ünï" * 8, "世" * 24, "Drama"], "poster": "https://image.tmdb.org/t/p/w342/%s.jpg" % ("p" * 70),
                      "backdrop": "https://image.tmdb.org/t/p/w1280/%s.jpg" % ("b" * 70), "card_art": "https://image.tmdb.org/t/p/w780/%s.jpg" % ("c" * 70),
                      "card_logo": "https://image.tmdb.org/t/p/w500/%s.png" % ("l" * 70), "art_has_title": True, "trailer_key": "K", "ask": {"state": "asked"}}
                items.append(it)
            rows.append({"id": "r%d" % r, "type": "row", "title": "Row %d" % r, "subtitle": "s", "items": items})
        raw = {p["genre"]("28"): {"genre": {"name": "Big"}, "partial": k % 7 == 0, "rows": rows}}
        add("genre", kind, "28", raw, rng if k % 3 == 0 else None)
    # A category's two rows with very long fields (it can reach the cap only with huge fields: sweep names).
    for k in range(0, 41):
        kind = rng.choice(g.KINDS)
        p = paths_for(kind)
        items = [g.item(rng, i + 1, "movie", True) for i in range(rng.choice((20, 40, 41)))]
        for it in items:
            it["name"] = "世" * (200 - k)
        add("cat", kind, "cozy", {p["cat"]("cozy"): {"name": "世" * 60, "items": items}}, rng)
    return cases


# ---- routes: the exact targets the Python proxy accepts ---------------------------------------------------------

ROUTE_TYPES = ["all", "movies", "shows", "", "x", "ALL", "all ", "movie", "all\n", "al l", "movies\x00", "٣", "all%20", "shows&"]
ROUTE_CATS = ["cozy", "a", "-", "x" * 40, "x" * 41, "Cozy", "co_zy", "co zy", "a/b", "a&b=1", "cozy\n", "٣", "é", "a.b", "", "%41", "a-b-c-d", "0", "9" * 40]
ROUTE_GENRES = ["1", "28", "999999", "1000000", "0", "028", "+5", "-1", "2a", "28\n", "٣", "", "1" * 6, "1" * 7, "9" * 40, "1.0", " 5"]
ROUTE_SECTIONS = SECTIONS + ["", "Genres", "genres\n", "worlds ", "all", "collection", "%67enres", "genres&x", "genre", "sections", "ERAS", "٣"]


def routes():
    out = []
    for kind in ROUTE_TYPES:
        for cat in ROUTE_CATS:
            path = "/tv/v2/browse?type=%s&cat=%s" % (kind, cat)
            out.append({"op": "browse", "kind": kind, "cat": cat, "genre": "", "ok": explore.target(path) is not None})
        for genre in ROUTE_GENRES:
            path = "/tv/v2/browse?type=%s&genre=%s" % (kind, genre)
            out.append({"op": "browse", "kind": kind, "cat": "", "genre": genre, "ok": explore.target(path) is not None})
        for section in ROUTE_SECTIONS:
            path = "/tv/v2/browse/section?type=%s&section=%s" % (kind, section)
            out.append({"op": "section", "kind": kind, "section": section, "ok": explore.target(path) is not None})
    return out


def main():
    if "--case" in sys.argv:
        number = int(sys.argv[sys.argv.index("--case") + 1])
        case = build()[number]
        print(json.dumps(case, indent=1, ensure_ascii=False)[:6000])
        return
    cases = build()
    errors = [c["name"] for c in cases if str(c["want"]["result"]).startswith("error")]
    if errors:
        sys.exit("the oracle raised for %s: change the generator" % errors[:10])
    out = {"cases": cases, "routes": routes()}
    g.write_gz(os.path.join(HERE, "golden.json.gz"), out)
    counts = {}
    for c in cases:
        key = "%s:%s" % (c["op"], "none" if c["want"]["result"] is None else "missing" if c["want"]["result"] == "missing" else "ok")
        counts[key] = counts.get(key, 0) + 1
    print(len(cases), "cases", counts, len(out["routes"]), "routes", sum(r["ok"] for r in out["routes"]), "accepted")


if __name__ == "__main__":
    main()
