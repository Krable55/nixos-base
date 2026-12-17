"""Generate golden.json.gz: the Python home.v2 oracle over copied fixtures and seeded hostile variants.

Run:  python3 -I -B gen_golden.py [--case N]   (from this directory; never writes bytecode)

Each case holds the raw upstream bodies by path (a missing path is a hole), fetched times, stale paths and
the ops asked. For each op the golden keeps the sha256 of the canonical answer (sorted keys, ASCII escapes)
or null, and the loader calls (part names, in order) that the Python proxy made.
"""
import copy
import logging
import gzip
import hashlib
import json
import os
import random
import sys

sys.dont_write_bytecode = True
HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.abspath(os.path.join(HERE, "..", "..", "..", "..", "..", ".."))
sys.path.insert(0, os.path.join(ROOT, "packages", "holyarrs-tv-proxy"))
import explore  # noqa: E402
import proxy  # noqa: E402

logging.disable(logging.CRITICAL)  # the oracle logs every unusable upstream answer
BASE = 1768478400  # 2026-01-15T12:00:00Z


def fixture(name):
    with open(os.path.join(HERE, name + ".json")) as handle:
        return json.load(handle)


def paths(kind):
    return {"head": "/api/v1/explore/head?type=%s&region=US" % kind,
            "strip": "/api/v1/explore/strip?type=" + kind,
            "top": "/api/v1/explore/service-top?type=%s&region=US" % kind,
            "tail": lambda n: "/api/v1/explore/tail?type=%s&region=US&page=%d" % (kind, n)}


def canonical(value):
    return json.dumps(value, sort_keys=True, separators=(",", ":"), ensure_ascii=True)


def digest(value):
    return hashlib.sha256(canonical(value).encode()).hexdigest()


def run(case):
    """The Python answers for a case: {"ops": [digest|None|"error: ..."], "calls": [[names]]}"""
    raw, calls = case["raw"], []

    def cached(wanted, deadline):
        calls.append([name for name, _, _ in wanted])
        out = {}
        for name, path, parse in wanted:
            if path not in raw:
                continue
            value = parse(copy.deepcopy(raw[path]))
            if value is None:
                continue
            out[name] = (case["fetched"].get(path, BASE), value, path in case["stale"])
        return out

    ex = explore.Explore(cached, proxy.plain_text, proxy.artwork, 5.0)
    ops = []
    for op in case["ops"]:
        calls.append(None)  # a separator: each op's calls start after it
        try:
            answer = ex.home(case["kind"]) if op == 0 else ex.page(case["kind"], str(op))
            ops.append(None if answer is None else digest(answer))
        except Exception as error:  # a hostile input the oracle itself cannot answer
            ops.append("error: %s" % type(error).__name__)
    split, now = [], None
    for entry in calls:
        if entry is None:
            now = []
            split.append(now)
        else:
            now.append(entry)
    return {"ops": ops, "calls": split}


def run_v1(case):
    """The Python home.v1 answer (Catalog.home over a fetch that serves the case's bodies), digest or None."""
    bodies = case["bodies"]
    by_path = {path: row for row, _, path in proxy.ROWS}

    def fake_fetch(upstream, path, key, **options):
        row = by_path[path]
        if row not in bodies:
            raise proxy.UpstreamError("unavailable")
        return 200, json.dumps(bodies[row]).encode()

    proxy.fetch, proxy.read_key = fake_fetch, lambda environ: "k"
    catalog = proxy.Catalog(None, {}, lambda: 0, lambda: 0.0, 1.0)

    def cached(wanted, deadline=None):
        out = {}
        for row, thunk in wanted:
            try:
                items = thunk()
            except proxy.UpstreamError:
                continue
            out[row] = (case["fetched"].get(row, BASE), items, row in case["stale"])
        return out

    catalog.cached = cached
    try:
        return digest(catalog.home())
    except proxy.UpstreamError:
        return None


# ---- generators -------------------------------------------------------------------------------

JUNK = [None, True, False, 0, -1, 1, 7, 2020, 1.5, 1e5, 10 ** 25, -10 ** 25, "", " ", "x", "a" * 500, "movie", "show",
        "http://x.test/a", "user@example.test", "token=abc", "1" * 45, "٣", " ", "\x00ab", "namé",
        "Ünï co", "\U0001F600" * 50, [], {}, [1, "a", None], {"a": 1}, "new_season", "top_services", "hidden",
        "streaming-availability", "https://image.tmdb.org/t/p/w342/p.jpg", "/api/v1/artwork/tmdb/w780/x.jpg",
        "/api/v1/artwork/zz.png", "https://evil.test/t/p/w342/p.jpg"]


