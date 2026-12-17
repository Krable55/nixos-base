"""GET /tv/v2/search?type=people: the Library's people, people by name, and their portraits."""
import json
import threading
import time
import unittest
from urllib.parse import quote

import search_support  # noqa: F401  puts the package on the path
import search
from search_support import LOG, NULL, SearchCase, search_path
from support import CACHED, KEY, TMDB

SHELF = "/tv/v2/search?type=people"
LIBRARY = "/api/v1/people/shelves/library"
NAME = "example person"


def people_path(term=NAME):
    return "/api/v1/people/search?q=" + quote(term, safe="")


def person(number, name="Example Person", **extra):
    """A person as HolyArrs sends one, with fields that must never leave the proxy."""
    return dict({"id": str(number), "name": name, "department": "Acting", "profile": TMDB + "w185/face%s.jpg" % number,
                 "biography": "SENTINELBIO", "birthday": "1970-01-01", "birthplace": "SENTINELTOWN",
                 "known_for": [{"name": "SENTINELFILM"}]}, **extra)


class PeopleCase(SearchCase):
    def setUp(self):
        super().setUp()
        self.fake.routes[LIBRARY] = {"json": {"id": "library", "title": "From your Library", "attribution": "x", "people": [
            person(500, "Example Lead", note="30 titles"), person(947, "Example Composer", department="Sound", note="1 title")]}}
        self.fake.routes[people_path()] = {"json": {"people": [person(7)], "page": 1, "total_pages": 1, "total_results": 1}}


class PeopleTest(PeopleCase):
    def test_the_library_shelf(self):
        self.boot()
        status, body = self.get(SHELF)
        self.assertEqual(status, 200)
        self.assertEqual(body, {
            "schema_version": 2, "generated_at": "2026-01-15T12:00:00Z", "source": "live", "type": "people",
            "people": {
                "person:500": {"name": "Example Lead", "department": "Acting", "portrait": "/img/t/h632/face500.jpg"},
                "person:947": {"name": "Example Composer", "department": "Sound", "portrait": "/img/t/h632/face947.jpg"}},
            "rows": [{"id": "library", "type": "search_library", "layout": "portrait", "heading": "From your Library",
                      "items": [{"id": "person:500", "note": "30 titles"}, {"id": "person:947", "note": "1 title"}]}],
            "more": False})
        self.assertEqual(self.asked(), [LIBRARY])

    def test_people_by_name(self):
        self.boot()
        body = self.found("people", NAME)
        self.assertEqual((body["type"], body["q"], body["more"]), ("people", NAME, False))
        self.assertEqual(body["people"], {"person:7": {"name": "Example Person", "department": "Acting",
                                                       "portrait": "/img/t/h632/face7.jpg"}})
        self.assertEqual(body["rows"], [{"id": "people", "type": "search_people", "layout": "portrait",
                                         "heading": "People", "items": [{"id": "person:7"}]}])
        self.assertEqual(self.asked(), [people_path()])

    def test_the_portrait_path_is_one_the_image_route_serves(self):
        image = b"\xff\xd8\xff"
        self.fake.routes["/api/v1/artwork/tmdb/h632/face7.jpg"] = {"body": image, "headers": {"Content-Type": "image/jpeg"}}
        self.boot()
        path = self.found("people", NAME)["people"]["person:7"]["portrait"]
        status, headers, body = self.request(path)
        self.assertEqual((status, headers["Content-Type"], body), (200, "image/jpeg", image))

    def test_other_types_ask_for_no_people(self):
        self.boot()
        self.assertNotIn("people", self.found())
        self.assertFalse([path for path in self.asked() if "people" in path])

    def test_only_named_fields_are_copied(self):
        self.boot()
        for path in (SHELF, search_path("people", NAME)):
            text = self.request(path)[2].decode()
            for word in ("SENTINEL", "1970", "known_for", "biography", "attribution", "image.tmdb.org", "hak_", KEY):
                self.assertNotIn(word, text)

    def test_bad_people_are_dropped_and_bad_fields_omitted(self):
        good = person(8, "Good", profile="https://evil.test/a.jpg", department=5, note="see http://10.0.0.1/")
        self.fake.routes[LIBRARY] = {"json": {"people": [
            person("0"), person("x"), person("tmdb:9"), dict(person(1), id=9), dict(person(2), name=""), "x", None,
            person(3, "http://10.0.0.1/key"), good, person(8, "Repeat")]}}
        self.boot()
        body = self.get(SHELF)[1]
        self.assertEqual(body["people"], {"person:8": {"name": "Good"}})
        self.assertEqual(body["rows"][0]["items"], [{"id": "person:8"}])

    def test_nobody_is_a_valid_answer(self):
        for listed in ([], None):
            with self.subTest(listed=listed):
                self.fake.routes[LIBRARY] = {"json": {"people": listed}}
                self.boot()
                status, body = self.get(SHELF)
                self.assertEqual((status, body["people"], body["rows"]), (200, {}, []))

    def test_an_answer_without_its_list_is_a_503(self):
        for value in ({}, [], {"people": "x"}):
            with self.subTest(value=value):
                self.fake.routes[LIBRARY] = {"json": value}
                self.boot()
                with self.assertLogs(LOG):
                    self.assertEqual(self.get(SHELF)[0], 503)

    def test_the_largest_answer_is_within_the_cap(self):
        wide = "あ" * 100
        self.fake.routes[LIBRARY] = {"json": {"people": [
            person(10 ** 17 + n, wide, department=wide, profile=TMDB + "w185/" + "%075d.jpg" % n, note="999999 titles")
            for n in range(150)]}}
        self.boot()
        status, _, body = self.request(SHELF)
        self.assertEqual((status, len(json.loads(body)["people"])), (200, search.PEOPLE_CAP))
        self.assertLessEqual(len(body), search.BYTES)


