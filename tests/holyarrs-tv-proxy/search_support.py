"""A fake HolyArrs title and show lookup (generic fixtures) and a proxy under test."""
import json
import os
from urllib.parse import quote

from support import FakeUpstream, ProxyCase

LOG = "holyarrs-tv-proxy"
TERM = "example harbor"
START = 1768478400  # 2026-01-15T12:00:00Z
NULL = [("Origin", "null")]


def fixture(name):
    with open(os.path.join(os.path.dirname(__file__), "lookups", name + ".json")) as handle:
        return json.load(handle)


def movie_path(term=TERM):
    return "/api/v1/titles/lookup?term=" + quote(term, safe="")


def show_path(term=TERM):
    return "/api/v1/shows/lookup?term=" + quote(term, safe="")


def search_path(kind="all", term=TERM):
    return "/tv/v2/search?type=%s&q=%s" % (kind, quote(term, safe="!~*'()"))


class SearchCase(ProxyCase):
    def setUp(self):
        self.fake = FakeUpstream(self)
        self.serve_term(TERM)
        self.age = 0

    def serve_term(self, term, movies=None, shows=None):
        self.fake.routes[movie_path(term)] = {"json": fixture("movies") if movies is None else movies}
        self.fake.routes[show_path(term)] = {"json": fixture("shows") if shows is None else shows}

    def boot(self, **options):
        options.setdefault("now", lambda: START + self.age)
        options.setdefault("clock", lambda: 500.0 + self.age)
        server = self.start(self.fake.url, **options)
        # Room for tests that are not about the limit.
        import search
        server.search.bucket = search.Bucket(1000, 1000, server.search.bucket.clock)
        return server

    def get(self, path, **request):
        status, headers, body = self.request(path, **request)
        return status, json.loads(body)

    def found(self, kind="all", term=TERM):
        status, body = self.get(search_path(kind, term))
        self.assertEqual(status, 200, body)
        return body

    def asked(self):
        return sorted(path for path, _ in self.fake.requests)
