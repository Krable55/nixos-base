"""downloads.v2: GET /tv/v2/downloads?type={all|movies|shows}, through the real proxy and a fake HolyArrs."""
import re
import threading
import unittest

from downloads_support import (CLIENTS, PRIVATE_KEYS, SENTINELS, TB, TITLES, VIEW, DownloadsCase, clients,
                               poster_name, scenario, titles)
from support import KEY

GROUP_IDS = ["downloading", "queued", "attention", "finished"]


def group(answer, ident):
    return next(g for g in answer["groups"] if g["id"] == ident)


def titles_of(answer, ident):
    return [(item["title"], item.get("covers")) for item in group(answer, ident)["items"]]


def keys(value):
    """Every key anywhere in a JSON value."""
    if isinstance(value, dict):
        return set(value) | {k for v in value.values() for k in keys(v)}
    if isinstance(value, list):
        return {k for v in value for k in keys(v)}
    return set()


class Mixed(DownloadsCase):
    def setUp(self):
        super().setUp()
        self.serve(scenario("mixed"))
        self.boot()

    def test_the_answer_has_four_groups_in_the_web_tab_order(self):
        status, head, answer, _ = self.get()
        self.assertEqual(status, 200)
        self.assertEqual(head["Content-Type"], "application/json; charset=utf-8")
        self.assertEqual(answer["schema_version"], 2)
        self.assertEqual(answer["source"], "live")
        self.assertEqual(answer["type"], "all")
        self.assertEqual(answer["generated_at"], "2026-12-03T20:00:00Z")
        self.assertEqual([g["id"] for g in answer["groups"]], GROUP_IDS)
        self.assertEqual([g["heading"] for g in answer["groups"]],
                         ["Downloading now", "Queued", "Needs attention", "Recently finished"])

    def test_rows_land_on_the_web_stages(self):
        answer = self.get()[2]
        self.assertEqual(titles_of(answer, "downloading"), [
            ("Blade Runner 2099", "S01E04 Mirror Rain"), ("Blade Runner 2049", None),
            ("Fate/stay night [Unlimited Blade Works]", "S01E01-E12, 12 episodes"), ("Blade II", None)])
        self.assertEqual(titles_of(answer, "queued"), [("Blade: Trinity", None), ("Blade", "S01E05 Sacrifice")])
        self.assertEqual(titles_of(answer, "attention"),
                         [("Sling Blade", None), ("Dragon Blade", None), ("The Blade", None)])
        # Newest finished first. A failed copy HolyArrs already replaced counts as finished, as on the web.
        self.assertEqual(titles_of(answer, "finished"),
                         [("Blade Runner", None), ("Blade", None), ("Drunken Blade", None)])
        stages = {item["title"] + str(item.get("covers")): (item["stage"], item["label"])
                  for g in answer["groups"] for item in g["items"]}
        self.assertEqual(stages["Fate/stay night [Unlimited Blade Works]S01E01-E12, 12 episodes"],
                         ("stalled", "Stalled"))
        self.assertEqual(stages["Blade IINone"], ("importing", "Importing"))
        self.assertEqual(stages["BladeS01E05 Sacrifice"], ("paused", "Paused"))
        self.assertEqual(stages["Blade: TrinityNone"], ("queued", "Queued"))
        self.assertEqual(stages["Sling BladeNone"], ("failed", "Failed"))
        self.assertEqual(stages["Dragon BladeNone"], ("decide", "Review"))
        self.assertEqual(stages["The BladeNone"], ("failed", "Failed"))  # import refused reads Failed on the web
        self.assertEqual(stages["BladeNone"], ("seeding", "Seeding"))
        self.assertEqual(stages["Drunken BladeNone"], ("done", "Failed"))

    def test_counts_badge_and_free_space(self):
        answer = self.get()[2]
        self.assertEqual([g["count"] for g in answer["groups"]], [4, 2, 3, 3])
        # The badge counts the web's "Now" phases: downloading, stalled, waiting to import, waiting and paused.
        self.assertEqual(answer["active_count"], 6)
        self.assertEqual(answer["free_bytes"], 29 * TB)

    def test_item_fields(self):
        answer = self.get()[2]
        first = group(answer, "downloading")["items"][0]
        self.assertRegex(first.pop("id"), r"^dl-[0-9a-f]{16}$")
        self.assertEqual(first, {"kind": "show", "title": "Blade Runner 2099", "stage": "downloading",
                                 "label": "Downloading", "progress": 62, "year": 2026,
                                 "covers": "S01E04 Mirror Rain", "version": "1080p", "note": "62% done.",
                                 "size": 2_300_000_000, "speed": 2_400_000, "eta": 720,
                                 "poster": "/img/c/" + poster_name("show", "171802")})
        stalled = group(answer, "downloading")["items"][2]
        self.assertEqual(stalled["note"], "No data coming in; still trying")
        self.assertNotIn("eta", stalled)
        self.assertNotIn("speed", stalled)
        finished = group(answer, "finished")["items"]
        self.assertEqual([item.get("finished_at") for item in finished],
                         ["2026-12-03T17:00:00Z", "2026-12-02T18:00:00Z", "2026-12-02T14:00:00Z"])
        self.assertEqual(finished[0]["note"], "In the library.")

    def test_no_private_value_or_key_reaches_the_tv(self):
        status, head, answer, body = self.get()
        text = body.decode()
        for sentinel in SENTINELS + (KEY, "api/v1", "192.168.", "10.0.0."):
            self.assertNotIn(sentinel, text)
        self.assertFalse(keys(answer) & set(PRIVATE_KEYS), keys(answer) & set(PRIVATE_KEYS))
        # HolyArrs title ids; the opaque ids are random hex per process and may hold the same digits by chance.
        bare = re.sub(r'"dl-[0-9a-f]{16}"', '"dl-"', text)
        for number in range(4018, 4032):
            self.assertNotIn(str(number), bare)
        self.assertNotIn('"id":2', text)  # no raw download id
        # Free text a Downloader wrote (a failure reason) is left out; HolyArrs' own sentences pass.
        failed = group(answer, "attention")["items"][0]
        self.assertNotIn("note", failed)

    def test_music_outside_and_untitled_rows_are_left_out_and_not_counted(self):
        answer = self.get()[2]
        everything = [item["title"] for g in answer["groups"] for item in g["items"]]
        self.assertEqual(len(everything), 12)
        self.assertNotIn("", everything)

    def test_type_narrows_every_group_but_not_the_badge(self):
        movies = self.get("/tv/v2/downloads?type=movies")[2]
        shows = self.get("/tv/v2/downloads?type=shows")[2]
        self.assertEqual(movies["type"], "movies")
        self.assertEqual([g["count"] for g in movies["groups"]], [2, 1, 3, 3])
        self.assertEqual([g["count"] for g in shows["groups"]], [2, 1, 0, 0])
        self.assertTrue(all(i["kind"] == "movie" for g in movies["groups"] for i in g["items"]))
        self.assertTrue(all(i["kind"] == "show" for g in shows["groups"] for i in g["items"]))
        self.assertEqual(movies["active_count"], 6)
        self.assertEqual(shows["active_count"], 6)

    def test_ids_are_stable_and_distinct(self):
        first = [i["id"] for g in self.get()[2]["groups"] for i in g["items"]]
        second = [i["id"] for g in self.get("/tv/v2/downloads?type=all")[2]["groups"] for i in g["items"]]
        self.assertEqual(first, second)
        self.assertEqual(len(set(first)), len(first))

    def test_headers_are_no_store_with_cors_for_null_only(self):
        status, head, _, _ = self.get(headers=[("Origin", "null")])
        self.assertEqual(status, 200)
        self.assertEqual(head["Cache-Control"], "no-store")
        self.assertEqual(head["Access-Control-Allow-Origin"], "null")
        status, head, _, _ = self.get()
        self.assertNotIn("Access-Control-Allow-Origin", head)
        status, _, _, _ = self.get(headers=[("Origin", "http://evil.test")])
        self.assertEqual(status, 403)

    def test_upstream_calls_are_exact_and_carry_the_key(self):
        self.get()
        paths = sorted(path for path, _ in self.fake.requests)
        self.assertEqual(paths, sorted([VIEW, TITLES, CLIENTS]))
        for _, headers in self.fake.requests:
            self.assertEqual(headers["x-api-key"], KEY)


