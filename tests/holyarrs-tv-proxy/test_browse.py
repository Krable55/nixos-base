"""GET /tv/v2/browse: targets, category and genre mapping, failures, cache, headers."""
import copy
import json
import unittest

import browse_support  # noqa: F401  puts the package on the path
import explore
from browse_support import (BROWSE_CAT, BROWSE_GENRE, CAT, GENRE, NULL, BrowseCase, category_path, fixture,
                            genre_path, many)
from support import KEY

KIB = 1024
LOG = "holyarrs-tv-proxy"
TARGETS = ("type=movies&cat=example-set", "type=all&cat=a", "type=shows&cat=" + "a" * 40, "type=all&cat=0-9",
           "type=movies&genre=1", "type=shows&genre=999999", "type=all&genre=28")
REFUSED = (
    "", "type=movies", "cat=example-set", "cat=example-set&type=movies", "genre=28&type=movies",
    "type=movies&cat=example-set&genre=28", "type=movies&genre=28&cat=example-set", "type=movies&cat=",
    "type=movies&genre=", "type=movies&cat=Example", "type=movies&cat=a_b", "type=movies&cat=a.b",
    "type=movies&cat=" + "a" * 41, "type=movies&cat=a%2Db", "type=movies&cat=a%20b", "type=movies&cat=a+b",
    "type=movies&cat=a&x=1", "type=movies&cat=a&cat=b", "type=movies&type=shows&cat=a", "type=music&cat=a",
    "type=Movies&cat=a", "type=movie&cat=a", "type=&cat=a", "type=movies&genre=0", "type=movies&genre=028",
    "type=movies&genre=1000000", "type=movies&genre=-1", "type=movies&genre=1.5", "type=movies&genre=1e3",
    "type=movies&genre=28&x=1", "type=movies&genre=28&genre=29", "type=movies&genre=%32%38",
    "type=movies&cat=a#x", "type=movies&cat=%00", "type=movies&cat=%ZZ",
    "type=movies&cat=../x", "type=movies&cat=a/b", "type=movies&cat=a?type=all", "type=movies&&cat=a",
    "type=movies&cat=a&", "TYPE=movies&cat=a", "type=movies&CAT=a")


class TargetTest(BrowseCase):
    def test_exact_targets_are_served(self):
        for query in TARGETS:
            with self.subTest(query=query):
                kind, _, rest = query.partition("&")
                key, _, value = rest.partition("=")
                path = (category_path if key == "cat" else genre_path)(kind.partition("=")[2], value)
                self.fake.routes[path] = {"json": fixture("category" if key == "cat" else "genre")}
                self.boot()
                status, body = self.get("/tv/v2/browse?" + query)
                self.assertEqual(status, 200, body)
                self.assertIn(path, self.asked())

    def test_everything_else_is_400_and_never_reaches_holyarrs(self):
        self.boot()
        for query in REFUSED:
            with self.subTest(query=query):
                status, body = self.get("/tv/v2/browse?" + query)
                self.assertEqual((status, body["error"]["code"]), (400, "bad_request"), query)
        self.assertEqual(self.get("/tv/v2/browse")[0], 404)
        self.assertEqual(self.fake.requests, [])

    def test_a_trailing_slash_or_other_path_is_404_and_a_second_query_mark_is_400(self):
        self.boot()
        for path, want in (("/tv/v2/browse/", 404), ("/tv/v2/browse/?type=movies&cat=a", 400),
                           ("/tv/v2/browser?type=movies&cat=a", 400), ("/tv/v2/browse??type=movies&cat=a", 400),
                           ("/tv/v2/browse?type=movies&cat=a?x", 400)):
            with self.subTest(path=path):
                self.assertEqual(self.get(path)[0], want)
        self.assertEqual(self.fake.requests, [])

    def test_a_body_or_transfer_encoding_is_refused(self):
        self.boot()
        for headers in ([("Content-Length", "2")], [("Transfer-Encoding", "chunked")]):
            status, _, _ = self.request(BROWSE_CAT, headers=headers, body=b"{}")
            self.assertEqual(status, 400)
        self.assertEqual(self.fake.requests, [])

    def test_only_get(self):
        self.boot()
        self.assertEqual(self.request(BROWSE_CAT, method="POST")[0], 405)
        self.assertEqual(self.request(BROWSE_CAT, method="OPTIONS")[0], 405)
        self.assertEqual(self.fake.requests, [])


