"""GET /tv/v2/search: mapping, failures, cache, privacy, limits and headers."""
import copy
import json
import socket
import threading
import time
import unittest

import search_support  # noqa: F401  puts the package on the path
import search
from search_support import LOG, NULL, TERM, SearchCase, fixture, movie_path, search_path, show_path
from support import KEY

KIB = 1024
SECRET = "zebra quokka"  # a private term: it must never be logged


class MappingTest(SearchCase):
    def test_all_is_top_matches_movies_and_shows(self):
        self.boot()
        body = self.found()
        self.assertEqual(list(body), ["schema_version", "generated_at", "source", "type", "q", "titles", "rows", "more"])
        self.assertEqual((body["schema_version"], body["source"], body["type"], body["q"], body["more"]),
                         (2, "live", "all", TERM, False))
        self.assertEqual(body["generated_at"], "2026-01-15T12:00:00Z")
        self.assertEqual([(row["id"], row["type"], row["layout"], row["heading"]) for row in body["rows"]],
                         [("top", "search_top", "poster", "Top matches"),
                          ("movies", "search_movies", "poster", "Movies"),
                          ("shows", "search_shows", "poster", "TV Shows")])
        ids = lambda row: [item["id"] for item in row["items"]]
        self.assertEqual(ids(body["rows"][1]), ["movie:301", "movie:302", "movie:306"])
        self.assertEqual(ids(body["rows"][2]), ["show:401", "show:402"])
        # Exact names first (one per group), then the groups in turn.
        self.assertEqual(ids(body["rows"][0]), ["movie:301", "show:401", "movie:302", "show:402", "movie:306"])
        self.assertEqual(sorted(body["titles"]), ["movie:301", "movie:302", "movie:306", "show:401", "show:402"])
        self.assertEqual(self.asked(), sorted([movie_path(), show_path()]))

    def test_a_title_has_the_home_v2_shape(self):
        self.boot()
        titles = self.found()["titles"]
        self.assertEqual(titles["movie:301"], {
            "title": "Example Harbor", "kind": "movie", "summary": "A generic harbor story.", "year": 2021,
            "genres": ["Drama", "Mystery", "Comedy"], "poster": "/img/t/w342/harbor301.jpg",
            "backdrop": "/img/t/w1280/backdrop301.jpg", "mark": "available"})
        self.assertEqual(titles["movie:302"]["mark"], "requested")
        self.assertEqual(titles["movie:302"]["poster"], "/img/t/w342/harbor302.jpg")
        self.assertEqual(titles["movie:306"]["mark"], "available")  # owned_on
        self.assertEqual(titles["movie:306"]["poster"], "/img/c/0123456789abcdef0123456789abcdef.jpg")
        self.assertNotIn("genres", titles["movie:306"])
        self.assertEqual(titles["show:401"]["mark"], "declined")
        self.assertNotIn("mark", titles["show:402"])
        for title in titles.values():
            self.assertFalse({"card_art", "card_logo", "trailer", "fresh", "art_has_title", "id"} & set(title), title)

    def test_the_type_chooses_the_parts_called(self):
        self.serve_term("Other Term")
        self.boot()
        body = self.found("movies")
        self.assertEqual([row["id"] for row in body["rows"]], ["movies"])
        self.assertEqual((body["type"], self.asked()), ("movies", [movie_path()]))
        self.fake.requests.clear()
        body = self.found("shows", "Other Term")
        self.assertEqual(body["q"], "Other Term")
        self.assertEqual(self.asked(), [show_path("Other Term")])

    def test_the_term_is_decoded_and_sent_quoted_and_nothing_else(self):
        self.serve_term("Dune 2021 é:&=#/")
        self.serve_term("tmdb:603")
        self.boot()
        for term in ("Dune 2021 é:&=#/", "tmdb:603"):
            self.fake.requests.clear()
            self.found("movies", term)
            self.assertEqual(self.asked(), [movie_path(term)])
        path, headers = self.fake.requests[0]
        self.assertNotIn("source=", path)
        self.assertEqual(headers["x-api-key"], KEY)

    def test_q_echoes_the_normalized_term(self):
        self.serve_term("a b")
        self.boot()
        status, body = self.get("/tv/v2/search?type=movies&q=%20%20a%0A%09b%20")
        self.assertEqual((status, body["q"]), (200, "a b"))

    def test_items_without_a_tmdb_id_hidden_and_repeats_are_dropped(self):
        self.boot()
        titles = self.found("movies")["titles"]
        self.assertNotIn("movie:303", titles)
        self.assertEqual(len(titles), 3)

    def test_a_group_has_at_most_twenty_and_top_six(self):
        movies = {"movies": [{"name": "Film %d" % n, "ids": {"tmdb": str(n + 1)}} for n in range(30)]}
        shows = {"shows": [{"name": "Show %d" % n, "ids": {"tmdb": str(n + 1)}} for n in range(30)]}
        self.serve_term(TERM, movies, shows)
        self.boot()
        body = self.found()
        self.assertEqual([len(row["items"]) for row in body["rows"]], [6, 20, 20])

    def test_top_needs_both_groups_and_an_empty_group_has_no_row(self):
        self.serve_term(TERM, shows={"shows": []})
        self.boot()
        self.assertEqual([row["id"] for row in self.found()["rows"]], ["movies"])
        self.serve_term("none", {"movies": []}, {"shows": None})
        body = self.found("all", "none")
        self.assertEqual((body["rows"], body["titles"], body["source"]), ([], {}, "live"))

    def test_a_lookup_without_its_list_is_unusable(self):
        for value in ({}, [], {"movies": "x"}, {"shows": []}):
            with self.subTest(value=value):
                self.fake.routes[movie_path()] = {"json": value}
                self.boot()
                with self.assertLogs(LOG):
                    status, body = self.get(search_path("movies"))
                self.assertEqual((status, body["error"]["code"]), (503, "upstream_unavailable"))
                self.fake.requests.clear()

    def test_the_answer_is_within_the_cap_for_a_big_upstream(self):
        long = "word " * 300
        movies = {"movies": [{"name": "Film %d %s" % (n, "x" * 150), "overview": long, "year": 2000,
                              "genres": ["Drama"] * 3, "ids": {"tmdb": str(n + 1)},
                              "poster": "https://image.tmdb.org/t/p/w500/p%d.jpg" % n} for n in range(120)]}
        shows = {"shows": copy.deepcopy(movies["movies"])}
        self.serve_term(TERM, movies, shows)
        self.boot()
        status, headers, body = self.request(search_path())
        self.assertEqual(status, 200)
        self.assertLessEqual(len(body), 96 * KIB)
        self.assertEqual(json.loads(body)["rows"][1]["id"], "movies")

    def test_summary_is_cut_between_words(self):
        movies = {"movies": [{"name": "Film", "overview": "word " * 200, "ids": {"tmdb": "7"}}]}
        self.serve_term(TERM, movies)
        self.boot()
        summary = self.found("movies")["titles"]["movie:7"]["summary"]
        self.assertTrue(summary.endswith("word…"), summary)
        self.assertLessEqual(len(summary), 320)

    def test_the_key_never_reaches_the_answer(self):
        self.boot()
        status, headers, body = self.request(search_path())
        self.assertNotIn(KEY.encode(), body + json.dumps(headers).encode())
        self.assertNotIn(b"hak_", body)