class Scenarios(DownloadsCase):
    def answer(self, name):
        self.serve(scenario(name))
        self.boot()
        status, _, answer, body = self.get()
        self.assertEqual(status, 200)
        self.assertLessEqual(len(body), 30 * 1024)
        return answer

    def test_active(self):
        answer = self.answer("active")
        self.assertEqual([g["count"] for g in answer["groups"]], [3, 0, 0, 0])
        self.assertEqual(answer["active_count"], 3)  # the music row is not counted

    def test_queued(self):
        answer = self.answer("queued")
        self.assertEqual([g["count"] for g in answer["groups"]], [0, 2, 0, 0])
        self.assertEqual(answer["active_count"], 2)

    def test_completed(self):
        answer = self.answer("completed")
        self.assertEqual([g["count"] for g in answer["groups"]], [0, 0, 0, 3])
        self.assertEqual(answer["active_count"], 0)

    def test_failed_and_stalled(self):
        answer = self.answer("failed")
        self.assertEqual([g["count"] for g in answer["groups"]], [1, 0, 3, 0])
        self.assertEqual(group(answer, "downloading")["items"][0]["stage"], "stalled")
        self.assertEqual(answer["active_count"], 1)

    def test_empty(self):
        answer = self.answer("empty")
        self.assertEqual(answer["source"], "live")
        self.assertEqual(answer["active_count"], 0)
        self.assertEqual([(g["id"], g["count"], g["items"]) for g in answer["groups"]],
                         [(ident, 0, []) for ident in GROUP_IDS])