class CategoryTest(BrowseCase):
    def test_the_answer_has_the_search_and_home_shape(self):
        self.boot()
        body = self.browse()
        self.assertEqual(list(body), ["schema_version", "generated_at", "source", "type", "name", "titles", "rows",
                                      "more"])
        self.assertEqual((body["schema_version"], body["source"], body["type"], body["name"], body["more"]),
                         (2, "live", "movies", "Example Collection", False))
        self.assertEqual(body["generated_at"], "2026-01-15T12:00:00Z")
        self.assertEqual(body["rows"], [{"id": "browse-1", "type": "browse", "layout": "wide",
                                         "heading": "Example Collection",
                                         "items": [{"id": "movie:501"},
                                                   {"id": "movie:502",
                                                    "fresh": {"kind": "new_release", "text": "New Release"}},
                                                   {"id": "show:503"}, {"id": "movie:504"}]}])
        self.assertEqual(self.asked(), [CAT])

    def test_a_title_keeps_card_art_marks_and_fresh(self):
        self.boot()
        body = self.browse()
        first = body["titles"]["movie:501"]
        self.assertEqual(first, {
            "title": "Example Title 501", "kind": "movie", "summary": "Generic summary 501.", "year": 2020,
            "genres": ["Drama", "Comedy"], "poster": "/img/t/w342/poster501.jpg",
            "backdrop": "/img/t/w1280/backdrop501.jpg", "card_art": "/img/t/w780/card501.jpg",
            "card_logo": "/img/t/w500/logo501.png", "art_has_title": True, "mark": "available", "trailer": True})
        self.assertEqual(body["titles"]["show:503"]["mark"], "requested")
        self.assertNotIn("trailer_key", json.dumps(body))
        # The freshness strip depends on the row that sent the item, so it stays with the reference.
        self.assertNotIn("fresh", body["titles"]["movie:502"])
        self.assertEqual(body["rows"][0]["items"][1], {"id": "movie:502",
                                                       "fresh": {"kind": "new_release", "text": "New Release"}})

    def test_the_second_row_is_more_in_name_and_is_cut(self):
        listed = many(55)
        value = dict(fixture("category"), items=listed, name="N" * 60)
        self.fake.routes[CAT] = {"json": value}
        self.boot()
        body = self.browse()
        self.assertEqual([(row["id"], row["heading"], len(row["items"])) for row in body["rows"]],
                         [("browse-1", "N" * 60, 20), ("browse-2", ("More in " + "N" * 60)[:60], 20)])
        # At most 40 items in all: the web's category page.
        self.assertEqual(len(body["titles"]), 40)
        self.assertEqual(body["rows"][1]["items"][0], {"id": "movie:1020"})

    def test_a_short_second_row_and_the_exact_boundary(self):
        for count, sizes in ((20, [20]), (21, [20, 1]), (40, [20, 20]), (41, [20, 20])):
            with self.subTest(count=count):
                self.fake.routes[CAT] = {"json": dict(fixture("category"), items=many(count))}
                self.boot()
                self.fake.requests.clear()
                body = self.browse("/tv/v2/browse?type=movies&cat=example-set")
                self.assertEqual([len(row["items"]) for row in body["rows"]], sizes)
                self.age += 1000  # a new fetch next time

    def test_second_row_heading_is_more_in_name(self):
        self.fake.routes[CAT] = {"json": dict(fixture("category"), items=many(25))}
        self.boot()
        self.assertEqual(self.browse()["rows"][1]["heading"], "More in Example Collection")

    def test_repeats_and_unusable_items_are_dropped(self):
        listed = many(3) + [dict(many(1)[0])] + [{"kind": "artist", "tmdb_id": "9", "name": "x"}, "x",
                                                  dict(many(1, 5000)[0], tmdb_id="abc"),
                                                  dict(many(1, 5001)[0], name=" ")]
        self.fake.routes[CAT] = {"json": dict(fixture("category"), items=listed)}
        self.boot()
        self.assertEqual([item["id"] for item in self.browse()["rows"][0]["items"]],
                         ["movie:1000", "movie:1001", "movie:1002"])

    def test_the_name_is_bounded_plain_text(self):
        for name, want in (("Name\nTwo", "Name Two"), ("n" * 90, "n" * 60), ("  Spaced  ", "Spaced")):
            with self.subTest(name=name):
                self.fake.routes[CAT] = {"json": dict(fixture("category"), name=name)}
                self.boot()
                self.age += 1000
                self.assertEqual(self.browse()["name"], want)

    def test_a_nameless_or_malformed_answer_is_unusable(self):
        good = fixture("category")
        for value in (dict(good, name=""), dict(good, name=None), dict(good, name=5), dict(good, items=None),
                      dict(good, items="x"), {k: v for k, v in good.items() if k != "items"}, [], "x", None):
            with self.subTest(value=value):
                self.fake.routes[CAT] = {"json": value}
                self.boot()
                with self.assertLogs(LOG):
                    status, body = self.get(BROWSE_CAT)
                self.assertEqual((status, body["error"]["code"]), (503, "upstream_unavailable"))

    def test_an_empty_category_is_a_valid_nothing(self):
        self.fake.routes[CAT] = {"json": dict(fixture("category"), items=[])}
        self.boot()
        body = self.browse()
        self.assertEqual((body["rows"], body["titles"], body["source"], body["name"]),
                         ([], {}, "live", "Example Collection"))

    def test_art_outside_tmdb_is_dropped(self):
        listed = many(1)
        listed[0].update(poster="https://evil.test/p.jpg", card_art="http://10.0.0.1/c.jpg",
                         backdrop="/api/v1/artwork/" + "0123456789abcdef0123456789abcdef.jpg")
        self.fake.routes[CAT] = {"json": dict(fixture("category"), items=listed)}
        self.boot()
        title = self.browse()["titles"]["movie:1000"]
        self.assertEqual(title.get("backdrop"), "/img/c/0123456789abcdef0123456789abcdef.jpg")
        for field in ("poster", "card_art", "art_has_title"):
            self.assertNotIn(field, title)

    def test_the_answer_is_within_the_cap_for_a_big_upstream(self):
        long = "word " * 300
        listed = many(40)
        for entry in listed:
            entry.update(name="Film " + "x" * 190, overview=long, genres=["Drama"] * 3)
        self.fake.routes[CAT] = {"json": dict(fixture("category"), items=listed)}
        self.boot()
        status, headers, body = self.request(BROWSE_CAT)
        self.assertEqual(status, 200)
        self.assertLessEqual(len(body), 128 * KIB)
        self.assertLessEqual(len(body), 120 * KIB)
        answer = json.loads(body)
        self.assertEqual(len(answer["rows"]), 2)
        self.assertEqual(answer["source"], "live")

    def test_the_type_and_id_reach_the_upstream_unchanged(self):
        self.fake.routes[category_path("all", "a-1")] = {"json": fixture("category")}
        self.fake.routes[category_path("shows", "a-1")] = {"json": fixture("category")}
        self.boot()
        self.assertEqual(self.browse("/tv/v2/browse?type=all&cat=a-1")["type"], "all")
        self.assertEqual(self.browse("/tv/v2/browse?type=shows&cat=a-1")["type"], "shows")
        self.assertEqual(self.asked(), sorted([category_path("all", "a-1"), category_path("shows", "a-1")]))
        for _, headers in self.fake.requests:
            self.assertEqual(headers["x-api-key"], KEY)


