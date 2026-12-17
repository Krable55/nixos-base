"""GET /tv/v2/title/{movie|show}:{id} and /tv/v2/title/show:{id}/season/{n}."""
import json
import threading
import unittest

import title_support  # noqa: F401  puts the package on the path
import search
import title
from support import KEY
from title_support import (FILES, LOG, META, MOVIE, MOVIE_META, PEOPLE, SEASON, SEASON_META, SHOW, SHOW_META, TitleCase,
                           item, person)

NULL = [("Origin", "null")]


class PageTest(TitleCase):
    def test_a_movie_page(self):
        self.boot()
        body = self.page()
        titles, rows = body.pop("titles"), body.pop("rows")
        self.assertEqual(body, {
            "schema_version": 2, "generated_at": "2026-01-15T12:00:00Z", "source": "live", "type": "movie",
            "id": "movie:501",
            "title": {"title": "Example Film", "kind": "movie", "summary": "Example overview.", "year": 2016,
                      "genres": ["Comedy", "Crime"], "poster": "/img/t/w342/p501.jpg",
                      "backdrop": "/img/t/w1280/b501.jpg", "mark": "available"},
            "logo": "/img/t/w500/logo501.png", "tagline": "An example line.", "certification": "R", "runtime": 116,
            "status": "Released", "released": "2016-05-20", "backdrops": ["/img/t/w780/x1.jpg", "/img/t/w780/x2.jpg"],
            "studios": ["Example Studio"], "countries": ["US"], "language": "en",
            "trailers": [{"name": "Main Trailer", "type": "Trailer", "official": True},
                         {"name": "Example Teaser", "type": "Teaser", "official": False}],
            "cast": [{"name": "Example Person 1", "role": "actor", "id": "person:1", "character": "Lead Part",
                      "portrait": "/img/t/h632/f1.jpg"},
                     {"name": "Example Person 2", "role": "actor", "id": "person:2", "portrait": "/img/t/h632/f2.jpg"}],
            "crew": [{"name": "Example Person 3", "role": "director", "id": "person:3",
                      "portrait": "/img/t/h632/f3.jpg"}],
            "budget": 50000000, "revenue": 71300000, "members": {"value": 7.1, "votes": 9200},
            "scores": [{"source": "imdb", "value": 7.4, "max": 10}, {"source": "rt_critics", "value": 91, "max": 100}],
            "library": {"size_bytes": 5500000000, "rules": "Standard", "keep_up_to_date": True, "quality": "HD"},
            "reviews": [{"author": "Example Reviewer", "text": "A fine example.", "rating": 9, "date": "2026-05-02"}]})
        self.assertEqual([(r["id"], r["heading"], r.get("subtitle"), [i["id"] for i in r["items"]]) for r in rows], [
            ("similar", "More like this", None, ["movie:502", "show:603"]),
            ("more_from", "More from Example Maker", "Director", ["movie:%d" % n for n in range(700, 704)]),
            ("more_with", "More with Example Person 1", "Lead actor · plays Lead Part", ["movie:801"])])
        self.assertEqual(set(titles), {i["id"] for r in rows for i in r["items"]})
        self.assertEqual((titles["movie:502"]["mark"], titles["movie:801"]["mark"]), ("available", "available"))

    def test_a_show_page_has_seasons_and_library_counts(self):
        self.boot()
        body = self.page(SHOW)
        self.assertEqual(body["seasons"], [{"number": 0, "episodes": 1}, {"number": 1, "episodes": 3, "year": 2026}])
        self.assertEqual((body["released"], body["ended"], body["runtime"]), ("2026-11-24", "2026-11-24", 55))
        self.assertEqual(body["library"], {
            "size_bytes": 5500000000, "rules": "Standard", "keep_up_to_date": True, "network": "Example Network",
            "status": "Ended", "season_choice": "all", "new_seasons": "all", "episode_order": "aired", "episodes": 3,
            "in_library": 2, "missing": 1, "downloading": 0,
            "seasons": [{"number": 1, "episodes": 3, "in_library": 2}], "quality": "HD"})
        self.assertNotIn("budget", body)
        self.assertEqual(body["crew"][0]["role"], "creator")

    def test_a_season(self):
        self.boot()
        body = self.page(SEASON)
        self.assertEqual((body["id"], body["season"], body["count"], body["available"]), ("show:601", 1, 3, 2))
        self.assertEqual(body["episodes"][0], {
            "number": 1, "title": "Example Episode 1", "runtime": 51, "aired": "2026-11-24",
            "still": "/img/t/w780/s1.jpg", "summary": "Example.", "state": "available", "size_bytes": 4400000000,
            "resolution": 1080, "origin": "WEB-DL"})
        self.assertEqual((body["episodes"][2]["state"], "size_bytes" in body["episodes"][2]), ("missing", False))
        self.assertEqual(self.asked(), sorted([SHOW_META, SEASON_META, FILES]))

    def test_a_title_outside_the_library_asks_for_no_library_part(self):
        for path in (MOVIE_META, SHOW_META):
            value = dict(self.upstream[path], in_library=False, ask=None)
            del value["title_id"], value["quality"]
            self.fake.routes[path] = {"json": value}
        self.boot()
        body = self.page()
        self.assertEqual((body["source"], "library" in body, "mark" in body["title"]), ("live", False, False))
        season = self.page(SEASON)
        self.assertEqual((season["source"], "available" in season, "state" in season["episodes"][0]), ("live", False, False))
        self.assertFalse([path for path in self.asked() if path.startswith("/api/v1/titles/")])

    def test_private_upstream_data_never_leaves(self):
        self.boot()
        for path in (MOVIE, SHOW, SEASON):
            text = self.request(path)[2].decode()
            for word in ("SENTINEL", KEY, "hak_", "api/v1", "image.tmdb.org", "/data/", "title_id", "1970", "http"):
                self.assertNotIn(word, text, path)

    def test_private_or_marked_up_text_is_cleaned(self):
        value = dict(self.upstream[MOVIE_META], tagline="See http://10.0.0.1/", studios=["ok", "key=abc"],
                     logo="https://evil.test/a.png", rating=5, score="x", original_language="EN!", origin_country=["us", 4])
        value["people"] = [person(1, "actor", name="<i>Plain</i> Name", id="../etc", profile="x"), "x", None]
        self.fake.routes[MOVIE_META] = {"json": value}
        self.boot()
        body = self.page()
        self.assertEqual(body["cast"], [{"name": "Plain Name", "role": "actor"}])
        self.assertEqual(body["studios"], ["ok"])
        for field in ("tagline", "logo", "certification", "members", "language", "countries"):
            self.assertNotIn(field, body)
        self.assertFalse([path for path in self.asked() if "/people/" in path])

    def test_images_are_paths_the_proxy_serves(self):
        image = b"\x89PNG"
        self.fake.routes["/api/v1/artwork/tmdb/w500/logo501.png"] = {"body": image, "headers": {"Content-Type": "image/png"}}
        self.boot()
        self.assertEqual(self.request(self.page()["logo"])[::2], (200, image))

    def test_an_episode_order_of_its_own_is_joined_by_tmdb_numbers(self):
        moved = dict(self.upstream[FILES]["episodes"][0], season=1, episode=3, tmdb_season=1, tmdb_episode=1)
        self.fake.routes[FILES] = {"json": {"episodes": [moved]}}
        self.boot()
        states = [episode.get("state") for episode in self.page(SEASON)["episodes"]]
        self.assertEqual(states, ["available", None, None])


