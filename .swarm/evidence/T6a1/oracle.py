"""Python oracle for internal/catalog: replays seeded scenarios through the UNCHANGED Python proxy
(make_server's Catalog partitions, Explore, NewPopular, Search, Titles, Downloads) with a scripted
fetch and injected clocks, and writes what each request answered.

Only in-memory names are replaced in this process: proxy.fetch (the scripted HolyArrs) and
time.monotonic (the injected clock, also the catalogs' `clock`). No file is changed.

usage: python3 -I oracle.py SEED SCENARIOS OUT.json.gz
"""
import gzip
import json
import logging
import os
import random
import re
import sys
import tempfile
import threading
import time

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", "..", "..", "..", ".."))
PKG = os.path.join(REPO, "packages", "holyarrs-tv-proxy")
VIEWS = os.path.join(REPO, "packages", "holyarrs-tv-proxy-go", "internal", "views", "testdata")
sys.path.insert(0, PKG)
import proxy  # noqa: E402
import explore  # noqa: E402
import newpop  # noqa: E402
import search  # noqa: E402
import title as titles  # noqa: E402

MONO0 = 1000.0
START = 1768478400  # 2026-01-15T12:00:00Z: the Go test's epoch at Mono 1000 s
CLOCK = {"mono": MONO0}
time.monotonic = lambda: CLOCK["mono"]


def fx(rel, **set_):
    with open(os.path.join(VIEWS, rel)) as f:
        v = json.load(f)
    v.update(set_)
    return json.dumps(v)


def cat_body(name):
    return json.dumps({"name": name, "items": [{"tmdb_id": "7", "kind": "movie", "name": "First", "overview": "one"},
                                                {"tmdb_id": "8", "kind": "movie", "name": "Second", "year": 1999}]})


def v1_body(*ids):
    return json.dumps({"items": [{"tmdb_id": str(i), "kind": "movie", "name": "Movie %d" % i, "overview": "o",
                                  "backdrop": "/api/v1/artwork/b%d.jpg" % i} for i in ids]})


def lookup(key, *names):
    return json.dumps({key: [{"ids": {"tmdb": 100 + n}, "name": name, "overview": "o", "year": 2001}
                             for n, name in enumerate(names)]})


PEOPLE = json.dumps({"people": [{"id": "31", "name": "Tom Hanks", "department": "Acting", "note": "3 titles"},
                                {"id": "32", "name": "Tom Other"}]})

# path -> [good body, variants...]
GOOD = {
    "/api/v1/explore/head?type=all&region=US": [fx("home/head.json", type="all"),
                                                fx("home/head.json", type="all", building=True)],
    "/api/v1/explore/strip?type=all": [fx("home/strip.json")],
    "/api/v1/explore/service-top?type=all&region=US": [fx("home/service-top.json")],
    "/api/v1/discover?row=trending": [v1_body(1, 2), json.dumps({"items": []})],
    "/api/v1/discover?row=popular": [v1_body(2, 3), json.dumps({"items": [{"kind": "clip"}]})],
    "/api/v1/explore/browse/category?type=movies&id=action": [cat_body("Action"), cat_body("Action Two")],
    "/api/v1/explore/genre?type=shows&genre=18": [fx("browse/genre.json")],
    "/api/v1/explore/browse?type=movies": [fx("browse/index.json"), fx("browse/index.json", partial=True)],
    "/api/v1/explore/browse/section?type=movies&section=moods": [
        fx("browse/section.json", section="moods"), json.dumps({"building": True, "tiles": []})],
    "/api/v1/explore/browse/section?type=movies&section=genres": [fx("browse/section.json")],
    "/api/v1/explore/new?type=all&page=0": [fx("new/page0.json"), fx("new/page0.json", building=True),
                                            fx("new/page0.json", hero=[])],
    "/api/v1/explore/new?type=all&page=1": [fx("new/page1.json"), fx("new/page1.json", building=True)],
    "/api/v1/downloads/view?limit=100&outside_limit=1": [fx("downloads/view_mixed.json"),
                                                         fx("downloads/view_active.json")],
    "/api/v1/titles?brief=1": [fx("downloads/titles_mixed.json")],
    "/api/v1/downloads/clients": [fx("downloads/clients.json"), fx("downloads/clients_zero.json")],
    "/api/v1/titles/lookup?term=ab": [lookup("movies", "Ab", "Abc"), lookup("movies")],
    "/api/v1/shows/lookup?term=ab": [lookup("shows", "Ab Show"), json.dumps({"shows": None})],
    "/api/v1/people/search?q=tom": [PEOPLE],
    "/api/v1/people/shelves/library": [PEOPLE, json.dumps({"people": []})],
    "/api/v1/metadata/movie/501?region=US": [fx("title/movie.json"), fx("title/movie.json", hidden=True)],
    "/api/v1/extras/movie/501": [fx("title/extras.json")],
    "/api/v1/metadata/movie/501/more-from": [fx("title/more_from.json")],
    "/api/v1/metadata/movie/501/reviews": [fx("title/reviews.json")],
    "/api/v1/people/1?role=actor&sort=popular&page_size=24&page=1": [fx("title/people.json")],
    "/api/v1/titles/71": [fx("title/library_movie.json")],
    "/api/v1/metadata/show/601?region=US": [fx("title/show.json")],
    "/api/v1/extras/show/601": [fx("title/extras.json")],
    "/api/v1/metadata/show/601/more-from": [fx("title/more_from.json")],
    "/api/v1/metadata/show/601/reviews": [fx("title/reviews.json")],
    "/api/v1/titles/72": [fx("title/library_show.json")],
    "/api/v1/metadata/show/601/seasons/1": [fx("title/season.json")],
    "/api/v1/titles/72/episodes?season=1&files=1": [fx("title/episodes.json")],
}
for n in range(7):
    GOOD["/api/v1/explore/tail?type=all&region=US&page=%d" % n] = [fx("home/tail.json", page=n),
                                                                   fx("home/tail.json", page=n, more=False)]