class PeopleRuleTest(PeopleCase):
    def test_no_store_and_cors_are_those_of_search(self):
        self.boot()
        for path in (SHELF, search_path("people", NAME)):
            headers = self.request(path, headers=NULL)[1]
            self.assertEqual((headers["Cache-Control"], headers["Access-Control-Allow-Origin"]), ("no-store", "null"))
            self.assertEqual(self.request(path, headers=[("Origin", "http://evil.test")])[0], 403)

    def test_the_name_is_never_logged(self):
        self.fake.routes[people_path("zebra quokka")] = {"status": 500}
        self.boot()
        with self.assertLogs(LOG, level="DEBUG") as records:
            self.assertEqual(self.get(search_path("people", "zebra quokka"))[0], 503)
        text = " ".join(record.getMessage() for record in records.records)
        self.assertRegex(text, r"search people [0-9a-f]{16}")
        self.assertNotIn("zebra", text)

    def test_the_limits_and_cache_are_those_of_search(self):
        server = self.boot()
        server.search.bucket = search.Bucket(1, 0, server.search.bucket.clock)
        self.assertEqual(self.get(SHELF)[0], 200)  # spends the only token
        self.assertEqual(self.get(SHELF)[0], 200)  # cached
        self.assertEqual(self.get(search_path("people", NAME))[0], 429)
        self.assertEqual(self.asked(), [LIBRARY])
        self.assertEqual(len(server.catalog.cache), 0)

    def test_a_stale_shelf_answers_when_the_upstream_fails_but_not_for_a_refused_key(self):
        self.boot()
        self.get(SHELF)
        self.age = 301
        self.fake.routes[LIBRARY] = {"status": 500}
        with self.assertLogs(LOG):
            self.assertEqual(self.get(SHELF)[1]["source"], "stale")
        self.fake.routes[LIBRARY] = {"status": 403}
        with self.assertLogs(LOG):
            self.assertEqual(self.get(SHELF)[0], 503)


    def test_an_upstream_429_is_a_429(self):
        self.fake.routes[people_path()] = self.fake.routes[LIBRARY] = {"status": 429}
        self.boot()
        for path in (SHELF, search_path("people", NAME)):
            status, body = self.get(path)
            self.assertEqual((status, body["error"]), (429, {
                "code": "rate_limited", "message": "Too many searches. Try again shortly.", "retryable": True}))

    def test_a_bad_normalized_term_is_a_400_with_no_upstream_call(self):
        self.boot()
        for raw in ("%0A%0A", "a%00", "%C3%28", "%E2%80%8B%E2%80%8B", "a" * 65):
            with self.subTest(raw=raw):
                status, body = self.get("/tv/v2/search?type=people&q=" + raw)
                self.assertEqual((status, body["error"]["code"]), (400, "bad_request"))
        self.assertEqual(self.fake.requests, [])

    def test_holyarrs_artwork_profiles_become_local_paths(self):
        self.fake.routes[people_path()] = {"json": {"people": [
            person(1, profile="/api/v1/artwork/" + CACHED), person(2, profile="/api/v1/artwork/tmdb/w185/face2.jpg")]}}
        self.boot()
        people = self.found("people", NAME)["people"]
        self.assertEqual(people["person:1"]["portrait"], "/img/c/" + CACHED)  # no size to rewrite
        self.assertEqual(people["person:2"]["portrait"], "/img/t/h632/face2.jpg")