class TargetTest(TitleCase):
    def test_only_exact_targets_reach_holyarrs(self):
        self.boot()
        cases = {404: ["/tv/v2/title", "/tv/v2/title/", "/tv/v2/title/movie:0", "/tv/v2/title/movie:01",
                       "/tv/v2/title/movie:x", "/tv/v2/title/person:5", MOVIE + "/", MOVIE + "/season/1",
                       SHOW + "/season", SHOW + "/season/01", SHOW + "/season/1000", SHOW + "/season/-1",
                       "/tv/v2/title/movie%3A501", "/tv/v2/title/movie:" + "9" * 19, "//tv/v2/title/movie:501"],
                 400: [MOVIE + "?", MOVIE + "?x=1", SEASON + "?files=1"]}
        for status, paths in cases.items():
            for path in paths:
                with self.subTest(path=path):
                    self.assertEqual(self.get(path)[0], status)
        self.assertEqual(self.fake.requests, [])

    def test_host_origin_method_and_cors_rules(self):
        self.boot()
        for path in (MOVIE, SEASON):
            status, headers, _ = self.request(path, headers=NULL)
            self.assertEqual((status, headers["Access-Control-Allow-Origin"], headers["Vary"]), (200, "null", "Origin"))
            self.assertNotIn("Access-Control-Allow-Origin", self.request(path)[1])
            self.assertEqual(self.get(path, headers=[("Origin", "http://evil.test")])[0], 403)
            self.assertEqual(self.get(path, host="evil.test")[0], 403)
            self.assertEqual(self.get(path, method="POST")[0], 405)
        # An error is readable by the TV page too.
        self.assertEqual(self.request("/tv/v2/title/movie:0", headers=NULL)[1]["Access-Control-Allow-Origin"], "null")