class RefusedTargetTest(SearchCase):
    BAD = ("/tv/v2/search?type=all", "/tv/v2/search?q=ab&type=all", "/tv/v2/search?type=all&q=a",
           "/tv/v2/search?type=all&q=ab&x=1", "/tv/v2/search?type=all&q=ab&q=cd", "/tv/v2/search?type=all&q=" + "a" * 65,
           "/tv/v2/search?type=all&q=%ZZ%ZZ", "/tv/v2/search?type=all&q=%C3%28", "/tv/v2/search?type=all&q=a+b",
           "/tv/v2/search?type=all&q=a%00", "/tv/v2/search?type=all&q=%0A%0A",
           "/tv/v2/search??type=all&q=ab", "/tv/v2/search/?type=all&q=ab", "/tv/v2/search?type=all&q=ab#frag",
           "/tv/v2/search?type=person&q=ab", "/tv/v2/search?type=people&q=", "/tv/v2/search?type=people&x=1",
           "/tv/v2/search?type=all&q=%F0%9F%98%80" * 1 + "%F0%9F%98%80" * 32,
           "/tv/v2/search?type=all&q=%E2%80%8B%E2%80%8B", "/tv/v2/search?type=all&q=%ED%A0%80%ED%A0%80")

    def test_each_is_a_400_with_no_upstream_call(self):
        self.boot()
        for path in self.BAD:
            with self.subTest(path=path):
                status, body = self.get(path)
                self.assertEqual((status, body["error"]["code"], body["error"]["retryable"]), (400, "bad_request", False))
        self.assertEqual(self.fake.requests, [])

    def test_a_raw_space_is_a_400(self):
        self.boot()
        with socket.create_connection(("127.0.0.1", self.port), timeout=5) as sock:
            sock.sendall(("GET /tv/v2/search?type=all&q=a b HTTP/1.1\r\nHost: 127.0.0.1:%d\r\n\r\n" % self.port).encode())
            self.assertTrue(sock.recv(64).startswith(b"HTTP/1.0 400"))
        self.assertEqual(self.fake.requests, [])

    def test_no_query_is_a_404_and_a_body_or_post_is_refused(self):
        self.boot()
        self.assertEqual(self.get("/tv/v2/search")[0], 404)
        self.assertEqual(self.get(search_path(), headers=[("Content-Length", "2")], )[0], 400)
        status, _, _ = self.request(search_path(), method="POST")
        self.assertEqual(status, 405)
        self.assertEqual(self.fake.requests, [])

    def test_a_forbidden_host_or_origin_is_refused_first(self):
        self.boot()
        self.assertEqual(self.get(search_path(), host="evil.test")[0], 403)
        self.assertEqual(self.get(search_path(), headers=[("Origin", "http://evil.test")])[0], 403)
        self.assertEqual(self.fake.requests, [])