class SlowShelfTest(PeopleCase):
    """HolyArrs keeps an incomplete shelf if its caller leaves while it builds one."""

    def slow(self, delay=1.5):
        """A proxy whose ordinary fetches end after 0.5 s and whose requests wait at most 0.3 s."""
        self.fake.routes[LIBRARY]["delay"] = delay
        server = self.boot(timeout=0.5)
        server.search.deadline = 0.3
        return server

    def waited(self):
        """The shelf's answer within its deadline."""
        started = time.monotonic()
        with self.assertLogs(LOG):
            answer = self.get(SHELF)
        self.assertLess(time.monotonic() - started, 1.2)
        return answer

    def built(self):
        """The first live answer."""
        until = time.monotonic() + 5
        while time.monotonic() < until:
            status, body = self.get(SHELF)
            if status == 200 and body["source"] == "live":
                return body
        self.fail("the shelf was never built")

    def test_the_request_ends_on_time_and_the_build_goes_on(self):
        self.slow()
        for _ in range(2):  # the second request joins the build
            status, body = self.waited()
            self.assertEqual((status, body["error"]["retryable"]), (503, True))
        self.assertEqual(len(self.built()["people"]), 2)
        self.assertEqual(self.asked(), [LIBRARY])  # one call, never cut off

    def test_an_old_shelf_answers_while_a_new_one_is_built(self):
        server = self.boot(timeout=0.5)
        self.get(SHELF)
        self.age = 301
        self.fake.routes[LIBRARY] = {"json": {"people": [person(9)]}, "delay": 1.5}
        server.search.deadline = 0.3
        status, body = self.waited()
        self.assertEqual((status, body["source"], len(body["people"])), (200, "stale", 2))
        self.assertEqual(list(self.built()["people"]), ["person:9"])

    def test_a_build_takes_no_search_slot(self):
        server = self.slow()
        server.search.slots = threading.BoundedSemaphore(1)
        self.assertEqual(self.waited()[0], 503)
        self.assertEqual(self.get(search_path("people", NAME))[0], 200)  # the only slot is free
        self.built()

    def test_the_shelf_needs_no_free_search_slot(self):
        server = self.boot()
        server.search.slots = threading.BoundedSemaphore(1)
        server.search.slots.acquire()
        self.assertEqual(self.get(search_path("people", NAME))[0], 429)
        self.assertEqual(self.get(SHELF)[0], 200)

    def test_a_build_is_still_bounded_and_the_other_limits_are_unchanged(self):
        server = self.boot()
        self.assertEqual((server.shelves.timeout, server.searches.timeout, server.search.deadline), (60.0, 5.0, 4.0))
        self.assertEqual((server.shelves.fresh, server.shelves.stale_after, server.shelves.entries), (300, 3600, 1))


if __name__ == "__main__":
    unittest.main()