def walk(rng, value, depth=0):
    """A random (container, key) inside value."""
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
        if op < 0.55:
            box[key] = copy.deepcopy(rng.choice(JUNK))
        elif op < 0.7:
            if isinstance(box, dict):
                del box[key]
            else:
                del box[key]
        elif op < 0.85 and isinstance(box, list):
            box.insert(key, copy.deepcopy(box[key]))  # a duplicate
        elif isinstance(box, dict):
            box[rng.choice(["extra", "url", "key", "token", "id", "kind", "name"])] = copy.deepcopy(rng.choice(JUNK))
    return value


def item(rng, number, kind=None):
    out = {"tmdb_id": str(number), "kind": kind or rng.choice(["movie", "show"]), "name": "Title %d" % number}
    if rng.random() < 0.8:
        out["year"] = rng.choice([1869, 1870, 1999, 2020, 2100, 2101])
    if rng.random() < 0.8:
        out["overview"] = rng.choice(["Short.", "word " * rng.randrange(1, 90), "x" * rng.randrange(300, 340),
                                      "\U0001F600" * rng.randrange(150, 170), "a\x00b\tc  d", ""])
    if rng.random() < 0.6:
        out["genres"] = rng.sample(["Drama", "Comedy", "Mystery", "Action", "", "Sci-Fi"], rng.randrange(0, 6))
    for field, size in (("poster", "w342"), ("backdrop", "w1280"), ("card_art", "w780"), ("card_logo", "w500")):
        if rng.random() < 0.6:
            out[field] = rng.choice(["https://image.tmdb.org/t/p/%s/%s%d.jpg" % (size, field, number),
                                     "/api/v1/artwork/tmdb/%s/%s%d.png" % (size, field, number),
                                     "/api/v1/artwork/%s%d.jpeg" % (field, number), "https://evil.test/x.jpg"])
    if "card_art" in out and rng.random() < 0.7:
        out["art_has_title"] = rng.choice([True, False, "yes"])
    if rng.random() < 0.3:
        out["in_library"] = rng.choice([True, False])
    if rng.random() < 0.2:
        out["owned_on"] = rng.choice([["plex"], [], "plex"])
    if rng.random() < 0.3:
        out["ask"] = {"state": rng.choice(["asked", "approved", "turned_down", "available", "other"])}
    if rng.random() < 0.3:
        out["trailer_key"] = rng.choice(["KEY", "", 5])
    if rng.random() < 0.3:
        out["fresh"] = {"kind": rng.choice(["new_season", "new_episode", "Bad Kind"]), "text": rng.choice(["Season 2", "", "t" * 30])}
    return out


def row(rng, name, pool, marker=False):
    if marker:
        return {"id": name, "type": "top_services", "title": "Where to watch"}
    items = [item(rng, rng.choice(pool)) for _ in range(rng.randrange(0, 26))]
    return {"id": name, "type": rng.choice(["best", "trending", "hidden", "because_have", "Bad Type", "x"]),
            "title": rng.choice(["Row %s" % name, "T" * 70, " ", "Row"]), "subtitle": rng.choice(["", "Sub", "s" * 90]),
            "items": items}