class FailureTest(SearchCase):
    def test_one_part_failing_is_partial(self):
        self.fake.routes[show_path()] = {"status": 500}
        self.boot()
        with self.assertLogs(LOG):
            body = self.found()
        self.assertEqual((body["source"], [row["id"] for row in body["rows"]]), ("partial", ["movies"]))

    def test_every_part_failing_is_a_retryable_503(self):
        self.fake.routes[movie_path()] = {"status": 500}
        self.fake.routes[show_path()] = {"body": b"not json"}
        self.boot()
        with self.assertLogs(LOG):
            status, body = self.get(search_path())
        self.assertEqual((status, body["error"]["code"], body["error"]["retryable"]), (503, "upstream_unavailable", True))

    def test_a_refused_key_is_a_503_and_drops_what_it_once_read(self):
        self.boot()
        self.found("movies")
        self.age = 400  # not fresh, still servable stale
        self.fake.routes[movie_path()] = {"status": 403}
        with self.assertLogs(LOG):
            self.assertEqual(self.get(search_path("movies"))[0], 503)
        self.fake.routes[movie_path()] = {"status": 500}
        with self.assertLogs(LOG):
            self.assertEqual(self.get(search_path("movies"))[0], 503)  # nothing stale is left

    def test_a_keyless_proxy_is_unavailable(self):
        self.start(self.fake.url, key=None)
        with self.assertLogs(LOG):
            status, body = self.get(search_path())
        self.assertEqual(status, 503)
        self.assertEqual(self.fake.requests, [])

    def test_a_slow_upstream_is_answered_within_the_deadline(self):
        self.fake.routes[movie_path()] = {"json": fixture("movies"), "delay": 3.0}
        server = self.boot()
        server.search.deadline = 1.0  # room for the quick part on a slow machine
        started = time.monotonic()
        with self.assertLogs(LOG):
            body = self.found()
        self.assertLess(time.monotonic() - started, 2.5)
        self.assertEqual((body["source"], [row["id"] for row in body["rows"]]), ("partial", ["shows"]))

    def test_the_default_deadline_is_four_seconds(self):
        self.assertEqual(search.DEADLINE, 4.0)
        self.assertEqual(self.boot().search.deadline, 4.0)

    def test_a_stale_copy_answers_when_the_upstream_fails(self):
        self.boot()
        self.found()
        self.age = 301
        self.fake.routes[movie_path()] = {"status": 500}
        self.fake.routes[show_path()] = {"status": 500}
        with self.assertLogs(LOG):
            body = self.found()
        self.assertEqual((body["source"], len(body["rows"])), ("stale", 3))

    def test_nothing_older_than_an_hour_is_served(self):
        self.boot()
        self.found()
        self.age = 3601
        self.fake.routes[movie_path()] = {"status": 500}
        self.fake.routes[show_path()] = {"status": 500}
        with self.assertLogs(LOG):
            self.assertEqual(self.get(search_path())[0], 503)


