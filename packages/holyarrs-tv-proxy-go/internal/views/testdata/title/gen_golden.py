"""Generate golden.json.gz: the Python title.v2 oracle (title.py, newpop.py, explore.py, search.py, unchanged) over the
live-shape fixtures, seeded hostile variants, cap boundaries and size-gate boundaries.

Run:  python3 -I -B gen_golden.py [--case N]   (from this directory; never writes bytecode)

A case holds the raw upstream bodies by path (a missing path is a hole), the status HolyArrs answers for others (404 and
400 are Missing for a final path), fetched times and stale paths. For each case the golden keeps the sha256 of the canonical
answer (integral floats as ints), "missing" for explore.Missing, "rejected:N" for search.Rejected, the loader calls (part
names and paths, in order), the size explore.encode gives, and how many integral floats the answer holds (Python writes
x.0, Go x). Also: route targets title.target accepts, labels, and primitives (whole, number, day) over raw JSON values.
"""
import copy
import json
import os
import random
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))  # python -I leaves the script directory out
import gen_title_common as g  # noqa: E402
from gen_title_common import BASE, explore, search, title  # noqa: E402

HERE = g.HERE
PEOPLE = "/api/v1/people/%s?role=actor&sort=popular&page_size=24&page=1"
IDENTS = ["501", "601", "1", "9", "123456789012345678"]


def fixture(name):
    with open(os.path.join(HERE, name + ".json")) as handle:
        return json.load(handle)


FX = {n: fixture(n) for n in ("movie", "show", "library_movie", "library_show", "episodes", "season", "extras", "more_from", "reviews", "people")}


def main_path(kind, ident):
    return "/api/v1/metadata/%s/%s?region=US" % (kind, ident)


def oracle(case):
    """The Python answer for one case."""
    T, fake = g.titles_for(case)
    saved = title.BYTES, title.SEASON_BYTES
    if case.get("bytes"):
        if case["op"] == "title":
            title.BYTES = case["bytes"]
        else:
            title.SEASON_BYTES = case["bytes"]
    try:
        if case["op"] == "title":
            answer = T.title(case["kind"], case["ident"])
        else:
            answer = T.season(case["ident"], case["season"])
        want = {"result": g.digest(answer), "size": g.encoded_size(answer), "flo": g.integral_floats(answer), "source": answer["source"],
                "answer": answer}
    except explore.Missing:
        want = {"result": "missing", "size": None, "flo": 0, "source": None}
    except search.Rejected as error:
        want = {"result": "rejected:%d" % error.status, "size": None, "flo": 0, "source": None}
    except Exception as error:  # a hostile input the oracle itself cannot answer
        want = {"result": "error: %s %s" % (type(error).__name__, error), "size": None, "flo": 0, "source": None}
    finally:
        title.BYTES, title.SEASON_BYTES = saved
    want["calls"], want["paths"] = fake.calls, fake.paths
    return want


def make_case(name, op, kind, ident, season, raw, rng=None, status=None, bytes_=None, fetch=True):
    case = {"name": name, "op": op, "kind": kind, "ident": ident, "season": season, "raw": dict(raw), "status": status or {}, "fetched": {}, "stale": [],
            "bytes": bytes_}
    if rng is not None and fetch:
        case["fetched"] = {p: BASE + rng.choice((0, 0, 0, -1, 1, 59, -3600, 86400, 0.9)) for p in raw if rng.random() < 0.5}
        case["fetched"] = {p: int(v) if v == int(v) else v for p, v in case["fetched"].items()}
        case["stale"] = [p for p in raw if rng.random() < 0.2]
    want = oracle(case)
    case["want"] = want
    return case


# ---- synthetic bodies -----------------------------------------------------------------------------------------------

CAPS = (0, 1, 2, 3, 4, 5, 11, 12, 13, 17, 18, 19, 20, 21, 25, 99, 100, 101, 105)


def count(rng):
    return rng.choice(CAPS) if rng.random() < 0.6 else rng.randint(0, 6)


def maybe(rng, p, value, junk=None):
    """value, or one in (1 - p) of the time a junk value."""
    if rng.random() < p:
        return value
    return copy.deepcopy(rng.choice(junk if junk is not None else g.JUNK))


def people_list(rng, n):
    out = []
    for i in range(n):
        out.append({"name": maybe(rng, 0.85, g.words(rng)), "role": rng.choice(("actor", "actor", "actor", "director", "creator", "writer", None, 5)),
                    "id": rng.choice((str(rng.randint(1, 10 ** rng.randint(1, 18))), "tmdb:%d" % rng.randint(1, 999), "0", "012", "abc", None, 7, "TMDB:5", "5\n",
                                      "tmdb:tmdb:5", "1234567890123456789", "")),
                    **({"character": maybe(rng, 0.7, g.words(rng))} if rng.random() < 0.6 else {}),
                    **({"profile": g.art(rng, i)} if rng.random() < 0.5 else {})})
    return out


