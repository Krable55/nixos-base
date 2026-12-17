"""Generate golden.json.gz: the Python new.v2 oracle (newpop.NewPopular) over fixtures and seeded hostile variants.

Run:  python3 -I -B gen_golden.py [--case N]   (from this directory; never writes bytecode)

A case holds the raw explore/new bodies by path (a missing path is a hole), fetched times and stale paths, and the ops
asked ("new", or "newpage" with a page number). For each op the golden keeps the sha256 of the canonical answer or null,
the loader calls (part names, in order), the answer's encoded size, its row count, its source and NewPopular.kept(). "now"
is the oracle's clock, used for pages that are not kept. The "plain" list holds newpop's text normalizer over hostile text.
"""
import copy
import html
import json
import os
import random
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))  # python -I leaves the script directory out
sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "browse"))
import gen_common as g  # noqa: E402
from gen_common import BASE, NOW, explore, newpop, proxy  # noqa: E402

HERE = os.path.dirname(os.path.abspath(__file__))


def fixture(name):
    with open(os.path.join(HERE, name + ".json")) as handle:
        return json.load(handle)


def path(kind, number):
    return "/api/v1/explore/new?type=%s&page=%d" % (kind, number)


def new_popular(case):
    raw, calls = case["raw"], []

    def browsed(wanted, deadline, load):
        calls.append([name for name, _, _ in wanted])
        out = {}
        for name, upstream, parse in wanted:
            if upstream not in raw:
                continue
            value = parse(copy.deepcopy(raw[upstream]))  # newpop.Pending propagates, as in the cache
            if value is None:
                continue
            out[name] = (case["fetched"].get(upstream, BASE), value, upstream in case["stale"])
        return out

    ex = explore.Explore(browsed, proxy.plain_text, proxy.artwork, 5.0, None, browsed)
    return newpop.NewPopular(ex, lambda: NOW, None), calls


def run(case):
    np, calls = new_popular(case)
    ops = []
    for op in case["ops"]:
        calls.append(None)  # a separator: each op's calls start after it
        try:
            answer = np.new(case["kind"]) if op == 0 else np.newpage(case["kind"], op)
            if answer is None:
                ops.append({"result": None})
            else:
                limit = newpop.FIRST_BYTES if op == 0 else newpop.PAGE_BYTES
                ops.append({"result": g.digest(answer), "size": g.encoded_size(answer), "limit": limit, "rows": len(answer["rows"]),
                            "source": answer["source"], "kept": np.kept(answer)})
        except Exception as error:  # a hostile input the oracle itself cannot answer
            ops.append({"result": "error: %s" % type(error).__name__})
    split, now = [], None
    for entry in calls:
        if entry is None:
            now = []
            split.append(now)
        else:
            now.append(entry)
    for op, calls_of in zip(ops, split):
        op["calls"] = calls_of
    return ops


def make_case(name, kind, ops, raw, rng=None):
    case = {"name": name, "kind": kind, "ops": ops, "raw": raw, "fetched": {}, "stale": [], "now": NOW}
    if rng is not None:
        case["fetched"], case["stale"] = g.fetched_for(rng, list(raw))
    case["want"] = run(case)
    return case


# ---- synthetic bodies ----------------------------------------------------------------------------------------

ROW_IDS = ["np_watching", "np_acclaimed", "np_services", "np_episodes", "np_picks", "np_series", "np_cinema", "np_genre", "np_world",
           "np_top_shows", "np_top_movies", "np_top_shows", "np_x", "np_x", "np_a1", "np_", "NP_x", "np_" + "a" * 40, "np_" + "a" * 41, "xx_row", "np_a\n",
           "np_Up", "np_é", 5, None, ["np_x"], ""]
STREAMING = [None, {"rank": 1, "name": "Netflix"}, {"rank": 3, "name": "Max"}, {"rank": 10, "name": "N" * 40}, {"rank": 11, "name": "Net"},
             {"rank": 0, "name": "Net"}, {"rank": True, "name": "Net"}, {"rank": 2.0, "name": "Net"}, {"rank": "2", "name": "Net"}, {"rank": 2},
             {"rank": 2, "name": ""}, {"rank": 2, "name": "<b>Net</b>"}, {"rank": 2, "name": "&lt;b&gt;Net&lt;/b&gt;"}, {"rank": 2, "name": "www.net.test"},
             {"rank": 5, "name": "Ünï " * 8}, {"rank": 9, "name": "x" * 17 + " " + "y" * 30}, [], "x", {"rank": -1, "name": "Net"}, {"rank": 10 ** 25, "name": "Net"}]