def synthetic(rng, kind):
    pool = list(range(1, rng.choice([8, 30, 120])))
    names = ["r%d" % n for n in range(rng.choice([4, 12, 40]))]
    rng.shuffle(names)
    head_rows = [row(rng, rng.choice(names) if rng.random() < 0.8 else "r%d" % rng.randrange(99), pool,
                     marker=rng.random() < 0.15) for _ in range(rng.randrange(0, 6))]
    head = {"type": kind, "building": rng.random() < 0.15, "tail_rows": rng.choice([0, 1, 8, 100, -1, 1.5, "8", 10 ** 25]),
            "taste": rng.sample(["Drama", "Comedy", "Mystery", 5], rng.randrange(0, 4)),
            "hero": [item(rng, rng.choice(pool)) for _ in range(rng.randrange(0, 9))], "head": head_rows}
    p, raws = paths(kind), {}
    raws[p["head"]] = head
    pages = rng.randrange(0, 9)
    for n in range(pages):
        raws[p["tail"](n)] = {"type": kind, "page": n, "more": rng.random() < 0.8,
                              "rows": [row(rng, rng.choice(names), pool, marker=rng.random() < 0.05) for _ in range(rng.randrange(0, 6))]}
    if rng.random() < 0.9:
        raws[p["strip"]] = {"type": kind, "partial": rng.random() < 0.2, "tiles": [
            {"kind": rng.choice(["movie", "show"]), "genre": rng.choice([1, 28, 0, 1000000, "2", 2.0]),
             "name": rng.choice(["Cozy", "Family", "A" * 40, "", "Ünï", "Cozy"]), "backdrop": "https://image.tmdb.org/t/p/w1280/t%d.jpg" % n,
             "category": rng.choice(["cozy", "", "Bad Cat", "x" * 50, None, "???"]), "section": rng.choice(
                 ["moods", "genres", "worlds", "eras", "world", "stories", "collections", "nope", 5, None]),
             "mood": rng.choice([None, "", "cozy"]), "both": rng.choice([True, False, None])}
            for n in range(rng.randrange(0, 18))]}
    if rng.random() < 0.8:
        raws[p["top"]] = {"region": "US", "attribution": rng.choice(["Credit", "", "see https://x.test/a", "c" * 130, None]),
                          "services": [{"service": rng.choice([8, 0, -1, "8", True, 10 ** 25]), "name": rng.choice(["Netflix", "", "Max", "http://a.test", "n" * 40]),
                                        "source": rng.choice(["streaming-availability", "other"]), "age_seconds": rng.choice([0, 3600, 86400, -1, 1.5, None]),
                                        "ranked": rng.choice([True, False, "yes"]),
                                        "items": [dict(item(rng, rng.choice(pool)), rank=rng.choice([1, 2, 10, 11, 0, "3", None]))
                                                  for _ in range(rng.randrange(0, 14))]} for _ in range(rng.randrange(0, 4))]}
    for path in list(raws):
        if rng.random() < 0.08:
            del raws[path]  # a hole
    return raws


def fixture_raws(kind):
    p = paths(kind)
    tail = fixture("tail")
    raws = {p["head"]: fixture("head"), p["tail"](0): tail, p["strip"]: fixture("strip"), p["top"]: fixture("service-top")}
    for n in range(1, 8):
        more = dict(copy.deepcopy(tail), page=n, more=n < 6)
        for r in more["rows"]:
            r["id"] = "%s-p%d" % (r["id"], n)
        raws[p["tail"](n)] = more
    return raws


def big(rng, kind):
    pool = list(range(1, 400))
    cjk = lambda n: "".join(rng.choice("字名前語映画") for _ in range(n))
    rows = []
    for r in range(14):
        rows.append({"id": "big%d" % r, "type": "best", "title": "Big %d" % r, "items": [
            {"tmdb_id": str(r * 100 + i + 1), "kind": "show", "name": cjk(200), "overview": cjk(400), "genres": [cjk(30), cjk(30), cjk(30)],
             "poster": "https://image.tmdb.org/t/p/w342/%s.jpg" % ("p" * 70), "backdrop": "https://image.tmdb.org/t/p/w1280/%s.jpg" % ("b" * 70),
             "card_art": "https://image.tmdb.org/t/p/w780/%s.jpg" % ("c" * 70), "card_logo": "https://image.tmdb.org/t/p/w500/%s.png" % ("l" * 70),
             "art_has_title": True, "trailer_key": "K", "year": 2020} for i in range(20)]})
    p = paths(kind)
    return {p["head"]: {"head": rows, "tail_rows": 0, "hero": []}, p["tail"](0): {"rows": [], "more": False},
            p["strip"]: {"tiles": []}}


def sized(kind, k):
    """Ten rows of twenty CJK titles whose summaries are k units: the trim point moves with k."""
    cjk = lambda n, seed: "".join("字名前語映画"[(seed + i * 7) % 6] for i in range(n))
    rows = []
    for r in range(10):
        rows.append({"id": "sz%d" % r, "type": "best", "title": "Sized %d" % r, "items": [
            {"tmdb_id": str(r * 100 + i + 1), "kind": "show", "name": cjk(200, i), "overview": cjk(k, r), "genres": [cjk(24, 1), cjk(24, 2), cjk(24, 3)],
             "poster": "https://image.tmdb.org/t/p/w342/%s.jpg" % ("p" * 60), "backdrop": "https://image.tmdb.org/t/p/w1280/%s.jpg" % ("b" * 60),
             "card_art": "https://image.tmdb.org/t/p/w780/%s.jpg" % ("c" * 60), "card_logo": "https://image.tmdb.org/t/p/w500/%s.png" % ("l" * 60),
             "art_has_title": True, "year": 2020} for i in range(20)]})
    p = paths(kind)
    return {p["head"]: {"head": rows, "tail_rows": 0, "hero": []}, p["tail"](0): {"rows": [], "more": False}, p["strip"]: {"tiles": []}}