def page_body(rng, kind, ident):
    body = {"tmdb_id": maybe(rng, 0.97, ident), "kind": maybe(rng, 0.97, kind), "name": maybe(rng, 0.9, g.words(rng))}
    if rng.random() < 0.02:
        body["hidden"] = rng.choice((True, True, False, "true", 1, None))
    opt = {
        "overview": lambda: maybe(rng, 0.7, " ".join(rng.choice(g.WORDS) for _ in range(rng.randint(5, 90)))), "year": lambda: maybe(rng, 0.7, rng.choice((1870, 2016, 2100))),
        "genres": lambda: maybe(rng, 0.8, [g.words(rng) for _ in range(count(rng) % 7)]), "poster": lambda: g.art(rng, 5), "backdrop": lambda: g.art(rng, 6),
        "card_art": lambda: g.art(rng, 7), "card_logo": lambda: g.art(rng, 8), "art_has_title": lambda: rng.choice((True, False, "yes", None, 1)),
        "in_library": lambda: rng.choice((True, False, 1, "true")), "owned_on": lambda: rng.choice(([], ["plex"], "plex", [None], {})),
        "ask": lambda: rng.choice((None, {"state": "asked"}, {"state": "approved"}, {"state": "turned_down"}, {"state": "available"}, {"state": "x"}, "asked")),
        "trailer_key": lambda: rng.choice(("KEY1", "", None, 5)), "fresh": lambda: {"kind": rng.choice(("new_season", "coming", "new_release", "x y", None)),
                                                                                    "text": maybe(rng, 0.7, g.words(rng))},
        "logo": lambda: g.art(rng, 9), "tagline": lambda: maybe(rng, 0.7, g.words(rng)), "rating": lambda: maybe(rng, 0.7, rng.choice(("R", "PG-13", "TV-MA", "A" * 14))),
        "runtime_minutes": lambda: maybe(rng, 0.6, rng.choice((1, 90, 116, 2000, 2001, 0))), "episode_runtime": lambda: maybe(rng, 0.6, rng.choice((1, 45, 2000, 2001, 0))),
        "status": lambda: maybe(rng, 0.7, g.words(rng)),
        "dates": lambda: {k: maybe(rng, 0.6, rng.choice(("2016-05-20", "2016-05-20T00:00:00Z", "2016-5-2", "x", "2026-13-45", "٢٠١٦-05-20"))) for k in
                          rng.sample(("theaters", "first_air", "digital", "last_air"), rng.randint(0, 4))} if rng.random() < 0.9 else rng.choice(("x", [], None, 5)),
        "backdrops": lambda: maybe(rng, 0.85, [g.art(rng, i) for i in range(count(rng))]), "studios": lambda: maybe(rng, 0.85, [g.words(rng) for _ in range(count(rng))]),
        "origin_country": lambda: maybe(rng, 0.85, [rng.choice(("US", "GB", "usa", "U", "de", 5, None, "DE", "FR", "JP", "KR", "CN")) for _ in range(count(rng))]),
        "original_language": lambda: maybe(rng, 0.8, rng.choice(("en", "fil", "EN", "e", "engl", "en\n", "ja"))),
        "videos": lambda: maybe(rng, 0.85, [{"key": "KEY%d" % i, "name": maybe(rng, 0.8, g.words(rng)), "type": maybe(rng, 0.8, rng.choice(("Trailer", "Teaser", "Clip"))),
                                             "official": rng.choice((True, False, "true", None))} for i in range(count(rng))]),
        "people": lambda: maybe(rng, 0.9, people_list(rng, count(rng))),
        "seasons": lambda: maybe(rng, 0.85, [{"number": maybe(rng, 0.9, i % 1100), "episode_count": maybe(rng, 0.9, rng.choice((0, 3, 9999, 10000, 12))),
                                              **({"year": maybe(rng, 0.7, rng.choice((1870, 2026, 2100, 1869, 2101)))} if rng.random() < 0.6 else {})}
                                             for i in range(count(rng))]),
        "budget": lambda: maybe(rng, 0.6, rng.choice((1, 5 * 10 ** 7, 10 ** 12, 10 ** 12 + 1, 0))), "revenue": lambda: maybe(rng, 0.6, rng.choice((1, 7 * 10 ** 7, 10 ** 13, 10 ** 13 + 1, 0))),
        "score": lambda: maybe(rng, 0.7, rng.choice((7.1, 7.25, 7.35, 10, 10.04, 0.04, 0.05, 0.25, 9.96, 5))), "votes": lambda: maybe(rng, 0.7, rng.choice((1, 9200, 10 ** 9, 10 ** 9 + 1, 0))),
        "similar": lambda: maybe(rng, 0.9, [g.item(rng, rng.choice((int(ident), int(ident), rng.randint(1, 5000)))) for _ in range(count(rng))]),
        "title_id": lambda: maybe(rng, 0.8, rng.choice((71, 72, 1, 10 ** 15, 10 ** 15 + 1, 0, -1))), "quality": lambda: maybe(rng, 0.7, rng.choice(("HD", "4K", "SD", "hd"))),
    }
    for key, make in opt.items():
        if rng.random() < 0.8:
            body[key] = make()
    return body


def extras_body(rng):
    scores = []
    for _ in range(rng.randint(0, 7)):
        source = rng.choice(("imdb", "rt_critics", "rt_audience", "metacritic", "other", 5, None, "IMDB"))
        top = {"imdb": 10, "rt_critics": 100, "rt_audience": 100, "metacritic": 100}.get(source, 10)
        scores.append({"source": source, "value": maybe(rng, 0.75, rng.choice((7.4, 7.25, 91, 70.55, 0.04, 0.05, top, top + 0.04, 0, -3, 10, 100, 99.95, 5))),
                       "max": maybe(rng, 0.85, rng.choice((top, float(top), 10, 100, 5)))})
    body = {"scores": scores}
    if rng.random() < 0.3:
        body["logo"] = "https://assets.example.test/x.png"
    return rng.choice((body, body, body, body, {}, {"scores": None}, {"scores": {}}, [], None, "x"))


def more_from_body(rng, kind, ident):
    items = [g.item(rng, rng.choice((int(ident), rng.randint(1, 5000))), rng.choice((kind, "movie", "show"))) for _ in range(count(rng))]
    body = {"person": maybe(rng, 0.8, g.words(rng)), "role": maybe(rng, 0.8, rng.choice(("director", "creator", "writer", "Director"))), "items": items}
    if rng.random() < 0.05:
        del body["items"]
    return rng.choice((body, body, body, body, body, [], None, {"items": None}, "x"))