class CacheTest(SearchCase):
    def test_case_does_not_matter_but_the_upstream_gets_the_first_case(self):
        self.serve_term("Example Harbor")
        self.boot()
        self.found("movies", "Example Harbor")
        self.fake.routes[movie_path("example harbor")] = {"status": 500}
        body = self.found("movies", "example harbor")
        self.assertEqual(self.asked(), [movie_path("Example Harbor")])
        self.assertEqual(body["q"], "example harbor")

    def test_all_then_movies_makes_no_new_call(self):
        self.boot()
        self.found("all")
        self.fake.requests.clear()
        self.found("movies")
        self.found("shows")
        self.assertEqual(self.fake.requests, [])

    def test_five_identical_requests_share_one_call_per_part(self):
        self.fake.routes[movie_path()] = {"json": fixture("movies"), "delay": 0.3}
        self.boot()
        results = []

        def ask():
            results.append(self.get(search_path())[0])

        threads = [threading.Thread(target=ask) for _ in range(5)]
        for thread in threads:
            thread.start()
        for thread in threads:
            thread.join()
        self.assertEqual(results, [200] * 5)
        self.assertEqual(self.asked(), sorted([movie_path(), show_path()]))

    def test_fresh_for_five_minutes_then_fetched_again(self):
        self.boot()
        self.found("movies")
        self.age = 299
        self.found("movies")
        self.assertEqual(len(self.fake.requests), 1)
        self.age = 300
        self.found("movies")
        self.assertEqual(len(self.fake.requests), 2)

    def test_searches_have_a_cache_of_their_own(self):
        server = self.boot()
        self.found()
        self.assertEqual(len(server.catalog.cache), 0)
        self.assertEqual(len(server.searches.cache), 2)
        self.assertIsNot(server.searches, server.catalog)
        self.assertEqual((server.searches.fresh, server.searches.stale_after, server.searches.entries), (300, 3600, 256))
        self.assertEqual((server.catalog.fresh, server.catalog.stale_after, server.catalog.entries), (120, 86400, 512))

    def test_the_cache_keeps_256_entries(self):
        server = self.boot()
        for n in range(130):
            term = "term %03d" % n
            self.serve_term(term)
            self.found("all", term)
        self.assertEqual(len(server.searches.cache), 256)