class Targets(DownloadsCase):
    def setUp(self):
        super().setUp()
        self.serve(scenario("mixed"))
        self.boot()

    def test_only_the_exact_targets_take_a_query(self):
        for path in ("/tv/v2/downloads?type=ALL", "/tv/v2/downloads?type=all&x=1", "/tv/v2/downloads?x=1&type=all",
                     "/tv/v2/downloads?type=all&type=all", "/tv/v2/downloads?type=%61ll", "/tv/v2/downloads?",
                     "/tv/v2/downloads?type=", "/tv/v2/downloads/?type=all", "/tv/v2/downloads?type=music"):
            self.assertEqual(self.request(path)[0], 400, path)
        for path in ("/tv/v2/downloads", "/tv/v2/downloads/", "/tv/v1/downloads"):
            self.assertEqual(self.request(path)[0], 404, path)
        self.assertEqual(self.fake.requests, [])

    def test_only_get(self):
        self.assertEqual(self.request("/tv/v2/downloads?type=all", method="POST")[0], 405)
        self.assertEqual(self.request("/tv/v2/downloads?type=all", method="DELETE")[0], 405)
        self.assertEqual(self.fake.requests, [])

    def test_bad_host_is_forbidden(self):
        self.assertEqual(self.request("/tv/v2/downloads?type=all", host="evil.test")[0], 403)
        self.assertEqual(self.fake.requests, [])


class Failures(DownloadsCase):
    def test_no_view_and_no_copy_is_503(self):
        self.fake.routes[TITLES] = {"json": titles([])}
        self.fake.routes[CLIENTS] = {"json": clients()}
        self.boot()
        status, _, answer, _ = self.get()
        self.assertEqual(status, 503)
        self.assertEqual(answer["error"]["code"], "upstream_unavailable")
        self.assertTrue(answer["error"]["retryable"])

    def test_a_view_that_is_not_a_list_is_503(self):
        self.fake.routes[VIEW] = {"json": {"downloads": {"id": 1}}}
        self.boot()
        self.assertEqual(self.get()[0], 503)

    def test_without_posters_or_free_space_the_answer_is_partial(self):
        self.serve(scenario("mixed"), poster_list=False, free=False)
        self.boot()
        status, _, answer, _ = self.get()
        self.assertEqual(status, 200)
        self.assertEqual(answer["source"], "partial")
        self.assertNotIn("free_bytes", answer)
        self.assertFalse(any("poster" in i for g in answer["groups"] for i in g["items"]))

    def test_no_reported_free_space_is_left_out(self):
        self.serve(scenario("queued"))
        self.fake.routes[CLIENTS] = {"json": clients(free=(0,))}
        self.boot()
        answer = self.get()[2]
        self.assertEqual(answer["source"], "live")
        self.assertNotIn("free_bytes", answer)

    def test_a_stale_view_is_served_when_the_refresh_fails(self):
        self.serve(scenario("mixed"))
        self.boot()
        self.assertEqual(self.get()[2]["source"], "live")
        self.fake.routes[VIEW] = {"status": 500}
        self.ticks[0] += 6  # past the 5 s fresh time
        status, _, answer, _ = self.get()
        self.assertEqual(status, 200)
        self.assertEqual(answer["source"], "stale")
        self.assertEqual(group(answer, "downloading")["count"], 4)
        self.ticks[0] += 121  # past the 120 s stale time
        self.assertEqual(self.get()[0], 503)

    def test_a_refused_key_drops_the_copy(self):
        self.serve(scenario("mixed"))
        self.boot()
        self.assertEqual(self.get()[0], 200)
        self.fake.routes[VIEW] = {"status": 401}
        self.ticks[0] += 6
        self.assertEqual(self.get()[0], 503)

    def test_without_a_key_nothing_is_asked(self):
        self.serve(scenario("mixed"))
        self.boot(key=None)
        self.assertEqual(self.get()[0], 503)
        self.assertEqual(self.fake.requests, [])

    def test_a_slow_view_ends_within_the_deadline(self):
        self.serve(scenario("mixed"))
        self.fake.routes[VIEW]["delay"] = 1.0
        self.boot(timeout=0.3)
        self.assertEqual(self.get()[0], 503)


