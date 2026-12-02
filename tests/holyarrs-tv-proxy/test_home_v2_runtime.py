"""home.v2 freshness, failure and concurrency behaviour."""
import threading
import time
import unittest

from explore_support import HEAD, HOME2, PARTS, STRIP, TAIL, TOP, ExploreCase

LOG = "holyarrs-tv-proxy"


class ParallelTest(ExploreCase):
    def test_four_calls_are_in_flight_together(self):
        barrier = threading.Barrier(4)
        for path in PARTS:
            # Passes only if the other three arrive while this one is unanswered.
            self.fake.routes[path]["before"] = lambda: barrier.wait(timeout=1)
        self.boot()
        self.assertEqual(self.home()["source"], "live")
        self.assertEqual(self.asked(), sorted(PARTS))

    def test_one_deadline_covers_all_calls(self):
        for path in (TAIL, STRIP, TOP):
            self.fake.routes[path]["delay"] = 0.8
        self.boot(timeout=0.3)
        started = time.monotonic()
        with self.assertLogs(LOG) as logs:
            body = self.home()
        self.assertLess(time.monotonic() - started, 0.55)
        self.assertEqual((body["source"], body["strip"]), ("partial", []))
        for name in ("tail shows 0", "strip shows", "top shows"):
            self.assertIn("upstream explore %s: timeout" % name, "\n".join(logs.output))

    def test_identical_requests_share_one_set_of_calls(self):
        release = threading.Event()
        self.fake.routes[HEAD]["before"] = lambda: release.wait(timeout=2)
        self.boot()
        answers = []
        callers = [threading.Thread(target=lambda: answers.append(self.request(HOME2)[0])) for _ in range(6)]
        for caller in callers:
            caller.start()
        time.sleep(0.3)  # every caller is waiting by now
        release.set()
        for caller in callers:
            caller.join(timeout=5)
        self.assertEqual(answers, [200] * 6)
        self.assertEqual(self.asked(), sorted(PARTS))


class SourceTest(ExploreCase):
    def break_upstream(self, *paths, status=500):
        for path in paths or PARTS:
            self.fake.routes[path] = {"status": status}

    def repair(self):
        for path, value in self.upstream.items():
            self.fake.routes[path] = {"json": value}

    def at(self, age):
        self.age = age
        self.fake.requests.clear()
        return self.get()

    def summary(self, age=0):
        status, body = self.at(age)
        self.assertEqual(status, 200, body)
        return body["source"], len(body["rows"]), len(body["strip"]), body["generated_at"]

    LIVE = ("live", 7, 2, "2026-01-15T12:00:00Z")

    def test_fresh_for_120_seconds(self):
        self.boot()
        first = self.at(0)
        self.break_upstream()
        self.assertEqual(self.at(119), first)
        self.assertEqual(self.asked(), [])
        self.repair()
        self.assertEqual(self.summary(120), ("live", 7, 2, "2026-01-15T12:02:00Z"))
        self.assertEqual(self.asked(), sorted(PARTS))

    def test_stale_for_24_hours_then_unavailable(self):
        self.boot()
        self.at(0)
        self.break_upstream()
        with self.assertLogs(LOG):
            self.assertEqual(self.summary(120), ("stale",) + self.LIVE[1:])
            self.assertEqual(self.summary(86400)[0], "stale")
            self.assertEqual(self.at(86401)[0], 503)

    def test_one_old_part_makes_the_answer_stale(self):
        self.boot()
        self.at(0)
        self.break_upstream(STRIP)
        with self.assertLogs(LOG):
            self.assertEqual(self.summary(200), ("stale",) + self.LIVE[1:])

    def test_a_failed_optional_part_is_partial_and_retried_alone(self):
        for path, rows, tiles in ((TAIL, 4, 2), (STRIP, 7, 0)):
            self.repair()
            self.break_upstream(path)
            self.boot()
            with self.assertLogs(LOG):
                self.assertEqual(self.summary()[:3], ("partial", rows, tiles), path)
            self.repair()
            self.assertEqual(self.summary(1)[:3], ("live", 7, 2), path)
            self.assertEqual(self.asked(), [path])

    def test_an_unavailable_top_list_drops_its_row_but_stays_live_and_is_retried_alone(self):
        self.break_upstream(TOP)
        self.boot()
        with self.assertLogs(LOG):
            self.assertEqual(self.summary()[:3], ("live", 6, 2))
        self.repair()
        self.assertEqual(self.summary(1)[:3], ("live", 7, 2))
        self.assertEqual(self.asked(), [TOP])

    def test_an_unavailable_top_list_does_not_hide_a_failed_tail_or_strip(self):
        for path in (TAIL, STRIP):
            self.repair()
            self.break_upstream(TOP)
            self.break_upstream(path)
            self.boot()
            with self.assertLogs(LOG):
                self.assertEqual(self.summary()[0], "partial", path)

    def test_the_head_is_required(self):
        self.break_upstream(HEAD)
        self.boot()
        with self.assertLogs(LOG):
            status, body = self.get()
        self.assertEqual((status, body["error"]["code"]), (503, "upstream_unavailable"))

    def test_an_unusable_shape_keeps_the_last_good_part(self):
        self.boot()
        self.at(0)
        for broken in ({"json": {"renamed": []}}, {"json": []}, {"body": b"not json"}, {"body": b"\xff"},
                       {"body": b"[" * 100000}):
            for path in PARTS:
                self.fake.routes[path] = broken
            with self.assertLogs(LOG):
                self.assertEqual(self.summary(200), ("stale",) + self.LIVE[1:], broken)

    def test_odd_values_inside_a_usable_shape_do_not_fail(self):
        self.upstream[HEAD]["head"][0]["items"][0].update(ask={"state": []}, fresh=[], genres=[[]], year=True)
        self.upstream[HEAD].update(taste=[{}], tail_rows="many", hero={})
        self.upstream[STRIP]["tiles"][0].update(section=[], category={})
        self.upstream[TOP]["services"][0].update(age_seconds="old", source=[])
        self.repair()
        self.boot()
        self.assertEqual(self.summary()[:2], ("live", 7))

    def test_a_building_pool_is_partial(self):
        self.upstream[HEAD]["building"] = True
        self.repair()
        self.boot()
        self.assertEqual(self.summary()[0], "partial")

    def test_a_strip_still_building_is_partial(self):
        self.upstream[STRIP]["partial"] = True
        self.repair()
        self.boot()
        self.assertEqual(self.summary()[0], "partial")

    def test_stale_wins_over_partial(self):
        self.break_upstream(STRIP)
        self.boot()
        with self.assertLogs(LOG):
            self.at(0)
            self.break_upstream()
            self.assertEqual(self.summary(200)[0], "stale")

    def test_a_refused_key_drops_every_cached_part(self):
        for status in (401, 403):
            self.repair()
            self.boot()
            self.at(0)
            self.break_upstream(status=status)
            with self.assertLogs(LOG):
                self.assertEqual(self.at(200)[0], 503)
                self.break_upstream()
                self.assertEqual(self.at(201)[0], 503)

    def test_types_are_cached_apart(self):
        for name in ("head", "strip"):
            path = HEAD if name == "head" else STRIP
            self.fake.routes[path.replace("type=shows", "type=movies")] = self.fake.routes[path]
        self.boot()
        self.at(0)
        with self.assertLogs(LOG):
            status, body = self.get("/tv/v2/home?type=movies")
        self.assertEqual((status, body["type"], body["source"]), (200, "movies", "partial"))
        self.assertIn("/api/v1/explore/service-top?type=movies&region=US", self.asked())


if __name__ == "__main__":
    unittest.main()