def build():
    rng = random.Random(20260804)
    cases = []

    def add(name, kind, raws, ops=(0, 1, 2, 3, 4, 5), stale=(), fetched=None):
        cases.append({"name": name, "kind": kind, "raw": raws, "stale": sorted(stale), "fetched": fetched or {}, "ops": list(ops)})

    kinds = ("all", "movies", "shows")
    for kind in kinds:
        add("fixture/%s" % kind, kind, fixture_raws(kind))
        p = paths(kind)
        for part in ("head", "strip", "top"):
            raws = fixture_raws(kind)
            del raws[p[part]]
            add("fixture/%s/no-%s" % (kind, part), kind, raws)
        for n in range(0, 4):
            raws = fixture_raws(kind)
            del raws[p["tail"](n)]
            add("fixture/%s/no-tail-%d" % (kind, n), kind, raws)
        for part in ("head", "strip", "top"):
            add("fixture/%s/stale-%s" % (kind, part), kind, fixture_raws(kind), stale=[p[part]],
                fetched={p["head"]: BASE - 7, p[part]: BASE - 3600})
        add("fixture/%s/stale-tail" % kind, kind, fixture_raws(kind), stale=[p["tail"](1)], fetched={p["tail"](1): BASE - 9})
    for n in range(260):
        kind = rng.choice(kinds)
        raws = fixture_raws(kind)
        for path in sorted(raws):
            if rng.random() < 0.5:
                raws[path] = mutate(rng, raws[path], rng.randrange(1, 6))
        add("mutant/%d" % n, kind, raws)
    for n in range(330):
        kind = rng.choice(kinds)
        raws = synthetic(rng, kind)
        stale = [path for path in raws if rng.random() < 0.1]
        fetched = {path: BASE - rng.randrange(0, 5000) for path in raws if rng.random() < 0.5}
        add("synthetic/%d" % n, kind, raws, stale=stale, fetched=fetched)
    for n in range(8):
        kind = kinds[n % 3]
        add("big/%d" % n, kind, big(rng, kind), ops=(0, 1, 2, 3))
    for k in range(0, 320, 10):
        kind = kinds[(k // 10) % 3]
        add("sized/%d" % k, kind, sized(kind, k), ops=(0, 1, 2))
    return cases


def build_v1():
    rng = random.Random(7041)
    cases = []
    for n in range(160):
        pool = list(range(1, rng.choice([5, 25, 60])))
        bodies = {}
        for row, _, _ in proxy.ROWS:
            body = {"items": [item(rng, rng.choice(pool)) for _ in range(rng.randrange(0, 32))]}
            if rng.random() < 0.5:
                body = mutate(rng, body, rng.randrange(1, 5))
            if rng.random() < 0.1:
                body = rng.choice([[], None, {"items": None}, {"items": {}}, {"items": [1, "x", None]}, {}])
            if rng.random() < 0.12:
                continue  # a hole
            bodies[row] = body
        cases.append({"name": "v1/%d" % n, "bodies": bodies, "stale": [r for r in bodies if rng.random() < 0.2],
                      "fetched": {r: BASE - rng.randrange(0, 4000) for r in bodies if rng.random() < 0.6}})
    return cases


def main():
    cases = build()
    if "--case" in sys.argv:
        number = int(sys.argv[sys.argv.index("--case") + 1])
        case = cases[number]
        print(json.dumps({"name": case["name"], "kind": case["kind"], "ops": case["ops"]}))
        print(json.dumps(case["raw"], indent=1))
        print(run(case))
        return
    for case in cases:
        case["want"] = run(case)
    v1 = build_v1()
    for case in v1:
        case["want"] = run_v1(case)
    out = os.path.join(HERE, "golden.json.gz")
    with gzip.GzipFile(out, "wb", mtime=0) as handle:
        handle.write(json.dumps({"cases": cases, "v1": v1}, separators=(",", ":"), ensure_ascii=True).encode())
    errors = sum(1 for c in cases for o in c["want"]["ops"] if isinstance(o, str) and o.startswith("error"))
    nones = sum(1 for c in cases for o in c["want"]["ops"] if o is None)
    oks = sum(1 for c in cases for o in c["want"]["ops"] if isinstance(o, str) and not o.startswith("error"))
    print("cases=%d ops ok=%d none=%d error=%d; v1 cases=%d answered=%d none=%d" % (
        len(cases), oks, nones, errors, len(v1), sum(1 for c in v1 if c["want"]), sum(1 for c in v1 if not c["want"])))


if __name__ == "__main__":
    main()