class GenreTest(BrowseCase):
    def test_rows_are_the_genre_rows(self):
        self.boot()
        body = self.browse(BROWSE_GENRE)
        self.assertEqual(list(body), ["schema_version", "generated_at", "source", "type", "name", "titles", "rows",
                                      "more"])
        self.assertEqual((body["type"], body["name"], body["source"], body["more"]),
                         ("movies", "Example Genre", "live", False))
        # The streaming marker, the hidden row and the empty row are not rows.
        self.assertEqual([(row["id"], row["type"], row["layout"], row["heading"]) for row in body["rows"]],
                         [("g-popular", "popular", "wide", "Popular"), ("g-new", "new", "wide", "New releases")])
        self.assertEqual(body["rows"][1]["subtitle"], "Fresh")
        self.assertEqual([i["id"] for i in body["rows"][0]["items"]], ["movie:601", "movie:602", "movie:603"])
        self.assertEqual([i["id"] for i in body["rows"][1]["items"]], ["movie:602", "show:604"])
        self.assertEqual(sorted(body["titles"]), ["movie:601", "movie:602", "movie:603", "show:604"])
        self.assertNotIn("movie:600", body["titles"])  # the hero is not read
        self.assertEqual(self.asked(), [GENRE])

    def test_at_most_six_rows(self):
        value = fixture("genre")
        value["rows"] = [dict(value["rows"][0], id="r%d" % n, title="Row %d" % n) for n in range(10)]
        self.fake.routes[GENRE] = {"json": value}
        self.boot()
        self.assertEqual([row["id"] for row in self.browse(BROWSE_GENRE)["rows"]], ["r%d" % n for n in range(6)])

    def test_a_repeated_row_is_kept_once_and_ids_are_made_safe(self):
        value = fixture("genre")
        value["rows"] = [dict(value["rows"][0], id="Same Row"), dict(value["rows"][0], id="Same Row"),
                         dict(value["rows"][0], id="same-row")]
        self.fake.routes[GENRE] = {"json": value}
        self.boot()
        ids = [row["id"] for row in self.browse(BROWSE_GENRE)["rows"]]
        self.assertEqual(len(ids), 2)
        for ident in ids:
            self.assertRegex(ident, r"^[a-z0-9][a-z0-9_:-]{0,63}$")

    def test_a_partial_genre_answer_says_so(self):
        self.fake.routes[GENRE] = {"json": dict(fixture("genre"), partial=True)}
        self.boot()
        self.assertEqual(self.browse(BROWSE_GENRE)["source"], "partial")

    def test_the_name_is_the_genre_name(self):
        for genre, want in (({"id": 28, "name": "A\nB"}, "A B"), ({"id": 28, "name": "g" * 90}, "g" * 60)):
            with self.subTest(genre=genre):
                self.fake.routes[GENRE] = {"json": dict(fixture("genre"), genre=genre)}
                self.boot()
                self.age += 1000
                self.assertEqual(self.browse(BROWSE_GENRE)["name"], want)

    def test_a_malformed_answer_is_unusable(self):
        good = fixture("genre")
        for value in (dict(good, genre=None), dict(good, genre={"id": 28}), dict(good, genre={"name": ""}),
                      dict(good, rows=None), dict(good, rows="x"), {k: v for k, v in good.items() if k != "rows"},
                      [], None):
            with self.subTest(value=value):
                self.fake.routes[GENRE] = {"json": value}
                self.boot()
                with self.assertLogs(LOG):
                    status, body = self.get(BROWSE_GENRE)
                self.assertEqual((status, body["error"]["code"]), (503, "upstream_unavailable"))

    def test_no_usable_rows_is_a_valid_nothing(self):
        self.fake.routes[GENRE] = {"json": dict(fixture("genre"), rows=[])}
        self.boot()
        body = self.browse(BROWSE_GENRE)
        self.assertEqual((body["rows"], body["titles"], body["name"]), ([], {}, "Example Genre"))

    def test_the_answer_is_within_the_cap_for_a_big_upstream(self):
        long = "word " * 300
        value = fixture("genre")
        rows = []
        for r in range(8):
            listed = many(20, 10000 + r * 100)
            for entry in listed:
                art = "https://image.tmdb.org/t/p/%s/" + "a" * 70 + ".jpg"
                entry.update(name="Film " + "x" * 190, overview=long, poster=art % "w342", backdrop=art % "w1280",
                             card_art=art % "w780", card_logo=art % "w500")
            rows.append({"id": "r%d" % r, "type": "popular", "title": "Row %d" % r, "items": listed})
        value["rows"] = rows
        self.fake.routes[GENRE] = {"json": value}
        self.boot()
        status, headers, body = self.request(BROWSE_GENRE)
        self.assertEqual(status, 200)
        self.assertLessEqual(len(body), 120 * KIB)
        answer = json.loads(body)
        self.assertEqual(len(answer["rows"]), 6)
        self.assertEqual(answer["source"], "partial")  # items were trimmed to fit
        self.assertGreater(len(body), 100 * KIB)
        for row in answer["rows"]:
            self.assertTrue(row["items"])
        self.assertEqual({entry["id"] for row in answer["rows"] for entry in row["items"]}, set(answer["titles"]))

    def test_all_and_kind_pass_through(self):
        self.fake.routes[genre_path("all", 28)] = {"json": fixture("genre")}
        self.boot()
        self.assertEqual(self.browse("/tv/v2/browse?type=all&genre=28")["type"], "all")
        self.assertEqual(self.asked(), [genre_path("all", 28)])