def np_item(rng, number, kind=None):
    out = g.item(rng, number, kind)
    if rng.random() < 0.5:
        out["streaming"] = rng.choice(STREAMING)
    if rng.random() < 0.2:
        out["following"] = rng.choice((True, False, "x"))
    if rng.random() < 0.2:
        out["rank"] = rng.choice((1, 5, 99, 0, "3", None, 2.0))
    return out


def np_row(rng, n, kind):
    ident = rng.choice(ROW_IDS)
    ranked = ident in ("np_top_shows", "np_top_movies")
    row = {"id": ident, "title": rng.choice(("Row %d" % n, g.text(rng), "  ", "", "x" * 70, "A &amp; <b>B</b>")), "items": []}
    if rng.random() < 0.4:
        row["subtitle"] = rng.choice(("sub", g.text(rng), "y" * 90, "", None, 4, "see http://x.test"))
    for i in range(rng.choice((0, 1, 3, 9, 10, 11, 20, 21, 30)) if not ranked else rng.choice((0, 3, 10, 12, 25))):
        want = {"np_top_shows": "show", "np_top_movies": "movie"}.get(ident) if isinstance(ident, str) else None
        if rng.random() < 0.15 and row["items"]:
            row["items"].append(copy.deepcopy(rng.choice(row["items"])))
        else:
            row["items"].append(np_item(rng, 100 * n + i + 1, want if rng.random() < 0.8 else None))
    if rng.random() < 0.05:
        del row["title"]
    return row


def page_body(rng, kind, number):
    body = {"building": rng.choice((False, False, False, False, True, "true", None, 1)), "more": rng.choice((True, False, False, "true", None)),
            "rail": rng.choice((None, [1], {})), "services_set": rng.choice((True, False)), "rows": [np_row(rng, n, kind) for n in range(rng.choice((0, 1, 3, 5, 6, 8)))]}
    if number == 0:
        hero = []
        for i in range(rng.choice((0, 0, 1, 4, 6, 7, 9))):
            if hero and rng.random() < 0.15:
                hero.append(copy.deepcopy(rng.choice(hero)))
            else:
                hero.append(np_item(rng, 5000 + i, rng.choice((None, None, "movie", "show"))))
        body["hero"] = hero
    elif rng.random() < 0.3:
        body["hero"] = [np_item(rng, 5000, None)]
    if rng.random() < 0.04:
        del body["rows"]
    return body


NEW_JUNK = g.JUNK + ROW_IDS + STREAMING + [{"kind": "new_season", "text": "New"}, {"kind": "coming", "text": "Soon"}]


def needed(ops):
    """The pages the ops read: page 0 first, then the page asked for."""
    return sorted({0} | set(ops))


def ops_for(rng):
    return rng.choice(([0], [1], [2], [0, 1], [0, 3], [1, 2, 3], [5], [4, 5], [0, 1, 2, 3, 4, 5]))