TARGETS = [
    "/tv/v2/home?type=all", "/tv/v2/home/rows?type=all&page=1", "/tv/v2/home/rows?type=all&page=3", "/tv/v1/home",
    "/tv/v2/browse?type=movies&cat=action", "/tv/v2/browse?type=shows&genre=18",
    "/tv/v2/browse/section?type=movies&section=moods", "/tv/v2/browse/section?type=movies&section=genres",
    "/tv/v2/new?type=all", "/tv/v2/new/rows?type=all&page=1", "/tv/v2/downloads?type=all",
    "/tv/v2/downloads?type=movies", "/tv/v2/search?type=movies&q=ab", "/tv/v2/search?type=all&q=ab",
    "/tv/v2/search?type=shows&q=ab", "/tv/v2/search?type=people&q=tom", "/tv/v2/search?type=people",
    "/tv/v2/search?type=movies&q=%FF%FE", "/tv/v2/title/movie:501", "/tv/v2/title/show:601",
    "/tv/v2/title/show:601/season/1",
]
STATUSES = [400, 401, 403, 404, 409, 429, 500, 502]
ADVANCES = [0.5, 1, 4.9, 5, 60, 119.9, 120, 121, 299, 301, 3599, 3601, 86399, 86401]


class Rec(logging.Handler):
    def __init__(self):
        super().__init__()
        self.lines = []

    def emit(self, record):
        self.lines.append("%s %s" % (record.levelname, record.getMessage()))


REC = Rec()
LOGGER = logging.getLogger("holyarrs-tv-proxy")
LOGGER.addHandler(REC)
LOGGER.setLevel(logging.INFO)
LOGGER.propagate = False
DIGEST = re.compile(r"\b[0-9a-f]{16}\b")


class Up:
    def __init__(self):
        self.replies, self.calls, self.lock = {}, [], threading.Lock()

    def fetch(self, upstream, path, key, *, cap=proxy.JSON_CAP, accept="application/json", timeout=proxy.TIMEOUT):
        with self.lock:
            self.calls.append(path)
            status, body = self.replies.get(path, (404, ""))
        if status != 200:
            raise proxy.UpstreamError(proxy.STATUS_KINDS.get(status, "unavailable"), status)
        return {}, body.encode()


def answer(server, path):
    """Handler.route's dispatch for the JSON views, as written in proxy.py."""
    no_store = False
    try:
        found = proxy.routed(path)
        if found:
            view, arguments = found
            if view == "downloads":
                got = server.downloads.answer(*arguments)
                return (503, None, False) if got is None else (200, got, False)
            if view == "search":
                try:
                    return 200, server.search.answer(*arguments), False
                except search.Rejected as error:
                    return error.status, None, False
            owner = server.newpop if view in newpop.VIEWS else server.explore
            try:
                got = getattr(owner, view)(*arguments)
            except explore.Missing:
                return 404, None, False
            if got is None:
                return 503, None, False
            if view in newpop.VIEWS and not newpop.NewPopular.kept(got):
                no_store = True
            return 200, got, no_store
        found = titles.target(path)
        if found:
            try:
                return 200, getattr(server.titles, found[0])(*found[1]), False
            except explore.Missing:
                return 404, None, False
            except search.Rejected as error:
                return error.status, None, False
        if path == "/tv/v1/home":
            try:
                return 200, server.catalog.home(), False
            except proxy.UpstreamError:
                return 503, None, False
    except Exception as error:  # Handler.do_GET
        LOGGER.error("internal error: %s", type(error).__name__)
        return 500, None, False
    raise AssertionError("not a view: " + path)