class MissingTest(BrowseCase):
    def test_upstream_404_is_not_found(self):
        self.boot()
        for path in ("/tv/v2/browse?type=movies&cat=nosuch", ):
            with self.assertLogs(LOG):
                status, body = self.get(path)
            self.assertEqual((status, body["error"]["code"], body["error"]["retryable"]), (404, "not_found", False))
            self.assertEqual(body["error"]["message"], "Not found.")

    def test_upstream_400_for_a_genre_is_not_found(self):
        # HolyArrs answers 400 for a genre id that is not a TMDB genre of that type.
        self.fake.routes[genre_path("all", 10751)] = {"status": 400, "json": {"error": "genre must be x"}}
        self.boot()
        with self.assertLogs(LOG):
            status, body = self.get("/tv/v2/browse?type=all&genre=10751")
        self.assertEqual((status, body["error"]["code"]), (404, "not_found"))

    def test_a_missing_answer_is_not_cached_as_good_and_a_copy_does_not_hide_it(self):
        self.boot()
        self.assertEqual(self.get(BROWSE_CAT)[0], 200)
        self.age += 130
        self.fake.routes[CAT] = {"status": 404}
        with self.assertLogs(LOG):
            self.assertEqual(self.get(BROWSE_CAT)[0], 404)
        self.fake.routes[CAT] = {"json": fixture("category")}
        self.assertEqual(self.get(BROWSE_CAT)[0], 200)

    def test_a_missing_answer_drops_the_old_good_copy(self):
        server = self.boot()
        self.assertEqual(self.get(BROWSE_CAT)[0], 200)
        self.age += 130
        self.fake.routes[CAT] = {"status": 404}
        with self.assertLogs(LOG):
            self.assertEqual(self.get(BROWSE_CAT)[0], 404)
        self.assertNotIn("browse cat movies example-set", server.browses.cache)
        self.age += 130
        self.fake.routes[CAT] = {"status": 500}
        with self.assertLogs(LOG):
            self.assertEqual(self.get(BROWSE_CAT)[0], 503)

    def test_an_expected_400_or_404_is_not_a_warning(self):
        self.fake.routes[genre_path("all", 10751)] = {"status": 400}
        self.fake.routes[category_path("movies", "nosuch")] = {"status": 404}
        self.boot()
        for path in ("/tv/v2/browse?type=all&genre=10751", "/tv/v2/browse?type=movies&cat=nosuch"):
            with self.subTest(path=path), self.assertLogs(LOG, "INFO") as logged:
                self.assertEqual(self.get(path)[0], 404)
            self.assertEqual([r.levelname for r in logged.records], ["INFO"], logged.output)

    def test_outages_are_503_retryable(self):
        self.boot()
        for reply in ({"status": 500}, {"status": 502}, {"status": 429}, {"status": 401}, {"status": 403},
                      {"body": b"not json"}, {"claim": 99, "body": b"{}"}):
            with self.subTest(reply=reply):
                self.age += 1000
                self.fake.routes[CAT] = reply
                with self.assertLogs(LOG):
                    status, body = self.get(BROWSE_CAT)
                self.assertEqual((status, body["error"]["code"], body["error"]["retryable"]),
                                 (503, "upstream_unavailable", True))

    def test_a_key_refused_drops_the_copy(self):
        self.boot()
        self.assertEqual(self.get(BROWSE_CAT)[0], 200)
        self.age += 130
        self.fake.routes[CAT] = {"status": 403}
        with self.assertLogs(LOG):
            self.assertEqual(self.get(BROWSE_CAT)[0], 503)
        with self.assertLogs(LOG):
            self.assertEqual(self.get(BROWSE_CAT)[0], 503)

    def test_no_key_is_503_without_a_call(self):
        self.start(self.fake.url, key=None)
        with self.assertLogs(LOG):
            status, body = self.get(BROWSE_CAT)
        self.assertEqual(status, 503)
        self.assertEqual(self.fake.requests, [])