def build(seed=20260716):
    rng = random.Random(seed)
    cases = []
    p0, p1 = fixture("page0"), fixture("page1")

    def add(kind, ops, raw, rng_for=None):
        cases.append(make_case("c%d" % len(cases), kind, ops, raw, rng_for))

    for kind in g.KINDS:
        add(kind, [0, 1, 2, 3, 4, 5], {path(kind, 0): p0, path(kind, 1): p1, path(kind, 2): p1, path(kind, 3): p1, path(kind, 4): p1, path(kind, 5): p1})
    for n in range(260):  # mutated fixtures
        kind, ops = rng.choice(g.KINDS), ops_for(rng)
        raw = {path(kind, i): g.mutate(rng, p0 if i == 0 else p1, rng.choice((1, 2, 4, 8)), NEW_JUNK) for i in needed(ops) if rng.random() < 0.9}
        add(kind, ops, raw, rng)
    for n in range(340):  # synthetic
        kind, ops = rng.choice(g.KINDS), ops_for(rng)
        raw = {path(kind, i): page_body(rng, kind, i) for i in needed(ops) if rng.random() < 0.9}
        add(kind, ops, raw, rng)
    for n in range(120):  # pages that are kept, with a hero and rows, so the answers are not all partial
        kind, ops = rng.choice(g.KINDS), ops_for(rng)
        raw = {}
        for i in needed(ops):
            body = page_body(rng, kind, i)
            body["building"] = False
            if i == 0 and not body.get("hero"):
                body["hero"] = [np_item(rng, 5000 + j, rng.choice(("movie", "show"))) for j in range(rng.choice((1, 3, 6)))]
            raw[path(kind, i)] = body
        add(kind, ops, raw, rng)
    for n in range(80):  # holes and unusable pages
        kind, ops = rng.choice(g.KINDS), ops_for(rng)
        raw = {}
        for i in needed(ops):
            r = rng.random()
            if r < 0.5:
                raw[path(kind, i)] = page_body(rng, kind, i)
            elif r < 0.6:
                raw[path(kind, i)] = rng.choice(([], None, "x", {}, {"rows": {}}, {"hero": []}, {"rows": []}))
        add(kind, ops, raw, rng)
    # Hero and row copies of one title that differ: the row's copy comes first, the hero fills what it lacks.
    for variant in range(24):
        kind = g.KINDS[variant % 3]
        rid = "np_picks"
        hero = {"tmdb_id": "77", "kind": "movie", "name": "Hero Name", "year": 2001 if variant & 1 else None, "genres": ["HeroG"] if variant & 2 else [],
                "poster": "https://image.tmdb.org/t/p/w342/hero.jpg" if variant & 4 else None, "overview": "hero overview" if variant & 8 else "",
                "fresh": {"kind": "new_release", "text": "New"}}
        row = {"tmdb_id": "77", "kind": "movie", "name": "Row Name", "overview": "" if variant & 8 else "row overview", "backdrop": "https://image.tmdb.org/t/p/w1280/row.jpg",
               "genres": ["RowG"] if not variant & 2 else [], "card_art": "https://image.tmdb.org/t/p/w780/c.jpg", "art_has_title": bool(variant & 16)}
        body = {"building": False, "more": False, "hero": [hero], "rows": [{"id": rid, "title": "Picks", "items": [row]}]}
        add(kind, [0], {path(kind, 0): body})
    # Pages of six and more usable rows, so the five (first page) and four (later page) row bounds show.
    def usable(n, prefix, kind="movie"):
        return [{"id": "np_%s%d" % (prefix, i), "title": "Row %d" % i, "items": [{"tmdb_id": str(100 * n + i + 1), "kind": kind, "name": "T%d" % (100 * n + i + 1)}]} for i in range(n)]

    for rows in (4, 5, 6, 7, 9):
        for kind in g.KINDS:
            body0 = {"building": False, "more": True, "hero": [{"tmdb_id": "1", "kind": "movie", "name": "H"}], "rows": usable(rows, "a")}
            raw = {path(kind, 0): body0}
            for number in range(1, 6):
                raw[path(kind, number)] = {"building": False, "more": number < 5, "rows": usable(rows, "n%d_" % number)}
            add(kind, [0, 1, 2, 3, 4, 5], raw)
    # Ranked rows: mixed kinds under every home type.
    for kind in g.KINDS:
        mixed = [{"tmdb_id": str(900 + i), "kind": "show" if i % 2 else "movie", "name": "R%d" % i, "rank": 50 - i} for i in range(14)]
        body = {"building": False, "more": False, "hero": [{"tmdb_id": "1", "kind": "movie", "name": "H"}],
                "rows": [{"id": "np_top_shows", "title": "Top shows", "items": mixed}, {"id": "np_top_movies", "title": "Top movies", "items": mixed}, {"id": "np_picks", "title": "P", "items": mixed}]}
        add(kind, [0], {path(kind, 0): body})
    # Size gate: full pages of the largest titles, summaries swept so each trim point is reached.
    def big(number, k, hero=False):
        return {"tmdb_id": str(number), "kind": "movie" if number % 2 else "show", "name": "世" * 200, "overview": ("世" * 400)[:k],
                "genres": ["世" * 24, "界" * 24, "Drama"], "poster": "https://image.tmdb.org/t/p/w342/%s.jpg" % ("p" * 70),
                "backdrop": "https://image.tmdb.org/t/p/w1280/%s.jpg" % ("b" * 70), "card_art": "https://image.tmdb.org/t/p/w780/%s.jpg" % ("c" * 70),
                "card_logo": "https://image.tmdb.org/t/p/w500/%s.png" % ("l" * 70), "art_has_title": True, "trailer_key": "K", "ask": {"state": "asked"},
                "fresh": {"kind": "new_release", "text": "世" * 24}, "streaming": {"rank": 3, "name": "世" * 20}}

    for k in range(240, 340):
        for number in ((0, 1) if k >= 330 else (1 + k % 5,)):  # page 0 stays under its cap; later pages reach theirs
            kind = rng.choice(g.KINDS)
            rows = []
            for r in range(5 if number == 0 else 4):
                ident = ["np_watching", "np_acclaimed", "np_services", "np_episodes", "np_picks"][r]
                rows.append({"id": ident, "title": "世" * 60, "subtitle": "界" * 80, "items": [big(1000 * r + i + 1, min(k, 400)) for i in range(20)]})
            body = {"building": False, "more": True, "rows": rows}
            if number == 0:
                body["hero"] = [big(9000 + i, min(k, 400)) for i in range(6)]
            raw = {path(kind, 0): body if number == 0 else {"building": False, "more": True, "hero": [big(9000, 10)], "rows": []}}
            if number:
                raw[path(kind, number)] = body
            add(kind, [number], raw, rng if k % 4 == 0 else None)
    return cases


