import json
import socket
import threading
import time
import unittest
from unittest import mock

from support import POPULAR, TRENDING, FakeUpstream, ProxyCase, catalog


class ConcurrencyTest(ProxyCase):
    def setUp(self):
        self.fake = FakeUpstream(self)
        catalog(self.fake)
        self.age = 0

    def home(self):
        status, _, body = self.request("/tv/v1/home")
        return status, json.loads(body)

    def test_each_upstream_call_gets_five_seconds_inside_the_tv_budget(self):
        self.assertEqual(self.start(self.fake.url).catalog.timeout, 5.0)

    def test_both_calls_are_in_flight_together(self):
        barrier = threading.Barrier(2)
        for path in (TRENDING, POPULAR):
            # Passes only if the other request arrives while this one is unanswered.
            self.fake.routes[path]["before"] = lambda: barrier.wait(timeout=1)
        self.start(self.fake.url)
        status, body = self.home()
        self.assertEqual((status, body.get("source")), (200, "live"))

    def test_row_order_and_featured_do_not_depend_on_which_answers_first(self):
        popular_sent = threading.Event()
        self.fake.routes[TRENDING]["before"] = lambda: self.assertTrue(popular_sent.wait(timeout=1))
        self.fake.routes[POPULAR]["after"] = popular_sent.set
        self.fake.routes[POPULAR]["json"] = {"items": [
            {"tmdb_id": "1001", "kind": "movie", "name": "Popular's copy"}]}
        self.start(self.fake.url)
        body = self.home()[1]
        self.assertEqual([row["id"] for row in body["rows"]], ["trending", "popular"])
        self.assertEqual(body["featured"]["title"], "The Last Lighthouse")
        self.assertEqual(body["rows"][1]["items"], [body["featured"]])

    def stall_lookups(self):
        """Name resolution that hangs: no socket timeout covers it."""
        release = threading.Event()
        real = socket.getaddrinfo

        def lookup(host, *args, **kwargs):
            if host == "stall.test":
                release.wait(timeout=3)
                raise socket.gaierror("stalled")
            return real(host, *args, **kwargs)

        patcher = mock.patch("socket.getaddrinfo", lookup)
        patcher.start()
        self.addCleanup(patcher.stop)
        self.addCleanup(release.set)

    def test_one_deadline_covers_both_calls_even_before_connecting(self):
        self.stall_lookups()
        self.start("http://stall.test", timeout=0.3)
        started = time.monotonic()
        with self.assertLogs("holyarrs-tv-proxy") as logs:
            self.assertEqual(self.home()[0], 503)
        # One shared 0.3 s deadline, not one per call and not the 3 s stall.
        self.assertLess(time.monotonic() - started, 0.55)
        for row in ("trending", "popular"):
            self.assertIn("upstream %s: timeout" % row, "\n".join(logs.output))

    def test_deadline_serves_the_last_good_rows_as_stale(self):
        server = self.start(self.fake.url, timeout=0.3, clock=lambda: self.age)
        self.home()
        self.age = 200
        self.stall_lookups()
        server.catalog.upstream = "http://stall.test"
        with self.assertLogs("holyarrs-tv-proxy"):
            status, body = self.home()
        self.assertEqual((status, body["source"], len(body["rows"])), (200, "stale", 2))

    def test_one_slow_call_leaves_a_partial_answer(self):
        self.fake.routes[TRENDING]["delay"] = 0.8
        self.start(self.fake.url, timeout=0.3)
        with self.assertLogs("holyarrs-tv-proxy"):
            body = self.home()[1]
        self.assertEqual((body["source"], [row["id"] for row in body["rows"]]), ("partial", ["popular"]))


if __name__ == "__main__":
    unittest.main()