def settle(server):
    """Wait until no flight of any catalog is left: calls of flights that outlive the answer (one part
    failed first) belong to this request."""
    catalogs = [server.catalog, server.browses, server.searches, server.shelves, server.pages,
                server.downloads_live, server.downloads_slow]
    deadline = time.perf_counter() + 10
    while any(c.flights for c in catalogs):
        if time.perf_counter() > deadline:
            raise AssertionError("flights never finished")
        time.sleep(0.001)


def tokens(bucket):
    now = bucket.clock()
    return min(float(bucket.capacity), bucket.tokens + max(0.0, now - bucket.stamp) * bucket.rate)


def racy(server, path):
    """A request whose concurrent part fetches compete for the last tokens: which part gets one is a
    thread race in both proxies, so the scenario stops before it."""
    if path == "/tv/v2/search?type=all&q=ab":
        t = tokens(server.search.bucket)
        return 1 <= t < 2
    if path.startswith("/tv/v2/title/"):
        t = tokens(server.titles.bucket)
        return 1 <= t < 6
    return False


def scenario(rnd, tmp):
    CLOCK["mono"] = MONO0
    up = Up()
    proxy.fetch = up.fetch
    server = proxy.make_server(("127.0.0.1", 0), "http://holyarrs.test", environ={"CREDENTIALS_DIRECTORY": tmp},
                               now=lambda: START + (CLOCK["mono"] - MONO0), clock=lambda: CLOCK["mono"])
    steps = []
    try:
        for path, bodies in GOOD.items():
            up.replies[path] = (200, bodies[0])
            steps.append({"op": "set", "path": path, "status": 200, "body": bodies[0]})
        hostile = rnd.random() < 0.4  # mostly failures, small clock steps, limited views
        if hostile:
            limited = [t for t in TARGETS if "/search" in t or "/title/" in t]
            hot = rnd.sample(limited, rnd.randint(2, 5)) + rnd.sample(TARGETS, 1)
        else:
            hot = rnd.sample(TARGETS, rnd.randint(2, 6))  # a scenario dwells on a few views
        for _ in range(rnd.randint(4, 40 if hostile else 24)):
            k = rnd.random()
            if k < 0.55:
                path = rnd.choice(hot if rnd.random() < 0.8 else TARGETS)
                if racy(server, path):
                    break
                REC.lines.clear()
                with up.lock:
                    before = len(up.calls)
                status, body, no_store = answer(server, path)
                settle(server)
                with up.lock:
                    calls = sorted(up.calls[before:])
                logs = sorted(DIGEST.sub("H", line) for line in REC.lines)
                steps.append({"op": "ask", "target": path, "status": status, "no_store": no_store,
                              "body": None if body is None else json.loads(explore.encode(body)),
                              "calls": calls, "logs": logs})
            elif k < 0.85:
                path = rnd.choice(list(GOOD))
                j = rnd.random()
                if hostile:
                    j = 0.2 + 0.8 * j  # rarely a good body
                if j < 0.35:
                    status, body = 200, rnd.choice(GOOD[path])
                elif j < 0.45:
                    status, body = 200, rnd.choice(["nope", "{}", "[]", "null", GOOD[path][0] + " {}"])
                else:
                    status, body = rnd.choice(STATUSES), ""
                up.replies[path] = (status, body)
                steps.append({"op": "set", "path": path, "status": status, "body": body})
            else:
                d = rnd.choice([0.1, 0.17, 0.5, 0.67, 1, 4.9] if hostile else ADVANCES)
                CLOCK["mono"] += d
                steps.append({"op": "advance", "seconds": d})
    finally:
        server.server_close()
    return steps


def main():
    seed, count, out = int(sys.argv[1]), int(sys.argv[2]), sys.argv[3]
    rnd = random.Random(seed)
    tmp = tempfile.mkdtemp()
    scenarios = [scenario(rnd, tmp) for _ in range(count)]
    asks = sum(1 for s in scenarios for st in s if st["op"] == "ask")
    statuses = {}
    for s in scenarios:
        for st in s:
            if st["op"] == "ask":
                statuses[st["status"]] = statuses.get(st["status"], 0) + 1
    with gzip.open(out, "wt") as f:
        json.dump({"seed": seed, "python": sys.version.split()[0], "scenarios": scenarios}, f)
    print("seed %d: %d scenarios, %d asks, statuses %s" % (seed, count, asks, dict(sorted(statuses.items()))))


if __name__ == "__main__":
    main()
