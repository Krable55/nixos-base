import json
import os
import unittest

from support import HOME, KEY, POPULAR, TMDB, TRENDING, FakeUpstream, ProxyCase, catalog, item

LIGHTHOUSE = {"id": "movie:1001", "title": "The Last Lighthouse", "summary": "A signal.", "kind": "movie",
              "year": 2024, "poster": "/img/t/w342/abc_1.jpg", "backdrop": "/img/t/w1280/def-2.jpg"}
FREIGHT = {"id": "show:2001", "title": "Night Freight", "summary": "", "kind": "show"}


class HomeTest(ProxyCase):
    def setUp(self):
        self.fake = FakeUpstream(self)
        catalog(self.fake)
        self.start(self.fake.url, now=lambda: 1768478400)  # 2026-01-15T12:00:00Z

    def home(self, **kwargs):
        status, headers, body = self.request("/tv/v1/home", **kwargs)
        return status, headers, json.loads(body)

    def test_normalizes_trending_and_popular(self):
        status, headers, body = self.home()
        self.assertEqual((status, headers["Content-Type"]), (200, "application/json; charset=utf-8"))
        self.assertEqual(body, {
            "schema_version": 1, "generated_at": "2026-01-15T12:00:00Z", "source": "live", "featured": LIGHTHOUSE,
            "rows": [
                {"id": "trending", "heading": "Trending", "items": [LIGHTHOUSE, FREIGHT]},
                {"id": "popular", "heading": "Popular", "items": [FREIGHT]},
            ]})
        fixture_path = os.path.join(os.path.dirname(__file__), "home.v1.fixture.json")
        with open(fixture_path) as handle:
            fixture = json.load(handle)
        self.assertEqual(set(body), set(fixture))
        self.assertEqual([(r["id"], r["heading"]) for r in body["rows"]],
                         [(r["id"], r["heading"]) for r in fixture["rows"][:2]])

    def test_upstream_requests_are_built_from_scratch(self):
        self.home(headers=[("Cookie", "c=1"), ("Authorization", "Bearer x"), ("X-Api-Key", "client")])
        self.assertEqual(sorted(path for path, _ in self.fake.requests), sorted([TRENDING, POPULAR]))
        for _, headers in self.fake.requests:
            self.assertEqual(headers, {"host": self.fake.url[7:], "x-api-key": KEY,
                                       "accept": "application/json", "user-agent": "holyarrs-tv-proxy/1"})

    def test_home_is_never_requested_and_no_library_id_appears(self):
        self.fake.routes[TRENDING]["json"]["items"][0]["title_id"] = 7
        _, _, body = self.home()
        self.assertNotIn(HOME, [path for path, _ in self.fake.requests])
        self.assertNotIn("library:", json.dumps(body))
        self.assertNotIn("recently_added", json.dumps(body))

    def test_hostile_fields_are_cleaned_or_dropped(self):
        bad_art = ["https://evil.test/t/p/w342/abc.jpg", TMDB + "w1/abc.jpg", TMDB + "w342/../x.jpg",
                   TMDB + "w342/abc.svg", "/api/v1/artwork/..%2Fsecret.jpg", "/api/v1/artwork/.hidden.jpg",
                   "/api/v1/albums/1/cover", TMDB + "w342/abc.jpg?x=1", 5]
        items = [item(i + 1, "t%d" % i, poster=art, year=1800) for i, art in enumerate(bad_art)]
        items += [item("x1", "bad id"), item(50, "  "), item(51, "p", "person"), "junk",
                  item(52, "\U0001F600" * 150, overview="a\x00b\ud800" + "z" * 1200, year=True)]
        items += [item(1, "duplicate")] + [item(i, "n") for i in range(100, 130)]
        self.fake.routes[TRENDING] = {"json": {"items": items}}
        row = self.home()[2]["rows"][0]["items"]
        self.assertEqual(len(row), 20)
        for title in row[:9]:
            self.assertEqual(set(title), {"id", "title", "summary", "kind"})
        long = row[9]
        self.assertEqual(long["id"], "movie:52")
        self.assertEqual(len(long["title"].encode("utf-16-le")), 400)
        self.assertEqual(long["summary"], "a b" + "z" * 997)
        self.assertNotIn("year", long)
        self.assertEqual(len({t["id"] for t in row}), 20)

    def test_one_id_has_identical_fields_everywhere(self):
        self.fake.routes[POPULAR] = {"json": {"items": [item(1001, "Different name")]}}
        self.assertEqual(self.home()[2]["rows"][1]["items"], [LIGHTHOUSE])


if __name__ == "__main__":
    unittest.main()