class FailureTest(TitleCase):
    def test_optional_parts_fail_to_partial(self):
        for path in self.upstream:
            if path not in (MOVIE_META, SHOW_META, SEASON_META):
                self.fake.routes[path] = {"status": 500}
        self.boot()
        with self.assertLogs(LOG):
            body = self.page()
        self.assertEqual((body["source"], [row["id"] for row in body["rows"]]), ("partial", ["similar"]))
        self.assertEqual(body["library"], {"quality": "HD"})
        with self.assertLogs(LOG):
            season = self.page(SEASON)
        self.assertEqual((season["source"], season["count"], "available" in season), ("partial", 3, False))

    def test_required_parts(self):
        for path, request in ((MOVIE_META, MOVIE), (SEASON_META, SEASON)):
            for upstream, expected in ((404, 404), (400, 404), (500, 503), (403, 503), (429, 429)):
                with self.subTest(path=path, upstream=upstream):
                    self.fake.routes[path] = {"status": upstream}
                    self.boot()
                    with self.assertLogs(LOG):
                        status, body = self.get(request)
                    self.assertEqual((status, body["error"]["retryable"]), (expected, expected != 404))

    def test_a_mismatched_or_hidden_title(self):
        for change, expected in (({"tmdb_id": "999"}, 503), ({"kind": "show"}, 503), ({"hidden": True}, 404)):
            with self.subTest(change=change):
                self.fake.routes[MOVIE_META] = {"json": dict(self.upstream[MOVIE_META], **change)}
                self.boot()
                self.assertEqual(self.get(MOVIE)[0], expected)

    def test_stale_copies_and_a_refused_key(self):
        self.boot()
        self.page()
        self.age = 121
        self.fake.routes[MOVIE_META] = {"status": 500}
        with self.assertLogs(LOG):
            self.assertEqual(self.page()["source"], "stale")
        self.fake.routes[MOVIE_META] = {"status": 401}
        with self.assertLogs(LOG):
            self.assertEqual(self.get(MOVIE)[0], 503)

    def test_a_slow_optional_part_cannot_outlast_the_deadline(self):
        self.fake.routes[META + "movie/501/reviews"]["delay"] = 1.5
        server = self.boot()
        server.titles.deadline = 0.5
        with self.assertLogs(LOG):
            body = self.page()
        self.assertEqual((body["source"], "reviews" in body), ("partial", False))


class LimitTest(TitleCase):
    def test_pages_are_cached_apart_from_home(self):
        server = self.boot()
        self.page()
        asked = len(self.fake.requests)
        self.page()
        self.assertEqual((len(self.fake.requests), asked), (6, 6))
        self.assertEqual((len(server.catalog.cache), len(server.searches.cache), len(server.pages.cache)), (0, 0, 6))

    def test_the_limits(self):
        server = self.boot()
        server.titles.bucket = search.Bucket(0, 0, server.titles.bucket.clock)
        with self.assertNoLogs(LOG, "ERROR"):
            status, body = self.get(MOVIE)
        self.assertEqual((status, body["error"]), (429, {
            "code": "rate_limited", "message": "Too many titles. Try again shortly.", "retryable": True}))
        server.titles.bucket = search.Bucket(100, 0, server.titles.bucket.clock)
        server.titles.slots = threading.BoundedSemaphore(1)
        server.titles.slots.acquire()
        self.assertEqual(self.get(MOVIE)[0], 429)
        self.assertEqual(self.fake.requests, [])

    def test_answers_are_bounded(self):
        wide = "あ" * 400
        value = dict(self.upstream[MOVIE_META], overview=wide,
                     similar=[item(n, name=wide, overview=wide) for n in range(1000, 1060)],
                     people=[person(n, "actor", name=wide, character=wide) for n in range(1, 80)],
                     videos=[{"key": "k", "name": wide, "type": "Trailer"}] * 50,
                     backdrops=[self.upstream[MOVIE_META]["backdrop"]] * 9)
        self.fake.routes[MOVIE_META] = {"json": value}
        self.fake.routes[SEASON_META] = {"json": {"season": 1, "episodes": [
            {"number": n, "name": wide, "overview": wide} for n in range(1, 400)]}}
        self.boot()
        status, _, raw = self.request(MOVIE)
        body = json.loads(raw)
        self.assertEqual((status, len(body["cast"]), len(body["trailers"]), len(body["backdrops"])), (200, 20, 12, 4))
        self.assertLessEqual(len(raw), title.BYTES)
        status, _, raw = self.request(SEASON)
        self.assertEqual((status, json.loads(raw)["source"]), (200, "partial"))
        self.assertLessEqual(len(raw), title.SEASON_BYTES)

    def test_the_log_does_not_tell_which_title_was_opened(self):
        self.fake.routes[MOVIE_META] = {"status": 500}
        self.boot()
        with self.assertLogs(LOG, level="DEBUG") as records:
            self.get(MOVIE)
        text = " ".join(record.getMessage() for record in records.records)
        self.assertRegex(text, r"title page [0-9a-f]{16}")
        self.assertNotIn("501", text)


if __name__ == "__main__":
    unittest.main()
