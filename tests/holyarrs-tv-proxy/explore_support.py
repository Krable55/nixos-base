"""A fake HolyArrs Explore (generic fixtures) and a proxy under test."""
import copy
import json
import os

import downloads_support
import title_support
from support import FakeUpstream, ProxyCase

HEAD = "/api/v1/explore/head?type=shows&region=US"
TAIL = "/api/v1/explore/tail?type=shows&region=US&page=0"
STRIP = "/api/v1/explore/strip?type=shows"
TOP = "/api/v1/explore/service-top?type=shows&region=US"
PARTS = {HEAD: "head", TAIL: "tail", STRIP: "strip", TOP: "service-top"}
HOME2 = "/tv/v2/home?type=shows"
START = 1768478400  # 2026-01-15T12:00:00Z


def fixture(name):
    with open(os.path.join(os.path.dirname(__file__), "explore", name + ".json")) as handle:
        return json.load(handle)


def probe_routes(fake):
    """What the runtime check asks for: the home.v2 calls for type=all."""
    for path, name in PARTS.items():
        fake.routes[path.replace("type=shows", "type=all")] = {"json": fixture(name)}
    # Page 1 of the TV needs rows past the first tail page; this one ends the tail.
    last = dict(fixture("tail"), page=1, more=False)
    fake.routes[tail_path(1, "all")] = {"json": last}
    # The browse probe's genre.
    with open(os.path.join(os.path.dirname(__file__), "browse", "genre.json")) as handle:
        fake.routes["/api/v1/explore/genre?type=movies&genre=28"] = {"json": json.load(handle)}
    # The sections probe: the index and the first section, for type=all.
    for route, name in (("/api/v1/explore/browse?type=all", "index"),
                        ("/api/v1/explore/browse/section?type=all&section=genres", "section")):
        with open(os.path.join(os.path.dirname(__file__), "browse", name + ".json")) as handle:
            fake.routes[route] = {"json": json.load(handle)}
    # The new.v2 probe: page 0 and the page after it, for type=all.
    for number in (0, 1):
        with open(os.path.join(os.path.dirname(__file__), "new", "page%d.json" % number)) as handle:
            fake.routes["/api/v1/explore/new?type=all&page=%d" % number] = {"json": json.load(handle)}
    # The title.v2 probe: one movie, one show and its first season.
    for path, value in title_support.routes().items():
        value = json.loads(json.dumps(value).replace('"tmdb_id": "501"', '"tmdb_id": "603"')
                           .replace('"tmdb_id": "601"', '"tmdb_id": "1399"'))
        path = path.replace("movie/501", "movie/603").replace("show/601", "show/1399")
        fake.routes[path] = {"json": value}
    # The search probe's two-letter term.
    fake.routes["/api/v1/titles/lookup?term=ab"] = {"json": {"movies": []}}
    fake.routes["/api/v1/shows/lookup?term=ab"] = {"json": {"shows": []}}
    fake.routes["/api/v1/people/search?q=ab"] = {"json": {"people": []}}
    # The downloads.v2 probe: every group, with the private values a manager's view carries.
    rows = downloads_support.scenario("mixed")
    fake.routes[downloads_support.VIEW] = {"json": downloads_support.view(rows)}
    fake.routes[downloads_support.TITLES] = {"json": downloads_support.titles(rows)}
    fake.routes[downloads_support.CLIENTS] = {"json": downloads_support.clients()}


def tail_path(number, kind="shows"):
    return "/api/v1/explore/tail?type=%s&region=US&page=%d" % (kind, number)


class ExploreCase(ProxyCase):
    def setUp(self):
        self.fake = FakeUpstream(self)
        self.upstream = {path: fixture(name) for path, name in PARTS.items()}
        for path, value in self.upstream.items():
            self.fake.routes[path] = {"json": value}
        self.age = 0

    def boot(self, **options):
        options.setdefault("now", lambda: START + self.age)
        options.setdefault("clock", lambda: 500.0 + self.age)
        return self.start(self.fake.url, **options)

    def get(self, path=HOME2, **request):
        status, headers, body = self.request(path, **request)
        return status, json.loads(body)

    def home(self, path=HOME2):
        status, body = self.get(path)
        self.assertEqual(status, 200, body)
        return body

    def asked(self):
        return sorted(path for path, _ in self.fake.requests)

    def items(self, prefix, count):
        """count distinct upstream items, copied from the first head item."""
        sample = fixture("head")["head"][0]["items"][0]
        out = []
        for n in range(count):
            value = copy.deepcopy(sample)
            value["tmdb_id"] = str(prefix * 1000 + n + 1)
            out.append(value)
        return out