def reviews_body(rng):
    reviews = []
    for i in range(count(rng) % 7):
        reviews.append({"author": maybe(rng, 0.85, g.words(rng)), "text": maybe(rng, 0.85, " ".join(rng.choice(g.WORDS) for _ in range(rng.choice((3, 40, 90))))),
                        **({"rating": maybe(rng, 0.7, rng.choice((9, 7.25, 0.04, 10, 10.04, 0, 5.5)))} if rng.random() < 0.7 else {}),
                        **({"date": maybe(rng, 0.7, rng.choice(("2026-05-02", "2026-05-02T10:00:00Z", "x", "2026-5-2")))} if rng.random() < 0.7 else {}),
                        **({"spoiler": rng.choice((True, False, "true", None))} if rng.random() < 0.3 else {})})
    return rng.choice(({"source": "tmdb", "reviews": reviews}, {"reviews": reviews}, {"reviews": reviews}, {"reviews": None}, {}, {"reviews": "x"}, {"reviews": {}}, [], None))


def known_item(rng, number):
    movie = {"name": maybe(rng, 0.85, g.words(rng)), "ids": rng.choice(({"tmdb": number}, {"tmdb": str(number)}, {"tmdb": float(number)}, {"tmdb": None}, {"tmdb": 0}, {"tmdb": -4}, {}, 5, None))}
    for field, make in (("year", lambda: rng.choice((2000, 1869))), ("title_id", lambda: rng.choice((5, 0, -1, "x", "", 5.0, True, None))), ("overview", lambda: g.words(rng)),
                        ("backdrop", lambda: g.art(rng, number)), ("poster", lambda: g.art(rng, number)), ("hidden", lambda: rng.choice((True, False, "true", None))),
                        ("genres", lambda: [g.words(rng) for _ in range(rng.randint(0, 5))]), ("owned_on", lambda: rng.choice(([], ["plex"], "plex"))),
                        ("ask", lambda: rng.choice((None, {"state": "approved"}, {"state": "x"}))), ("in_library", lambda: True), ("trailer_key", lambda: "KEY")):
        if rng.random() < 0.4:
            movie[field] = make()
    return movie


def people_body(rng, ident):
    movies = [known_item(rng, rng.choice((int(ident), rng.randint(1, 900)))) for _ in range(count(rng))]
    body = {"person": {"biography": "BIO", "birthday": "1970-01-01"}}
    r = rng.random()
    if r < 0.5:
        body["known_for"] = movies
    elif r < 0.7:
        body["known_for"], body["movies"] = [], movies
    elif r < 0.8:
        body["known_for"], body["movies"] = rng.choice((None, 0, "", {}, False, "x", {"a": 1})), movies
    elif r < 0.9:
        body["movies"] = movies
    return g_clean(rng.choice((body, body, body, body, body, [], None, "x")))


def g_clean(body):
    return g.clean_known(body)


def library_body(rng, kind):
    body = {"id": 71, "kind": maybe(rng, 0.95, kind), "name": "x", "folder_path": "/data/F", "tags": ["T"], "why_added": "W", "slots": [{"file": {"RelativePath": "F.mkv"}}]}
    for field, make in (("keep_up_to_date", lambda: rng.choice((True, False, "true", 1, None))), ("pick_rules_name", lambda: maybe(rng, 0.6, g.words(rng))),
                        ("size_bytes", lambda: rng.choice((1, 5500000000, 10 ** 16, 10 ** 16 + 1, 0, 5.0, "5", -1)))):
        if rng.random() < 0.75:
            body[field] = make()
    show = {}
    for field, make in (("status", lambda: g.words(rng)), ("network", lambda: g.words(rng)),
                        ("season_choice", lambda: rng.choice(("all", "latest", "First", "a-b", "x" * 33, None, 5))),
                        ("new_seasons", lambda: rng.choice(("all", "none", "Bad", None))), ("episode_order", lambda: rng.choice(("aired", "dvd", "ABS", None))),
                        ("episodes", lambda: rng.choice((0, 3, 99999, 100000, -1, 2.0, "3", True))), ("in_library", lambda: rng.choice((0, 2, 99999, 100000, -1))),
                        ("missing", lambda: rng.choice((0, 1, 100000, None))), ("downloading", lambda: rng.choice((0, 1, 5.0, "x"))),
                        ("seasons", lambda: [{"number": maybe(rng, 0.85, i % 1100), "episodes": maybe(rng, 0.85, rng.choice((0, 3, 9999, 10000))),
                                              "in_library": maybe(rng, 0.85, rng.choice((0, 2, 9999, 10000)))} for i in range(count(rng))])):
        if rng.random() < 0.7:
            show[field] = make()
    if rng.random() < 0.85:
        body["show"] = show if rng.random() < 0.9 else rng.choice(("x", [], None))
    return rng.choice((body, body, body, body, body, body, [], None, "x"))


def episodes_body(rng, wanted):
    eps = []
    top = rng.choice((0, 1, 5, 20, 199, 200, 201, 205, 260))
    for i in range(top):
        eps.append({"number": maybe(rng, 0.9, rng.choice((i, i, i, i % 7, rng.randint(0, 9999), 10000, -1, 3.0, "3", True, None))),
                    **({"name": maybe(rng, 0.85, g.words(rng))} if rng.random() < 0.8 else {}),
                    **({"overview": maybe(rng, 0.8, " ".join(rng.choice(g.WORDS) for _ in range(rng.choice((2, 30, 90)))))} if rng.random() < 0.7 else {}),
                    **({"runtime": maybe(rng, 0.8, rng.choice((1, 45, 2000, 2001, 0, 45.0)))} if rng.random() < 0.7 else {}),
                    **({"still": g.art(rng, i)} if rng.random() < 0.6 else {}),
                    **({"air_day": maybe(rng, 0.8, rng.choice(("2026-11-24", "2026-11-24T00:00:00Z", "x", "2026-1-2")))} if rng.random() < 0.7 else {}),
                    **({"file": {"RelativePath": "SENT"}} if rng.random() < 0.2 else {})})
    season = rng.choice((wanted, wanted, wanted, wanted, float(wanted), True if wanted == 1 else wanted, False if wanted == 0 else wanted, wanted + 1, str(wanted), None))
    body = {"tmdb_id": "601", "season": season, "episodes": eps}
    return rng.choice((body, body, body, body, body, body, body, {"season": wanted, "episodes": None}, {"season": wanted}, {"season": wanted, "episodes": "x"},
                       {"season": wanted, "episodes": {}}, [], None, "x"))