class CacheTest(BrowseCase):
    def test_a_repeat_is_served_from_the_cache_until_it_is_old(self):
        self.boot()
        self.browse()
        self.browse()
        self.assertEqual(self.asked(), [CAT])
        self.age += 119
        self.browse()
        self.assertEqual(self.asked(), [CAT])
        self.age += 2
        self.browse()
        self.assertEqual(self.asked(), [CAT, CAT])

    def test_an_old_copy_is_served_stale_when_the_upstream_fails(self):
        self.boot()
        first = self.browse()
        self.age += 500
        self.fake.routes[CAT] = {"status": 500}
        with self.assertLogs(LOG):
            body = self.browse()
        self.assertEqual((body["source"], body["generated_at"]), ("stale", first["generated_at"]))
        self.age += 24 * 3600
        with self.assertLogs(LOG):
            self.assertEqual(self.get(BROWSE_CAT)[0], 503)

    def test_each_target_is_its_own_part(self):
        self.boot()
        self.browse()
        self.browse(BROWSE_GENRE)
        self.assertEqual(self.asked(), sorted([CAT, GENRE]))
        self.assertIn("browse cat movies example-set", self.server_cache())
        self.assertIn("browse genre movies 28", self.server_cache())

    def server_cache(self):
        return list(self.server.browses.cache)

    def boot(self, **options):
        self.server = super().boot(**options)
        return self.server

    def test_browse_has_its_own_cache_not_the_home_or_search_one(self):
        self.boot()
        self.browse()
        self.assertEqual(list(self.server.browses.cache), ["browse cat movies example-set"])
        self.assertEqual(list(self.server.catalog.cache), [])
        self.assertEqual(list(self.server.searches.cache), [])

    def test_browse_is_bounded_at_64_and_cannot_push_home_out(self):
        import proxy
        self.assertEqual(proxy.BROWSE_ENTRIES, 64)
        self.boot()
        home = ("explore head all", (500.0, {"kept": True}, False))
        self.server.catalog.cache[home[0]] = home[1]
        for n in range(65):
            self.fake.routes[category_path("movies", "set-%d" % n)] = {"json": fixture("category")}
            self.assertEqual(self.get("/tv/v2/browse?type=movies&cat=set-%d" % n)[0], 200)
        self.assertEqual(len(self.server.browses.cache), 64)
        self.assertNotIn("browse cat movies set-0", self.server.browses.cache)
        self.assertEqual(dict(self.server.catalog.cache), {home[0]: home[1]})

    def test_concurrent_requests_share_one_call(self):
        import threading
        self.fake.routes[CAT] = dict(self.fake.routes[CAT], delay=0.3)
        self.boot()
        results = []
        threads = [threading.Thread(target=lambda: results.append(self.get(BROWSE_CAT)[0])) for _ in range(5)]
        for thread in threads:
            thread.start()
        for thread in threads:
            thread.join()
        self.assertEqual(results, [200] * 5)
        self.assertEqual(self.asked(), [CAT])


