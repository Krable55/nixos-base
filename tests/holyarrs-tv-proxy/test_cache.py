import json
import unittest

from support import POPULAR, TRENDING, FakeUpstream, ProxyCase, catalog

START = 1768478400  # 2026-01-15T12:00:00Z


class CacheTest(ProxyCase):
    def setUp(self):
        self.fake = FakeUpstream(self)
        catalog(self.fake)
        self.age = 0
        self.start(self.fake.url, now=lambda: START + self.age, clock=lambda: 500.0 + self.age)

    def home(self, age=0):
        self.age = age
        self.fake.requests.clear()
        status, _, body = self.request("/tv/v1/home")
        return status, json.loads(body)

    def summary(self, age=0):
        status, body = self.home(age)
        self.assertEqual(status, 200)
        return body["source"], [row["id"] for row in body["rows"]], body["generated_at"]

    def break_upstream(self, *paths, status=500):
        for path in paths or (TRENDING, POPULAR):
            self.fake.routes[path] = {"status": status}

    ALL = ["trending", "popular"]

    def test_fresh_for_120_seconds(self):
        first = self.home()[1]
        self.break_upstream()
        self.assertEqual(self.home(119)[1], first)
        self.assertEqual(self.fake.requests, [])
        catalog(self.fake)
        self.assertEqual(self.summary(120), ("live", self.ALL, "2026-01-15T12:02:00Z"))
        self.assertEqual(len(self.fake.requests), 2)

    def test_stale_for_24_hours_then_gone(self):
        self.home()
        self.break_upstream()
        with self.assertLogs("holyarrs-tv-proxy"):
            self.assertEqual(self.summary(120), ("stale", self.ALL, "2026-01-15T12:00:00Z"))
            self.assertEqual(self.summary(86400)[0], "stale")
            self.assertEqual(self.home(86401)[0], 503)

    def test_partial_when_only_some_calls_work(self):
        self.break_upstream(POPULAR)
        with self.assertLogs("holyarrs-tv-proxy"):
            self.assertEqual(self.summary()[:2], ("partial", ["trending"]))
        catalog(self.fake)
        self.assertEqual(self.summary(1)[:2], ("live", self.ALL))
        self.assertEqual([path for path, _ in self.fake.requests], [POPULAR])

    def test_each_row_keeps_its_own_last_good_answer(self):
        self.home()
        self.break_upstream(POPULAR)
        with self.assertLogs("holyarrs-tv-proxy"):
            self.assertEqual(self.summary(200), ("stale", self.ALL, "2026-01-15T12:00:00Z"))

    def test_an_answer_with_no_usable_title_keeps_the_last_good_row(self):
        self.home()
        self.fake.routes[TRENDING] = {"json": {"items": [{"renamed": "shape"}]}}
        with self.assertLogs("holyarrs-tv-proxy"):
            self.assertEqual(self.summary(200), ("stale", self.ALL, "2026-01-15T12:00:00Z"))

    def test_stale_wins_over_partial(self):
        self.break_upstream(POPULAR)
        with self.assertLogs("holyarrs-tv-proxy"):
            self.home()
            self.break_upstream()
            self.assertEqual(self.summary(200)[:2], ("stale", ["trending"]))

    def test_an_empty_required_row_is_partial(self):
        self.fake.routes[TRENDING] = {"json": {"items": []}}
        self.assertEqual(self.summary(200)[:2], ("partial", ["popular"]))

    def test_no_usable_row_is_unavailable(self):
        for path in (TRENDING, POPULAR):
            self.fake.routes[path] = {"json": {"items": []}}
        self.assertEqual(self.home()[0], 503)

    def test_refused_key_drops_cached_rows(self):
        for status in (401, 403):
            catalog(self.fake)
            self.home(0)
            self.break_upstream(status=status)
            with self.assertLogs("holyarrs-tv-proxy"):
                self.assertEqual(self.home(200)[0], 503)
                self.break_upstream()
                self.assertEqual(self.home(201)[0], 503)


if __name__ == "__main__":
    unittest.main()
