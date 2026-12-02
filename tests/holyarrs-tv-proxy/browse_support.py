"""A fake HolyArrs category and genre browse (generic fixtures) and a proxy under test."""
import copy
import json
import os

from support import FakeUpstream, ProxyCase

START = 1768478400  # 2026-01-15T12:00:00Z
CAT = "/api/v1/explore/browse/category?type=movies&id=example-set"
GENRE = "/api/v1/explore/genre?type=movies&genre=28"
BROWSE_CAT = "/tv/v2/browse?type=movies&cat=example-set"
BROWSE_GENRE = "/tv/v2/browse?type=movies&genre=28"
NULL = [("Origin", "null")]


def fixture(name):
    with open(os.path.join(os.path.dirname(__file__), "browse", name + ".json")) as handle:
        return json.load(handle)


def category_path(kind="movies", ident="example-set"):
    return "/api/v1/explore/browse/category?type=%s&id=%s" % (kind, ident)


def genre_path(kind="movies", number=28):
    return "/api/v1/explore/genre?type=%s&genre=%s" % (kind, number)


def many(count, first=1000):
    """count distinct upstream items copied from the fixture's first."""
    sample = fixture("category")["items"][0]
    out = []
    for n in range(count):
        value = copy.deepcopy(sample)
        value["tmdb_id"] = str(first + n)
        value["name"] = "Example Many %d" % (first + n)
        out.append(value)
    return out


class BrowseCase(ProxyCase):
    def setUp(self):
        self.fake = FakeUpstream(self)
        self.fake.routes[CAT] = {"json": fixture("category")}
        self.fake.routes[GENRE] = {"json": fixture("genre")}
        self.age = 0

    def boot(self, **options):
        options.setdefault("now", lambda: START + self.age)
        options.setdefault("clock", lambda: 500.0 + self.age)
        return self.start(self.fake.url, **options)

    def get(self, path, **request):
        status, headers, body = self.request(path, **request)
        return status, json.loads(body)

    def browse(self, path=BROWSE_CAT):
        status, body = self.get(path)
        self.assertEqual(status, 200, body)
        return body

    def asked(self):
        return sorted(path for path, _ in self.fake.requests)