class Cache(DownloadsCase):
    def test_a_repeat_within_five_seconds_asks_once(self):
        self.serve(scenario("mixed"))
        self.boot()
        for _ in range(3):
            self.assertEqual(self.get()[0], 200)
        self.assertEqual(self.calls(VIEW), 1)
        self.ticks[0] += 6
        self.get()
        self.assertEqual(self.calls(VIEW), 2)
        # Posters and free space keep for five minutes.
        self.assertEqual(self.calls(TITLES), 1)
        self.assertEqual(self.calls(CLIENTS), 1)

    def test_concurrent_requests_share_one_call(self):
        self.serve(scenario("mixed"))
        self.fake.routes[VIEW]["delay"] = 0.3
        self.boot()
        results = []
        threads = [threading.Thread(target=lambda: results.append(self.get()[0])) for _ in range(4)]
        for thread in threads:
            thread.start()
        for thread in threads:
            thread.join(5)
        self.assertEqual(results, [200] * 4)
        self.assertEqual(self.calls(VIEW), 1)


class Size(DownloadsCase):
    def test_long_titles_are_cut_and_the_answer_stays_under_30_kib(self):
        rows = []
        for n in range(1, 100):
            phase, state = [("downloading", "downloading"), ("waiting", "queued"), ("failed", "failed"),
                            ("done", "finished")][n % 4]
            rows.append(dict(scenario("active")[1], id=n, title="Long title %d " % n + "語" * 250, phase=phase,
                             state=state, title_id=5000 + n))
        self.serve(rows)
        self.boot()
        status, _, answer, body = self.get()
        self.assertEqual(status, 200)
        self.assertLessEqual(len(body), 30 * 1024)
        self.assertEqual(answer["source"], "partial")
        self.assertEqual([g["count"] for g in answer["groups"]], [24, 25, 25, 25])
        self.assertTrue(all(len(i["title"]) <= 200 for g in answer["groups"] for i in g["items"]))
        self.assertEqual(len(group(answer, "downloading")["items"]), 20)  # trimmed from the end, finished first

    def test_item_caps(self):
        rows = [dict(scenario("active")[1], id=n, title="Title %d" % n, title_id=5000 + n) for n in range(1, 40)]
        self.serve(rows)
        self.boot()
        answer = self.get()[2]
        self.assertEqual(group(answer, "downloading")["count"], 39)
        self.assertEqual(len(group(answer, "downloading")["items"]), 20)
        self.assertEqual(answer["source"], "live")


class Notes(unittest.TestCase):
    def test_only_holyarrs_sentences_pass(self):
        import downloads
        cases = {
            "In the library.": True,
            "62% done.": True,
            "2 of 3 episodes in the library; S01E03 looks for another copy.": True,
            "1 of 3 episodes in the library; S01E02, S01E03 need a decision.": True,
            "No peers since 14:02.": False,
            "In the library. See http://x": False,
            "Torrent error at /data/x.": False,
            "Cleaned up by SENTINEL.": False,
        }
        for text, passes in cases.items():
            got = downloads.note_of({"phase": "done", "text": text})
            self.assertEqual(got == text, passes, text)

    def test_stage_of_matches_the_web(self):
        import downloads
        self.assertEqual(downloads.stage_of({"phase": "downloading", "progress": 1.0}), "importing")
        self.assertEqual(downloads.stage_of({"phase": "downloading", "client_hint": "moving"}), "checking")
        self.assertEqual(downloads.stage_of({"phase": "vanished"}), "failed")
        self.assertEqual(downloads.stage_of({"phase": "unknown"}), "done")
        self.assertEqual(downloads.status_word({"phase": "done", "seeding": True}, "done"), "Done · seeding")
        self.assertEqual(downloads.status_word({"phase": "done", "pack": {"taken": 2, "total": 8}}, "done"),
                         "Waiting for next episodes")

    def test_times_are_normalized_to_utc(self):
        import downloads
        self.assertEqual(downloads.stamp("2026-12-03T21:30:00+01:30"), "2026-12-03T20:00:00Z")
        self.assertEqual(downloads.stamp("2026-12-03T20:00:00.5Z"), "2026-12-03T20:00:00Z")
        self.assertIsNone(downloads.stamp("yesterday"))
        self.assertIsNone(downloads.stamp("2026-13-03T20:00:00Z"))


if __name__ == "__main__":
    unittest.main()