def files_body(rng, wanted):
    eps = []
    for i in range(rng.choice((0, 1, 3, 12, 40, 210))):
        episode = {}
        r = rng.random()
        if r < 0.75:
            episode["season"], episode["episode"] = rng.choice((wanted, wanted, wanted, float(wanted), wanted + 1, True if wanted == 1 else wanted, str(wanted), None)), \
                rng.choice((i, i, i, i % 5, 9999, 10000, 3.0, -1, "2", None))
        if r > 0.55:
            episode["tmdb_season"], episode["tmdb_episode"] = rng.choice((wanted, wanted, wanted + 1, None)), rng.choice((i, i, 7, None, 4.0))
        slots = []
        for _ in range(rng.choice((0, 1, 1, 1, 2, 3))):
            slot = {}
            if rng.random() < 0.9:
                slot["state"] = rng.choice(list(title.STATES) + ["x", "IN_LIBRARY", None, 5])
            if rng.random() < 0.6:
                held = {"ID": 1, "RelativePath": "SENT.mkv", "ReleaseName": "SENT", "Group": "SENT"}
                for field, make in (("Size", lambda: rng.choice((1, 4400000000, 10 ** 15, 10 ** 15 + 1, 0, 5.0, "5", -1))),
                                    ("Quality", lambda: rng.choice(({"resolution": rng.choice((99, 100, 1080, 9999, 10000, 1080.0, "1080")), "source": maybe(rng, 0.6, g.words(rng))},
                                                                    {}, "HD", None, {"source": "WEB-DL"})))):
                    if rng.random() < 0.8:
                        held[field] = make()
                slot["file"] = held if rng.random() < 0.9 else rng.choice((5, "x", None))
            slots.append(slot)
        episode["slots"] = slots if rng.random() < 0.95 else rng.choice((None, "x", [1, "a"], {}))
        eps.append(episode)
    body = {"episode_order": "aired", "episodes": eps}
    return rng.choice((body, body, body, body, body, body, {"episodes": None}, {}, {"episodes": "x"}, {"episodes": {}}, [], None))


# ---- title cases ------------------------------------------------------------------------------------------------------

def title_routes(kind, ident, main, extras, more, reviews, people, library, rng=None, lead_wrong=False):
    """The raw bodies by path for a title page. The people and library paths follow what the page names, as Python reads it."""
    raw = {}
    base = "/api/v1/metadata/%s/%s" % (kind, ident)
    if main is not None:
        raw[main_path(kind, ident)] = main
    for path, body in (("/api/v1/extras/%s/%s" % (kind, ident), extras), (base + "/more-from", more), (base + "/reviews", reviews)):
        if body is not None:
            raw[path] = body
    T, _ = g.titles_for({"raw": {}, "status": {}, "fetched": {}, "stale": []})
    try:
        found = T.details(kind, ident, copy.deepcopy(main)) if main is not None else None
    except explore.Missing:
        found = None
    if isinstance(found, dict):
        if found["lead"] and people is not None:
            raw[PEOPLE % found["lead"]["number"]] = people
        if found["title_id"] and library is not None:
            raw["/api/v1/titles/%d" % found["title_id"]] = library
    elif rng is not None and rng.random() < 0.5:  # a page that names nothing: bodies at the paths a page would name
        if people is not None:
            raw[PEOPLE % rng.randint(1, 9)] = people
        if library is not None:
            raw["/api/v1/titles/%d" % rng.randint(1, 99)] = library
    return raw


def synthetic_title(rng, kind=None, ident=None):
    kind, ident = kind or rng.choice(("movie", "show")), ident or rng.choice(IDENTS)
    main = page_body(rng, kind, ident)
    return kind, ident, title_routes(kind, ident, main, extras_body(rng), more_from_body(rng, kind, ident), reviews_body(rng), people_body(rng, ident),
                                     library_body(rng, kind), rng)


def fixture_title(kind):
    ident = {"movie": "501", "show": "601"}[kind]
    lead = {"movie": 1, "show": 4}[kind]
    library = {"movie": 71, "show": 72}[kind]
    return ident, {main_path(kind, ident): FX[kind], "/api/v1/extras/%s/%s" % (kind, ident): FX["extras"],
                   "/api/v1/metadata/%s/%s/more-from" % (kind, ident): FX["more_from"], "/api/v1/metadata/%s/%s/reviews" % (kind, ident): FX["reviews"],
                   PEOPLE % lead: FX["people"], "/api/v1/titles/%d" % library: FX["library_" + kind]}