class PrivacyTest(SearchCase):
    def test_no_log_line_holds_the_term_on_any_path(self):
        self.serve_term(SECRET, shows={"shows": []})
        self.fake.routes[movie_path("zebra failure")] = {"status": 500}
        self.fake.routes[show_path("zebra failure")] = {"status": 500}
        self.fake.routes[movie_path("zebra refused")] = {"status": 403}
        self.fake.routes[show_path("zebra refused")] = {"status": 403}
        self.fake.routes[movie_path("zebra slow")] = {"json": fixture("movies"), "delay": 1.2}
        self.fake.routes[show_path("zebra slow")] = {"json": fixture("shows"), "delay": 1.2}
        self.fake.routes[movie_path("zebra junk")] = {"body": b"junk"}
        self.fake.routes[show_path("zebra junk")] = {"body": b"junk"}
        server = self.boot()
        self.found("all", SECRET)
        server.search.deadline = 0.3
        with self.assertLogs(LOG, level="DEBUG") as records:
            for term in ("zebra failure", "zebra refused", "zebra slow", "zebra junk"):
                self.get(search_path("all", term))
            self.get(search_path("all", "zebra unknown"))  # no route: 404 upstream
            self.get("/tv/v2/search?type=all&q=zebra%00")
        text = " ".join(record.getMessage() for record in records.records).lower()
        self.assertIn("search movie ", text)
        self.assertIn("timeout", text)
        for word in ("zebra", "quokka", "failure", "refused", "junk", "unknown", "%20", "term="):
            self.assertNotIn(word, text)
        self.assertNotIn(KEY, text)

    def test_the_part_name_is_a_keyed_digest_new_at_each_start(self):
        import hashlib
        plain = hashlib.sha256(b"dune").hexdigest()[:16]
        self.assertNotIn(plain, search.label("movie", "dune"))
        self.assertEqual(len(search.SALT), 32)
        before = search.label("movie", "dune")
        original = search.SALT
        try:
            search.SALT = b"\x01" * 32
            self.assertNotEqual(search.label("movie", "dune"), before)
        finally:
            search.SALT = original
        self.assertEqual(search.label("movie", "dune"), before)

    def test_the_part_name_is_a_digest(self):
        self.assertEqual(search.label("movie", "Dune"), search.label("movie", "dune"))
        self.assertNotEqual(search.label("movie", "dune"), search.label("show", "dune"))
        name = search.label("show", "dune")
        self.assertRegex(name, r"^search show [0-9a-f]{16}$")

    def test_the_term_is_in_no_response_header(self):
        self.serve_term(SECRET)
        self.boot()
        status, headers, body = self.request(search_path("all", SECRET), headers=NULL)
        self.assertEqual(status, 200)
        self.assertNotIn("zebra", json.dumps(headers).lower())
        with self.assertLogs(LOG):  # "zebra" itself is a valid term and has no route upstream
            status, headers, body = self.request("/tv/v2/search?type=all&q=zebra%00", headers=NULL)
        self.assertNotIn("zebra", json.dumps(headers).lower() + body.decode().lower())


class LimitTest(SearchCase):
    def tight(self, capacity=6):
        server = self.boot()
        server.search.bucket = search.Bucket(capacity, 1.5, server.search.bucket.clock)
        return server

    def test_the_seventh_distinct_miss_is_a_429(self):
        for n in range(8):
            self.serve_term("burst %d" % n)
        self.tight()
        statuses = [self.get(search_path("movies", "burst %d" % n))[0] for n in range(8)]
        self.assertEqual(statuses, [200] * 6 + [429] * 2)
        status, body = self.get(search_path("movies", "burst 7"))
        self.assertEqual(status, 429)
        self.assertEqual(body, {"schema_version": 1, "error": {
            "code": "rate_limited", "message": "Too many searches. Try again shortly.", "retryable": True}})

    def test_cache_hits_are_free_when_the_bucket_is_empty(self):
        self.tight()
        self.found("movies")
        for n in range(5):
            self.serve_term("more %d" % n)
            self.found("movies", "more %d" % n)
        self.assertEqual(self.get(search_path("movies", "more 0"))[0], 200)  # cached
        self.serve_term("another")
        self.assertEqual(self.get(search_path("movies", "another"))[0], 429)
        for _ in range(10):
            self.assertEqual(self.get(search_path("movies", "more 0"))[0], 200)

    def test_the_bucket_refills(self):
        self.tight(1)
        self.serve_term("one")
        self.serve_term("two")
        self.found("movies", "one")
        self.assertEqual(self.get(search_path("movies", "two"))[0], 429)
        self.age = 1
        self.assertEqual(self.get(search_path("movies", "two"))[0], 200)

    def test_an_upstream_429_is_a_search_429_and_retryable(self):
        self.fake.routes[movie_path("busy term")] = {"status": 429}
        self.boot()
        status, body = self.get(search_path("movies", "busy term"))
        self.assertEqual(status, 429)
        self.assertEqual(body["error"], {"code": "rate_limited", "message": "Too many searches. Try again shortly.",
                                         "retryable": True})

    def test_a_stale_copy_beats_a_429(self):
        self.tight(1)
        self.found("movies")  # spends the only token
        self.age = 301  # no longer fresh, still servable; the bucket has refilled, so drain it with another term
        for n in range(2):
            self.serve_term("drain %d" % n)
        self.get(search_path("movies", "drain 0"))
        self.assertEqual(self.get(search_path("movies", "drain 1"))[0], 429)
        self.assertEqual(self.found("movies")["source"], "stale")

    def test_a_joined_call_that_was_refused_is_a_429_for_every_waiter(self):
        self.tight(0)
        results = []
        threads = [threading.Thread(target=lambda: results.append(self.get(search_path("movies"))[0])) for _ in range(3)]
        for thread in threads:
            thread.start()
        for thread in threads:
            thread.join()
        self.assertEqual(results, [429] * 3)
        self.assertEqual(self.fake.requests, [])

    def test_one_group_refused_and_one_served_is_partial(self):
        server = self.tight()
        self.found("movies")  # cached
        server.search.bucket = search.Bucket(0, 1.5, server.search.bucket.clock)
        body = self.found("all")
        self.assertEqual((body["source"], [row["id"] for row in body["rows"]]), ("partial", ["movies"]))

    def test_at_most_four_fetches_at_once(self):
        state = {"now": 0, "most": 0}
        lock = threading.Lock()

        def enter():
            with lock:
                state["now"] += 1
                state["most"] = max(state["most"], state["now"])

        def leave():
            with lock:
                state["now"] -= 1

        for n in range(10):
            term = "slot %d" % n
            self.fake.routes[movie_path(term)] = {"json": fixture("movies"), "delay": 2.0, "before": enter, "after": leave}
        self.boot()
        results = []
        threads = [threading.Thread(target=lambda n=n: results.append(self.get(search_path("movies", "slot %d" % n))[0]))
                   for n in range(10)]
        for thread in threads:
            thread.start()
        for thread in threads:
            thread.join()
        self.assertLessEqual(state["most"], 4)
        self.assertEqual(sorted(set(results)), [200, 429])
        self.assertEqual(results.count(200), 4)

    def test_a_slot_is_freed_after_a_failure(self):
        self.fake.routes[movie_path()] = {"status": 500}
        server = self.boot()
        for _ in range(8):
            with self.assertLogs(LOG):
                self.get(search_path("movies"))
            self.age += 1
        self.assertEqual(server.search.slots._value, 4)