# ---- text ------------------------------------------------------------------------------------------------------

def plain_cases(seed=20260717):
    rng = random.Random(seed)
    np = new_popular({"raw": {}, "fetched": {}, "stale": []})[0]
    limits = [1, 2, 3, 5, 8, 24, 60, 80, 200, 320, 1 << 22]
    strings, wide = list(g.HOSTILE_TEXT), set()  # wide: strings checked at every limit
    wide.update(strings)
    for name in sorted(html.entities.html5):
        strings += ["&" + name, "x&" + name + "y"]
    for n in list(range(0, 0x200)) + list(range(0x7f, 0xa1)) + [0xd7ff, 0xd800, 0xdbff, 0xdc00, 0xdfff, 0xe000, 0xfdcf, 0xfdd0, 0xfdef, 0xfdf0, 0xfffd,
                                                               0xfffe, 0xffff, 0x10000, 0x1fffe, 0x1ffff, 0x2fffe, 0x10fffe, 0x10ffff, 0x110000, 0x7fffffff,
                                                               2 ** 64, 2 ** 70]:
        strings += ["&#%d;" % n, "&#%d" % n, "&#x%X;" % n, "&#X%x" % n, "a&#%010d;b" % n]
    spaces = [chr(c) for c in range(0x110000) if chr(c).isspace()]
    strings += ["a%sb" % s for s in spaces] + ["a" + "".join(spaces) + "b", "".join(spaces)]
    controls = [chr(c) for c in list(range(0, 0x20)) + list(range(0x7f, 0xa0))]
    strings += ["a%sb" % c for c in controls]
    fragments = ["<", ">", "<b>", "</b>", "&lt;", "&gt;", "&amp;", "&#60;", "&#x3c;", "&quot;", "<a href=x>", "<!--", "-->", " ", "\t", "\n", " ", " ",
                 "Ünï", "世界", "\U0001F600", "http://", "www.", "@", "key=", "token:", "localhost", ".local", "1.2.3.4", "a.b/", "api/", "hak_", "bearer ",
                 "x" * 40, "z9" + "y" * 40, "&amp;lt;", "&amp;amp;lt;", "&", "&#", "&#x", ";", "word", "Word", "ǅ", "ß", "İ", "K", "ſ", "ı"]
    for _ in range(2500):
        strings.append("".join(rng.choice(fragments) for _ in range(rng.randint(1, 9))))
        wide.add(strings[-1]) if len(strings) % 4 == 0 else None
    out = []
    for s in strings:
        for limit in (limits if s in wide else [1 << 22]):
            out.append([s, limit, np.plain(s, limit)])
    return out


def main():
    if "--case" in sys.argv:
        number = int(sys.argv[sys.argv.index("--case") + 1])
        print(json.dumps(build()[number], indent=1, ensure_ascii=False)[:8000])
        return
    cases = build()
    errors = [(c["name"], op["result"]) for c in cases for op in c["want"] if str(op["result"]).startswith("error")]
    if errors:
        sys.exit("the oracle raised for %s: change the generator" % errors[:10])
    plain = plain_cases()
    g.write_gz(os.path.join(HERE, "golden.json.gz"), {"cases": cases, "plain": plain})
    ops = [op for c in cases for op in c["want"]]
    trimmed = sum(1 for op in ops if op.get("size") is not None and op["rows"] < 5 and op["source"] == "partial")
    over = sum(1 for op in ops if op.get("size") and op["size"] > op["limit"])
    print(len(cases), "cases", len(ops), "ops", sum(op["result"] is None for op in ops), "none", sum(op.get("kept") is False for op in ops), "unkept",
          "kept", sum(op.get("kept") is True for op in ops), "| plain", len(plain), "| size over limit (python's source quirk):", over)


if __name__ == "__main__":
    main()