def build(seed=20260723):
    rng = random.Random(seed)
    cases = []

    def add(op, kind, ident, season, raw, **kw):
        cases.append(make_case("c%d" % len(cases), op, kind, ident, season, raw, **kw))
        return cases[-1]

    # 1. The fixtures as the protected tests serve them, and every subset of their optional parts.
    for kind in ("movie", "show"):
        ident, raw = fixture_title(kind)
        paths = [p for p in raw if p != main_path(kind, ident)]
        for mask in range(1 << len(paths)):
            kept = {main_path(kind, ident): raw[main_path(kind, ident)]}
            for i, p in enumerate(paths):
                if mask >> i & 1:
                    kept[p] = raw[p]
            add("title", kind, ident, None, kept)
        for p in paths:  # each optional part down in turn, as a 404 and as a 500, stale, and old
            add("title", kind, ident, None, raw, status={p: 404})
            add("title", kind, ident, None, raw, status={p: 400})
            add("title", kind, ident, None, raw, status={p: 500})
            case = add("title", kind, ident, None, raw)
            case["stale"], case["fetched"] = [p], {p: BASE - 7200}
            case["want"] = oracle(case)
        add("title", kind, ident, None, raw, status={main_path(kind, ident): 404})
        add("title", kind, ident, None, raw, status={main_path(kind, ident): 400})
        add("title", kind, ident, None, raw, status={main_path(kind, ident): 500})
        add("title", kind, ident, None, raw, status={main_path(kind, ident): 404, "/api/v1/extras/%s/%s" % (kind, ident): 404})
    # 2. Mutated fixtures.
    for n in range(800):
        kind = rng.choice(("movie", "show"))
        ident, raw = fixture_title(kind)
        times = rng.choice((1, 2, 4, 8, 16))
        mutated = {}
        for path, body in raw.items():
            mutated[path] = g.mutate(rng, body, times) if rng.random() < 0.6 else copy.deepcopy(body)
            if path == PEOPLE % {"movie": 1, "show": 4}[kind]:
                mutated[path] = g_clean(mutated[path])
        if rng.random() < 0.6:  # the page may now name another lead or library title: follow it, as a live upstream would
            main = mutated[main_path(kind, ident)]
            rebuilt = title_routes(kind, ident, main, mutated.get("/api/v1/extras/%s/%s" % (kind, ident)),
                                   mutated.get("/api/v1/metadata/%s/%s/more-from" % (kind, ident)),
                                   mutated.get("/api/v1/metadata/%s/%s/reviews" % (kind, ident)),
                                   mutated.get(PEOPLE % {"movie": 1, "show": 4}[kind]), mutated.get("/api/v1/titles/%d" % {"movie": 71, "show": 72}[kind]), rng)
            mutated = rebuilt
        add("title", kind, ident, None, mutated, rng=rng, status={p: rng.choice((404, 400, 500)) for p in mutated if rng.random() < 0.05})
    # 3. Synthetic bodies.
    for n in range(1100):
        kind, ident, raw = synthetic_title(rng)
        add("title", kind, ident, None, raw, rng=rng, status={p: rng.choice((404, 400, 500, 429)) for p in raw if rng.random() < 0.05})
    # 4. A body that is not the title asked for, hidden titles and missing ones.
    for n in range(120):
        kind, ident, raw = synthetic_title(rng)
        path = main_path(kind, ident)
        body = raw.get(path)
        if isinstance(body, dict):
            body = dict(body, **rng.choice(({"hidden": True}, {"hidden": True, "name": ""}, {"kind": "show" if kind == "movie" else "movie"}, {"tmdb_id": "999"},
                                            {"tmdb_id": 501}, {"name": ""}, {"name": "http://x.test"}, {"name": None})))
            raw[path] = body
        add("title", kind, ident, None, raw, rng=rng)
    # 5. Cap boundaries: every capped list at cap-1, cap and cap+1.
    for n in range(240):
        kind = rng.choice(("movie", "show"))
        ident = rng.choice(IDENTS)
        main = page_body(rng, kind, ident)
        main.update({"tmdb_id": ident, "kind": kind, "name": "Capped " + g.words(rng), "hidden": False})
        which = rng.choice(("backdrops", "studios", "origin_country", "videos", "people", "seasons", "similar"))
        cap = {"backdrops": 4, "studios": 3, "origin_country": 4, "videos": 12, "people": 20, "seasons": 100, "similar": 18}[which]
        size = cap + rng.choice((-1, 0, 1, 2, 5))
        if which == "backdrops":
            main[which] = [g.art(rng, i) for i in range(size)]
        elif which == "studios":
            main[which] = ["Studio %d" % i for i in range(size)]
        elif which == "origin_country":
            main[which] = [rng.choice(("US", "GB", "DE", "FR", "JP", "KR", "CN")) for _ in range(size)]
        elif which == "videos":
            main[which] = [{"key": "K%d" % i, "name": "Trailer %d" % i, "type": "Clip", "official": i % 2 == 0} for i in range(size)]
        elif which == "people":
            main[which] = [{"name": "Actor %d" % i, "role": "actor", "id": str(i + 1)} for i in range(size)] + \
                          [{"name": "Dir %d" % i, "role": "director", "id": str(i + 50)} for i in range(rng.randint(0, 4))] + \
                          [{"name": "Cr %d" % i, "role": "creator", "id": str(i + 90)} for i in range(rng.randint(0, 4))]
        elif which == "seasons":
            main[which] = [{"number": i, "episode_count": 3} for i in range(size)]
        else:
            main[which] = [g.item(rng, 1000 + i, "movie") for i in range(size)]
        more = {"person": "P", "role": rng.choice(("director", "creator")),
                "items": [g.item(rng, 2000 + i, "movie") for i in range(18 + rng.choice((-1, 0, 1, 3)))]}
        known = {"known_for": [known_item(rng, 3000 + i) | {"ids": {"tmdb": 3000 + i}} for i in range(18 + rng.choice((-1, 0, 1, 3)))]}
        reviews = {"reviews": [{"author": "A%d" % i, "text": "Text %d" % i, **({"spoiler": True} if i % 2 else {})} for i in range(rng.choice((2, 3, 4, 7)))]}
        library = library_body(rng, kind)
        raw = title_routes(kind, ident, main, extras_body(rng), more, reviews, g_clean(known), library, rng)
        add("title", kind, ident, None, raw, rng=rng)
    # 6. The size gate: a full title page, at and around its encoded size, and at the trims below it.
    for n in range(260):
        kind = rng.choice(("movie", "show"))
        ident = rng.choice(IDENTS)
        long_text = " ".join(rng.choice(g.WORDS) for _ in range(rng.choice((60, 120, 200))))
        main = page_body(rng, kind, ident)
        main.update({"tmdb_id": ident, "kind": kind, "name": "Big " + g.words(rng), "hidden": False, "similar": [
            dict(g.item(rng, 1000 + i, rng.choice(("movie", "show"))), overview=long_text, name="Similar %d" % i) for i in range(rng.choice((10, 18, 22)))]})
        main["similar"] = [dict(e, overview=e["overview"].replace(" ", " ").replace(" ", " ")) for e in main["similar"]]
        more = {"person": "Maker", "role": "director", "items": [dict(g.item(rng, 2000 + i, "movie"), overview=long_text, name="More %d" % i) for i in range(rng.choice((10, 18, 20)))]}
        known = {"known_for": [{"name": "Known %d" % i, "overview": long_text, "ids": {"tmdb": 3000 + i}} for i in range(rng.choice((10, 18, 22)))]}
        raw = title_routes(kind, ident, main, extras_body(rng), more, reviews_body(rng), known, library_body(rng, kind), rng)
        if " " in json.dumps(raw, ensure_ascii=False) or " " in json.dumps(raw, ensure_ascii=False):
            continue
        base = make_case("probe", "title", kind, ident, None, raw)
        if base["want"].get("size") is None:
            continue
        s = base["want"]["size"]
        for b in rng.sample([s + 2, s + 1, s, s - 1, s - 2, s - 7, s - 500, s * 9 // 10, s * 3 // 4, s // 2, s // 3, s // 5, s // 10, 900, 100], 5):
            cases.append(make_case("c%d" % len(cases), "title", kind, ident, None, raw, bytes_=max(b, 1)))
    return cases, rng


def season_case_inputs(rng):
    ident = rng.choice(IDENTS)
    wanted = rng.choice((0, 1, 1, 2, 5, 9, 10, 99, 100, 999))
    main = page_body(rng, "show", ident)
    main.update({"tmdb_id": ident, "kind": "show", "name": "Show " + g.words(rng), "hidden": False})
    if rng.random() < 0.85:
        main["title_id"] = rng.choice((72, 1, 10 ** 15, 5))
    return ident, wanted, main


def build_seasons(rng, cases):
    def add(ident, wanted, raw, **kw):
        cases.append(make_case("c%d" % len(cases), "season", "show", ident, str(wanted), raw, **kw))
        return cases[-1]

    base = "/api/v1/metadata/show/601/seasons/1"
    # Fixtures and every subset of their parts.
    fx = {main_path("show", "601"): FX["show"], base: FX["season"], "/api/v1/titles/72/episodes?season=1&files=1": FX["episodes"]}
    for mask in range(8):
        add("601", 1, {p: b for i, (p, b) in enumerate(fx.items()) if mask >> i & 1})
    for p in fx:
        for status in (404, 400, 500):
            add("601", 1, fx, status={p: status})
    case = add("601", 1, fx)
    case["stale"], case["fetched"] = [base], {base: BASE - 90}
    case["want"] = oracle(case)
    # Mutated fixtures.
    for n in range(500):
        raw = {p: (g.mutate(rng, b, rng.choice((1, 2, 4, 8))) if rng.random() < 0.65 else copy.deepcopy(b)) for p, b in fx.items()}
        main = raw.get(main_path("show", "601"))
        if isinstance(main, dict) and rng.random() < 0.5 and isinstance(main.get("title_id"), int) and main["title_id"] != 72:
            raw["/api/v1/titles/%d/episodes?season=1&files=1" % main["title_id"]] = raw.pop("/api/v1/titles/72/episodes?season=1&files=1", FX["episodes"])
        add("601", 1, raw, rng=rng, status={p: rng.choice((404, 400, 500)) for p in raw if rng.random() < 0.05})
    # Synthetic bodies.
    for n in range(650):
        ident, wanted, main = season_case_inputs(rng)
        raw = {main_path("show", ident): main, "/api/v1/metadata/show/%s/seasons/%d" % (ident, wanted): episodes_body(rng, wanted)}
        title_id = main.get("title_id")
        if type(title_id) is int and 1 <= title_id <= 10 ** 15 and rng.random() < 0.9:
            files = files_body(rng, wanted)
            if rng.random() < 0.5 and isinstance(files, dict) and isinstance(files.get("episodes"), list) and isinstance(raw.get("x"), type(None)):
                for episode in explore.objects(files["episodes"]):
                    if rng.random() < 0.5 and "slots" in episode:
                        pass
            raw["/api/v1/titles/%d/episodes?season=%d&files=1" % (title_id, wanted)] = files
        add(ident, wanted, raw, rng=rng, status={p: rng.choice((404, 400, 500)) for p in raw if rng.random() < 0.05})
    # The same episode numbers in the season and in the files, so that the merge has something to merge.
    for n in range(260):
        ident, wanted, main = season_case_inputs(rng)
        main["title_id"] = rng.choice((72, 5))
        numbers = [rng.choice((i, i, i % 9, rng.randint(0, 300))) for i in range(rng.choice((3, 12, 60, 199, 200, 201)))]
        eps = [{"number": k, "name": "Episode %d" % k, "overview": g.words(rng), "runtime": rng.choice((45, 0, 2001)), "still": g.art(rng, k), "air_day": "2026-01-01"} for k in numbers]
        slots = []
        for k in rng.sample(numbers, min(len(numbers), rng.choice((0, 3, 20)))) + [rng.randint(0, 300)]:
            slots.append(rng.choice(({"season": wanted, "episode": k}, {"tmdb_season": wanted, "tmdb_episode": k, "season": 99, "episode": 99}, {"season": float(wanted), "episode": k},
                                     {"season": wanted + 1, "episode": k}, {"season": wanted, "episode": k, "tmdb_episode": None})))
            slots[-1]["slots"] = [{"state": rng.choice(list(title.STATES)), "file": {"Size": rng.choice((1, 4400000000)), "Quality": {"resolution": rng.choice((720, 1080, 99)),
                                                                                                                                    "source": rng.choice(("WEB-DL", "<b>x</b>", "BluRay"))}}}
                                  for _ in range(rng.choice((1, 1, 2)))]
        raw = {main_path("show", ident): main, "/api/v1/metadata/show/%s/seasons/%d" % (ident, wanted): {"season": wanted, "episodes": eps},
               "/api/v1/titles/%d/episodes?season=%d&files=1" % (main["title_id"], wanted): {"episodes": slots}}
        add(ident, wanted, raw, rng=rng)
    # Hidden shows, shows that are not the show, bad seasons.
    for n in range(80):
        ident, wanted, main = season_case_inputs(rng)
        main = dict(main, **rng.choice(({"hidden": True}, {"hidden": True, "name": ""}, {"kind": "movie"}, {"tmdb_id": "999"}, {"name": ""})))
        raw = {main_path("show", ident): main, "/api/v1/metadata/show/%s/seasons/%d" % (ident, wanted): episodes_body(rng, wanted)}
        add(ident, wanted, raw, rng=rng)
    # The size gate: a season, at and around its size and at each step of the 3/4 ladder.
    for n in range(120):
        ident, wanted, main = season_case_inputs(rng)
        main.update({"title_id": 72})
        total = rng.choice((30, 80, 120, 200, 260))
        eps = [{"number": i, "name": "Episode %d %s" % (i, g.words(rng)), "overview": " ".join(rng.choice(g.WORDS) for _ in range(rng.choice((20, 60, 120)))),
                "runtime": 45, "still": g.art(rng, i), "air_day": "2026-01-01"} for i in range(total)]
        for e in eps:
            e["overview"] = e["overview"].replace(" ", " ").replace(" ", " ")
            e["name"] = e["name"].replace(" ", " ").replace(" ", " ")
        slots = [{"season": wanted, "episode": i, "slots": [{"state": rng.choice(list(title.STATES)), "file": {"Size": 1, "Quality": {"resolution": 1080, "source": "WEB-DL"}}}]}
                 for i in range(0, total, rng.choice((1, 2, 3)))]
        raw = {main_path("show", ident): main, "/api/v1/metadata/show/%s/seasons/%d" % (ident, wanted): {"season": wanted, "episodes": eps},
               "/api/v1/titles/72/episodes?season=%d&files=1" % wanted: {"episodes": slots}}
        if rng.random() < 0.3:
            del raw["/api/v1/titles/72/episodes?season=%d&files=1" % wanted]
        probe = make_case("probe", "season", "show", ident, str(wanted), raw)
        answer = probe["want"].get("answer")
        if not answer:
            continue
        s = probe["want"]["size"]
        empty = g.encoded_size(dict(answer, episodes=[], source="partial"))
        ladder = []
        n_eps = len(answer["episodes"])
        while n_eps:
            ladder.append(g.encoded_size(dict(answer, episodes=answer["episodes"][:n_eps], source="partial")))
            n_eps = n_eps * 3 // 4
        bounds = [s + 1, s, s - 1] + [x for size in ladder[:8] for x in (size, size - 1, size + 1)] + [rng.randint(empty + 1, s) for _ in range(3)]
        for b in rng.sample(bounds, min(len(bounds), 7)):
            cases.append(make_case("c%d" % len(cases), "season", "show", ident, str(wanted), raw, bytes_=max(b, empty + 1)))
    return cases


# ---- routes, labels, primitives --------------------------------------------------------------------------------------------

def route_corpus(rng):
    kinds = ["movie", "show", "film", "", "Movie", "SHOW", "movies", "person", "movie ", " show", "show\n", "mov", "tv", "movie:", "show:movie"]
    digits = ["", "0", "00", "01", "1", "5", "9", "10", "99", "100", "501", "601", "999", "1000", "9999", "123456789012345678", "999999999999999999",
              "1234567890123456789", "000000000000000001", "-1", "+1", "1.0", "1e3", "0x1", "٥", "٥٠١", "１２３", "1 ", " 1", "1\n", "\n1", "1\t", "a", "abc", "1a", "a1", "1,000",
              "1_000", "²", "①", "5\u0000", "5 ", "5/6", "5:6", "5?x", "5#"]
    out = []
    for kind in kinds:
        for ident in digits:
            path = "/tv/v2/title/%s:%s" % (kind, ident)
            out.append({"op": "title", "kind": kind, "ident": ident, "ok": title.target(path) == ("title", (kind, ident))})
    for ident in digits:
        for season in digits:
            path = "/tv/v2/title/show:%s/season/%s" % (ident, season)
            out.append({"op": "season", "ident": ident, "season": season, "ok": title.target(path) == ("season", (ident, season))})
    for n in range(2500):
        alphabet = "0123456789-+.eE xX٥\n\t:_a"
        ident = "".join(rng.choice(alphabet) for _ in range(rng.randint(0, 6)))
        season = "".join(rng.choice(alphabet) for _ in range(rng.randint(0, 4)))
        kind = rng.choice(("movie", "show", "film"))
        out.append({"op": "title", "kind": kind, "ident": ident, "ok": title.target("/tv/v2/title/%s:%s" % (kind, ident)) == ("title", (kind, ident))})
        out.append({"op": "season", "ident": ident, "season": season,
                    "ok": title.target("/tv/v2/title/show:%s/season/%s" % (ident, season)) == ("season", (ident, season))})
    return out


def label_corpus(rng):
    out = []
    for n in range(2500):
        stage = rng.choice(("page", "extras", "more_from", "reviews", "people", "library", "season %d" % rng.randint(0, 999), "files %d" % rng.randint(0, 999), "x y", ""))
        kind = rng.choice(("movie", "show"))
        ident = str(rng.choice((rng.randint(1, 9), rng.randint(1, 10 ** 18), 501)))
        out.append({"stage": stage, "kind": kind, "ident": ident, "label": title.label(stage, kind, ident)})
    return out


def raw_values(rng):
    """JSON texts of values for the primitives: edges, ties, huge numbers, other types."""
    texts = ["null", "true", "false", "0", "-0", "1", "-1", "10", "11", "100", "101", "999", "1000", "2000", "2001", "9999", "10000", "99999", "100000", "1000000000",
             "1000000001", "10000000000000", "1000000000000000", "1000000000000001", "10000000000000000", "10000000000000001", "9007199254740993", "99999999999999999999",
             "-99999999999999999999", "0.0", "-0.0", "1.0", "10.0", "100.0", "1e0", "1e1", "1E2", "1e400", "-1e400", "1e-400", "5e-1", "0.04", "0.05", "0.049999", "0.15", "0.25",
             "0.35", "0.45", "7.25", "7.35", "8.85", "9.96", "10.04", "10.01", "99.95", "100.04", "4.45", '""', '"1"', '"x"', '" "', "[]", "{}", "[1]", '{"a":1}',
             '"2026-11-24"', '"2026-11-24T10:00:00Z"', '"2026-13-45"', '"2026-11-2"', '"２０２６-11-24"', '"٢٠٢٦-11-24"', '"2026/11/24"', '" 2026-11-24"', '"2026-11-24\\n"',
             '"2026-11-2é"', '"é026-11-24"', '"\\ud83d\\ude00026-11-24"', '"0000-00-00"', '"abcd-ef-gh"', '"2026-11-24x"']
    for _ in range(1200):
        r = rng.random()
        if r < 0.3:
            texts.append(str(rng.randint(-5, 12000)))
        elif r < 0.55:
            texts.append(repr(round(rng.uniform(0, 101), rng.choice((1, 2, 3)))))
        elif r < 0.7:
            texts.append("%d.%d5" % (rng.randint(0, 100), rng.randint(0, 9)))
        elif r < 0.8:
            texts.append(str(rng.randint(10 ** 14, 10 ** 17)))
        elif r < 0.9:
            texts.append("%d%s%d" % (rng.randint(1, 99), rng.choice(("e1", "E-1", "e0", "e2", "e-2")), rng.randint(0, 9)))
        else:
            texts.append(json.dumps("%04d-%02d-%02d%s" % (rng.randint(0, 9999), rng.randint(0, 99), rng.randint(0, 99), rng.choice(("", "T00:00", "x", " ", "é")))))
    return texts


def primitives(texts):
    out = []
    for text in texts:
        value = json.loads(text)
        row = {"raw": text, "whole110": title.whole(value, 1, 10), "whole09999": title.whole(value, 0, 9999), "whole1e15": title.whole(value, 1, 10 ** 15),
               "number10": title.number(value, 10), "number100": title.number(value, 100), "day": title.day(value)}
        out.append(row)
    return out


def main():
    rng = random.Random(20260723)
    cases, rng2 = build()
    cases = build_seasons(rng2, cases)
    texts = raw_values(rng)
    golden = {"cases": cases, "routes": route_corpus(rng), "labels": label_corpus(rng), "primitives": primitives(texts)}
    if "--case" in sys.argv:
        n = int(sys.argv[sys.argv.index("--case") + 1])
        case = golden["cases"][n]
        print(json.dumps({k: v for k, v in case.items() if k != "want"}, indent=1)[:6000])
        print(json.dumps(case["want"].get("answer"), indent=1, ensure_ascii=False)[:6000])
        print({k: v for k, v in case["want"].items() if k != "answer"})
        return
    errors = [c["name"] for c in cases if str(c["want"]["result"]).startswith("error")]
    results, sources = {}, {}
    for c in cases:
        r = c["want"]["result"]
        key = r if r == "missing" or r.startswith("rejected") else "answer"
        results[(c["op"], key)] = results.get((c["op"], key), 0) + 1
        if c["want"]["source"]:
            sources[(c["op"], c["want"]["source"])] = sources.get((c["op"], c["want"]["source"]), 0) + 1
    for c in cases:
        c["want"].pop("answer", None)
    # Bodies are kept once: the size-gate cases reuse one input at many limits.
    bodies, index = [], {}
    for c in cases:
        for path, body in list(c["raw"].items()):
            key = json.dumps(body, sort_keys=True, ensure_ascii=True)
            if key not in index:
                index[key] = len(bodies)
                bodies.append(body)
            c["raw"][path] = index[key]
    golden["bodies"] = bodies
    g.write_gz(os.path.join(HERE, "golden.json.gz"), golden)
    print("cases:", len(cases), "bodies:", len(bodies), "oracle errors:", len(errors), errors[:10])
    print("results:", sorted(results.items()))
    print("sources:", sorted(sources.items()))
    print("routes:", len(golden["routes"]), "labels:", len(golden["labels"]), "primitives:", len(golden["primitives"]))


if __name__ == "__main__":
    main()