class HeadersTest(BrowseCase):
    def test_cors_for_the_null_origin_only(self):
        self.boot()
        for path in (BROWSE_CAT, BROWSE_GENRE):
            status, headers, body = self.request(path, headers=NULL)
            self.assertEqual(status, 200)
            self.assertEqual((headers["Access-Control-Allow-Origin"], headers["Vary"]), ("null", "Origin"))
            status, headers, body = self.request(path)
            self.assertEqual(status, 200)
            self.assertNotIn("Access-Control-Allow-Origin", headers)
            self.assertNotIn("Vary", headers)

    def test_content_headers(self):
        self.boot()
        status, headers, body = self.request(BROWSE_CAT, headers=NULL)
        self.assertEqual(headers["Content-Type"], "application/json; charset=utf-8")
        self.assertEqual(headers["X-Content-Type-Options"], "nosniff")
        self.assertEqual(int(headers["Content-Length"]), len(body))
        self.assertNotIn("Access-Control-Allow-Credentials", headers)

    def test_errors_carry_cors_for_null_too(self):
        self.boot()
        for path, want in (("/tv/v2/browse?type=movies&cat=A", 400), ("/tv/v2/browse?type=movies&cat=nosuch", 404)):
            with self.subTest(path=path):
                status, headers, body = self.request(path, headers=NULL)
                self.assertEqual((status, headers.get("Access-Control-Allow-Origin")), (want, "null"))

    def test_other_origins_hosts_and_methods_are_refused(self):
        self.boot()
        self.assertEqual(self.request(BROWSE_CAT, headers=[("Origin", "http://evil.test")])[0], 403)
        self.assertEqual(self.request(BROWSE_CAT, headers=[("Origin", "null"), ("Origin", "null")])[0], 403)
        self.assertEqual(self.request(BROWSE_CAT, host="evil.test")[0], 403)
        self.assertEqual(self.request(BROWSE_CAT, host="")[0], 403)
        self.assertEqual(self.fake.requests, [])

    def test_nothing_private_reaches_the_answer(self):
        self.boot()
        for path in (BROWSE_CAT, BROWSE_GENRE):
            status, headers, body = self.request(path)
            text = (body + json.dumps(headers).encode()).decode()
            for leak in (KEY, "SENTINELTRAILER", "api/v1", "image.tmdb.org", "127.0.0.1:%d" % 0 and "http://"):
                self.assertNotIn(leak, text)

    def test_the_other_routes_are_unchanged(self):
        self.boot()
        self.assertEqual(self.request("/tv/v2/search?type=all&q=ab", headers=NULL)[2][:1], b"{")
        self.assertEqual(self.request("/healthz")[0], 200)


if __name__ == "__main__":
    unittest.main()
