"""The shared cache: one call per key in flight, at most 512 entries, stale if it fails."""
import threading
import time
import unittest

from explore_support import HEAD, HOME2, PARTS, fixture
from support import FakeUpstream, ProxyCase

import proxy

LOG = "holyarrs-tv-proxy"


class CacheCase(unittest.TestCase):
    def setUp(self):
        self.age = 0
        self.catalog = proxy.Catalog("http://127.0.0.1:9", {}, lambda: 1000 + self.age, lambda: 500.0 + self.age, 1.0)
        self.calls = []

    def call(self, key, value="v", gate=None, error=None):
        def run():
            self.calls.append(key)
            if gate:
                gate.wait(2)
            if error:
                raise error
            return value
        return key, run

    def together(self, wanted_lists):
        """Ask all at once; the answers fill in as the callers finish."""
        out = [None] * len(wanted_lists)

        def ask(n):
            try:
                out[n] = self.catalog.cached(wanted_lists[n])
            except Exception as error:
                out[n] = error

        threads = [threading.Thread(target=ask, args=(n,)) for n in range(len(wanted_lists))]
        for thread in threads:
            thread.start()
        time.sleep(0.2)  # every caller is waiting by now
        return threads, out

    def finish(self, gate, threads):
        gate.set()
        for thread in threads:
            thread.join(3)


class SingleFlightTest(CacheCase):
    def test_overlapping_sets_share_each_key(self):
        gate = threading.Event()
        a, b, c = (self.call(key, key, gate) for key in "abc")
        threads, out = self.together([[a, b], [b, c], [a], [c, a]])
        self.finish(gate, threads)
        self.assertEqual(sorted(self.calls), ["a", "b", "c"])
        self.assertEqual([sorted(rows) for rows in out], [["a", "b"], ["b", "c"], ["a"], ["a", "c"]])

    def test_a_shared_failure_serves_every_waiter_the_stale_value(self):
        self.catalog.cached([self.call("a", "old")])
        self.age = 200
        gate = threading.Event()
        failing = self.call("a", gate=gate, error=proxy.UpstreamError("unavailable"))
        threads, out = self.together([[failing]] * 4)
        self.finish(gate, threads)
        self.assertEqual(self.calls, ["a", "a"])
        self.assertEqual(out, [{"a": (1000, "old", True)}] * 4)

    def test_an_unexpected_error_reaches_every_waiter_and_is_not_remembered(self):
        gate = threading.Event()
        threads, out = self.together([[self.call("a", gate=gate, error=RuntimeError("boom"))]] * 3)
        self.finish(gate, threads)
        self.assertEqual([type(error) for error in out], [RuntimeError] * 3)
        self.assertEqual(self.catalog.cached([self.call("a", "ok")])["a"][1], "ok")

    def test_a_hung_call_times_out_serves_stale_and_is_replaced(self):
        self.catalog.timeout = 0.2
        self.catalog.cached([self.call("a", "old")])
        self.age = 200
        gate = threading.Event()
        self.addCleanup(gate.set)
        with self.assertLogs(LOG):
            self.assertEqual(self.catalog.cached([self.call("a", "late", gate)])["a"], (1000, "old", True))
        self.assertEqual(self.catalog.cached([self.call("a", "new")])["a"][1], "new")
        gate.set()
        time.sleep(0.1)
        self.assertEqual(self.catalog.cached([self.call("a", "unused")])["a"][1], "new")


class CapTest(CacheCase):
    def test_never_more_than_512_entries_and_the_least_used_leaves_first(self):
        self.catalog.cached([self.call("kept", "kept")])
        for n in range(600):
            self.catalog.cached([self.call("k%d" % n)])
            self.assertLessEqual(len(self.catalog.cache), 512)
            if n % 100 == 0:
                self.catalog.cached([self.call("kept")])
        self.assertEqual(len(self.catalog.cache), 512)
        self.assertIn("kept", self.catalog.cache)
        self.assertNotIn("k0", self.catalog.cache)
        self.assertEqual(self.catalog.flights, {})
        self.age = 200
        rows = self.catalog.cached([self.call("kept", error=proxy.UpstreamError("timeout"))])
        self.assertEqual(rows["kept"], (1000, "kept", True))

    def test_the_cap_holds_with_many_keys_at_once(self):
        self.catalog.cached([self.call("k%d" % n) for n in range(700)])
        self.assertEqual(len(self.catalog.cache), 512)


class SharedPartTest(ProxyCase):
    def test_home_and_page_share_the_head_in_flight(self):
        fake = FakeUpstream(self)
        for path, name in PARTS.items():
            fake.routes[path] = {"json": fixture(name)}
        gate = threading.Event()
        fake.routes[HEAD]["before"] = lambda: gate.wait(2)
        self.start(fake.url)
        paths = (HOME2, "/tv/v2/home/rows?type=shows&page=1")
        threads = [threading.Thread(target=self.request, args=(path,)) for path in paths]
        with self.assertLogs(LOG):  # the page also needs a tail page this fake lacks
            for thread in threads:
                thread.start()
            time.sleep(0.3)
            gate.set()
            for thread in threads:
                thread.join(5)
        self.assertEqual([path for path, _ in fake.requests].count(HEAD), 1)


if __name__ == "__main__":
    unittest.main()