class HeaderTest(SearchCase):
    def test_null_origin_gets_cors_and_every_answer_is_no_store(self):
        self.boot()
        status, headers, body = self.request(search_path(), headers=NULL)
        self.assertEqual(status, 200)
        self.assertEqual(headers["Access-Control-Allow-Origin"], "null")
        self.assertEqual(headers["Vary"], "Origin")
        self.assertEqual(headers["Cache-Control"], "no-store")
        self.assertEqual(headers["X-Content-Type-Options"], "nosniff")
        self.assertEqual(headers["Content-Type"], "application/json; charset=utf-8")
        self.assertEqual(headers["Content-Length"], str(len(body)))
        self.assertNotIn("Access-Control-Allow-Credentials", headers)

    def test_no_origin_gets_no_cors_header(self):
        self.boot()
        status, headers, _ = self.request(search_path())
        self.assertEqual(status, 200)
        self.assertNotIn("Access-Control-Allow-Origin", headers)
        self.assertNotIn("Vary", headers)
        self.assertEqual(headers["Cache-Control"], "no-store")

    def test_errors_carry_the_same_headers(self):
        self.fake.routes[movie_path()] = {"status": 500}
        self.boot()
        with self.assertLogs(LOG):
            answers = [(want, self.request(path, headers=NULL)) for path, want in
                       (("/tv/v2/search?type=all&q=a", 400), (search_path("movies"), 503))]
        for want, (status, headers, _) in answers:
            self.assertEqual(status, want)
            self.assertEqual(headers["Access-Control-Allow-Origin"], "null")
            self.assertEqual(headers["Cache-Control"], "no-store")

    def test_the_other_routes_keep_their_headers(self):
        self.boot()
        status, headers, _ = self.request("/healthz", headers=NULL)
        self.assertEqual(status, 200)
        self.assertNotIn("Cache-Control", headers)
        self.assertEqual(self.get("/tv/v2/search?type=all&q=ab", headers=[("Origin", "null"), ("Origin", "null")])[0], 403)


if __name__ == "__main__":
    unittest.main()
