"""GET /tv/v2/browse/section: targets, tiles, hues, building, failures, caps, headers."""
import copy
import json
import unittest

import browse_support  # noqa: F401  puts the package on the path
import explore
from browse_support import NULL, BrowseCase, fixture
from support import KEY

LOG = "holyarrs-tv-proxy"
KINDS = ("all", "movies", "shows")
SECTIONS = ("genres", "moods", "stories", "worlds", "eras", "world", "collections")
ART = "https://image.tmdb.org/t/p/w1280/"
REFUSED = (
    "", "type=movies", "section=genres", "section=genres&type=movies", "type=movies&section=",
    "type=movies&section=Genres", "type=movies&section=GENRES", "type=movies&section=unknown",
    "type=movies&section=genres&x=1", "type=movies&section=genres&section=moods",
    "type=movies&type=shows&section=genres", "type=music&section=genres", "type=Movies&section=genres",
    "type=movies&section=gen%72es", "type=movies&section=genres%00", "type=movies&section=genres&",
    "type=movies&&section=genres", "type=movies&section=genres#x", "type=movies&section=genres?x",
    "type=movies&section=genres/", "type=movies&section=../genres", "TYPE=movies&section=genres",
    "type=movies&SECTION=genres", "type=movies&section=genre", "type=movies&section=genres+",
    "type=movies&cat=genres", "type=movies&section=genres&cat=a")


def index_path(kind):
    return "/api/v1/explore/browse?type=" + kind


def section_path(kind, section):
    return "/api/v1/explore/browse/section?type=%s&section=%s" % (kind, section)


def route(kind="movies", section="genres"):
    return "/tv/v2/browse/section?type=%s&section=%s" % (kind, section)


def tile(name, category=None, genre=0, kind="movie", art="x.jpg", **extra):
    out = {"kind": kind, "genre": genre, "genre_name": name, "name": name, "backdrop": ART + art,
           "from": "Example Title", "count": 12}
    if category is not None:
        out.update(category=category, section="genres")
    out.update(extra)
    return out


class SectionCase(BrowseCase):
    def setUp(self):
        super().setUp()
        self.index = fixture("index")
        self.section = fixture("section")
        for kind in KINDS:
            self.fake.routes[index_path(kind)] = {"json": self.index}
            for section in SECTIONS:
                self.fake.routes[section_path(kind, section)] = {"json": self.section}

    def serve(self, kind="movies", section="genres", index=None, tiles=None, **extra):
        if index is not None:
            self.fake.routes[index_path(kind)] = {"json": index}
        if tiles is not None:
            self.fake.routes[section_path(kind, section)] = {"json": dict(self.section, tiles=tiles, **extra)}
        self.boot()
        return self.browse(route(kind, section))


class TargetTest(SectionCase):
    def test_all_21_pairs_are_served_with_one_index_and_one_section_call(self):
        self.boot()
        for kind in KINDS:
            for section in SECTIONS:
                with self.subTest(kind=kind, section=section):
                    body = self.browse(route(kind, section))
                    self.assertEqual((body["type"], body["section"], body["schema_version"]), (kind, section, 2))
                    self.assertIn(section_path(kind, section), self.asked())
        self.assertEqual(len(self.fake.requests), 3 + 21)

    def test_everything_else_is_400_and_never_reaches_holyarrs(self):
        self.boot()
        for query in REFUSED:
            with self.subTest(query=query):
                status, body = self.get("/tv/v2/browse/section?" + query)
                self.assertEqual((status, body["error"]["code"]), (400, "bad_request"), query)
        self.assertEqual(self.get("/tv/v2/browse/section")[0], 404)
        self.assertEqual(self.get("/tv/v2/browse/section/")[0], 404)
        self.assertEqual(self.fake.requests, [])


class TileTest(SectionCase):
    def test_genres_is_fast_tiles_then_categories_in_upstream_order(self):
        body = self.serve("all")
        self.assertEqual([t["label"] for t in body["tiles"]],
                         ["Action", "Comedy", "Drama", "Science Fiction", "Sitcoms", "Soaps", "Kids"])
        self.assertEqual([t["id"] for t in body["tiles"]][:2], ["genres:action", "genres:comedy"])
        self.assertEqual(body["tiles"][4]["to"], {"type": "all", "cat": "sitcoms"})

    def test_a_kind_drops_the_other_kinds_fast_tile_and_all_keeps_both(self):
        movies = self.serve("movies")
        self.assertNotIn("Drama", [t["label"] for t in movies["tiles"]])
        self.assertEqual(movies["tiles"][0]["to"], {"type": "movies", "genre": 28})
        self.assertEqual(len(movies["tiles"]), 6)
        self.assertEqual(self.serve("all", index=self.index)["tiles"][2]["label"], "Drama")

    def test_other_sections_hold_only_their_own_tiles_and_no_fast_ones(self):
        body = self.serve("movies", "moods")
        self.assertEqual([t["label"] for t in body["tiles"]], ["Sitcoms", "Soaps", "Kids"])
        self.assertEqual(body["tiles"][0]["id"], "moods:sitcoms")

    def test_genre_targets_under_all_follow_both_then_kind(self):
        index = dict(self.index, tiles=[tile("A", genre=1, both=True), tile("B", genre=2, kind="movie"),
                                        tile("C", genre=3, kind="show"), tile("D", genre=4, kind="artist")])
        body = self.serve("all", index=index, tiles=[])
        self.assertEqual([t["to"] for t in body["tiles"]],
                         [{"type": "all", "genre": 1}, {"type": "movies", "genre": 2}, {"type": "shows", "genre": 3}])

    def test_a_category_tile_targets_its_category_and_moods_are_categories(self):
        body = self.serve("shows", "moods", tiles=[tile("Feel good", "feel-good", kind="show")])
        self.assertEqual(body["tiles"][0]["to"], {"type": "shows", "cat": "feel-good"})

    def test_a_mood_tile_a_tile_without_art_label_or_target_is_dropped(self):
        bad = [tile("Mood", mood="cozy", genre=5), dict(tile("NoArt", "noart"), backdrop=""),
               dict(tile("Off", "off"), backdrop="https://evil.test/x.jpg"), dict(tile("", "blank")),
               dict(tile("NoTarget", "Bad Id")), tile("Kept", "kept")]
        body = self.serve("movies", "moods", tiles=bad)
        self.assertEqual([t["label"] for t in body["tiles"]], ["Kept"])

    def test_art_is_w780_and_labels_are_bounded_and_ids_unique(self):
        names = ["Same", "Same", "Same!", "x" * 50]
        body = self.serve("movies", "moods", tiles=[tile(n, "c%d" % i, art="a%d.jpg" % i) for i, n in enumerate(names)])
        self.assertTrue(all(t["art"].startswith("/img/t/w780/") for t in body["tiles"]))
        self.assertEqual(len(body["tiles"][3]["label"]), 32)
        ids = [t["id"] for t in body["tiles"]]
        self.assertEqual(len(set(ids)), 4, ids)

    def test_sections_are_the_known_ids_in_upstream_order_at_most_seven(self):
        index = copy.deepcopy(self.index)
        index["sections"] = [{"id": "eras", "title": "Eras"}, {"id": "bogus", "title": "Bogus"}, {"id": 5},
                             {"id": "genres", "title": "Genres"}, {"id": "genres", "title": "Again"}] + [
            {"id": s, "title": s.title()} for s in SECTIONS[1:]]
        body = self.serve("movies", index=index)
        ids = [s["id"] for s in body["sections"]]
        self.assertEqual(ids[:2], ["eras", "genres"])
        self.assertLessEqual(len(ids), 7)
        self.assertEqual(set(body["sections"][0]), {"id", "heading"})
        self.assertEqual(body["sections"][0]["heading"], "Eras")

    def test_sixty_one_tiles_are_sixty_and_the_body_is_small(self):
        many = [tile("n" * 32 + str(i), "c%d" % i, art="a%d.jpg" % i) for i in range(61)]
        status, headers, body = self.raw(many)
        self.assertEqual(status, 200)
        self.assertEqual(len(json.loads(body)["tiles"]), 60)
        self.assertLess(len(body), 32 * 1024)

    def raw(self, tiles):
        self.serve("movies", "moods", tiles=tiles)
        return self.request(route("movies", "moods"))

    def test_an_empty_section_is_a_valid_nothing(self):
        body = self.serve("movies", "eras", tiles=[])
        self.assertEqual((body["tiles"], body["building"]), ([], False))
        self.assertEqual(body["source"], "live")

    def test_the_answer_has_no_unlisted_fields(self):
        body = self.serve()
        self.assertEqual(set(body), {"schema_version", "generated_at", "source", "type", "section", "building",
                                     "sections", "tiles"})
        self.assertEqual(set(body["tiles"][0]), {"id", "label", "hue", "art", "to"})


class HueTest(unittest.TestCase):
    def test_the_web_palette_by_name_case_insensitive(self):
        for name, hue in (("Sitcoms", "#b3123e"), ("Soaps", "#6d2a8a"), ("Kids", "#c2410c"), ("Teen", "#2c7a7b"),
                          ("Legal", "#3f6a8a"), ("Music", "#d0202a"), ("Spy", "#2c7a7b"), ("Scary", "#6d2a8a")):
            self.assertEqual(explore.tile_hue(name), hue, name)
            self.assertEqual(explore.tile_hue(name.upper()), hue)
        self.assertEqual(explore.TILE_HUES, (
            "#d0202a", "#b3123e", "#8e1f4f", "#6d2a8a", "#c2410c", "#9f1d35", "#3f6a8a", "#b91c1c", "#7a1d6b",
            "#2c7a7b", "#c0263f", "#a3402b"))

    def test_code_units_are_the_first_utf16_unit_per_code_point(self):
        # charCodeAt(0) of a code point above U+FFFF is its high surrogate.
        self.assertIn(explore.tile_hue("\U0001F600 fun"), explore.TILE_HUES)
        self.assertEqual(explore.tile_hue("\U0001F600"), explore.tile_hue("\ud83d"))


class HueInAnswerTest(SectionCase):
    def test_hue_is_from_the_label(self):
        body = self.serve("movies", "moods", tiles=[tile("Sitcoms", "sitcoms"), tile("Kids", "kids")])
        self.assertEqual([t["hue"] for t in body["tiles"]], ["#b3123e", "#c2410c"])


class BuildingTest(SectionCase):
    def building(self, **extra):
        self.fake.routes[section_path("movies", "genres")] = {"json": dict(self.section, tiles=[], building=True)}

    def test_building_genres_is_200_with_the_fast_tiles_only(self):
        self.building()
        self.boot()
        body = self.browse(route())
        self.assertTrue(body["building"])
        self.assertEqual([t["label"] for t in body["tiles"]], ["Action", "Comedy", "Science Fiction"])
        self.assertEqual(body["source"], "live")
        self.assertEqual(len(body["sections"]), 7)

    def test_building_another_section_has_no_tiles(self):
        self.fake.routes[section_path("movies", "moods")] = {"json": dict(self.section, tiles=[], building=True)}
        self.boot()
        body = self.browse(route("movies", "moods"))
        self.assertEqual((body["building"], body["tiles"]), (True, []))

    def test_building_is_never_kept_and_the_next_request_asks_again(self):
        self.building()
        self.boot()
        self.browse(route())
        self.browse(route())
        self.assertEqual(self.asked().count(section_path("movies", "genres")), 2)
        self.fake.routes[section_path("movies", "genres")] = {"json": self.section}
        body = self.browse(route())
        self.assertFalse(body["building"])
        self.assertEqual(len(body["tiles"]), 6)
        self.browse(route())
        self.assertEqual(self.asked().count(section_path("movies", "genres")), 3)
        self.assertEqual(self.asked().count(index_path("movies")), 1)


class FailureTest(SectionCase):
    def fail(self, path, **reply):
        self.fake.routes[path] = reply

    def test_no_index_is_503_retryable(self):
        for reply in ({"status": 500}, {"status": 404}, {"status": 400}, {"body": b"nope"}, {"json": {"tiles": 1}}):
            with self.subTest(reply=reply):
                self.fail(index_path("movies"), **reply)
                self.boot()
                with self.assertLogs(LOG):
                    status, body = self.get(route())
                self.assertEqual((status, body["error"]["code"], body["error"]["retryable"]),
                                 (503, "upstream_unavailable", True))

    def test_genres_with_a_failed_section_is_partial_with_the_fast_tiles(self):
        self.fail(section_path("movies", "genres"), status=500)
        self.boot()
        with self.assertLogs(LOG):
            body = self.browse(route())
        self.assertEqual((body["source"], body["building"]), ("partial", False))
        self.assertEqual([t["label"] for t in body["tiles"]], ["Action", "Comedy", "Science Fiction"])

    def test_another_section_failing_with_no_copy_is_503(self):
        self.fail(section_path("movies", "moods"), status=500)
        self.boot()
        with self.assertLogs(LOG):
            status, body = self.get(route("movies", "moods"))
        self.assertEqual((status, body["error"]["retryable"]), (503, True))

    def test_an_upstream_400_or_404_for_the_section_is_404(self):
        self.boot()
        for code in (400, 404):
            for section in ("genres", "moods"):
                with self.subTest(code=code, section=section):
                    self.fail(section_path("movies", section), status=code)
                    with self.assertLogs(LOG):
                        status, body = self.get(route("movies", section))
                    self.assertEqual((status, body["error"]["code"], body["error"]["retryable"]),
                                     (404, "not_found", False))

    def test_stale_copies_are_served_when_both_calls_fail(self):
        self.boot()
        first = self.browse(route())
        self.age += 130
        self.fail(index_path("movies"), status=500)
        self.fail(section_path("movies", "genres"), status=500)
        with self.assertLogs(LOG):
            body = self.browse(route())
        self.assertEqual((body["source"], body["generated_at"]), ("stale", first["generated_at"]))
        self.assertEqual(body["tiles"], first["tiles"])

    def test_a_refused_key_drops_the_section_copy_so_it_is_not_served_stale(self):
        self.boot()
        self.browse(route())
        self.age += 130
        self.fail(section_path("movies", "genres"), status=403)
        with self.assertLogs(LOG):
            self.assertEqual(self.browse(route())["source"], "partial")
        self.fail(section_path("movies", "genres"), status=500)
        with self.assertLogs(LOG):
            body = self.browse(route())
        self.assertEqual((body["source"], len(body["tiles"])), ("partial", 3))

    def test_a_refused_key_for_the_index_is_503(self):
        self.boot()
        self.browse(route())
        self.age += 130
        self.fail(index_path("movies"), status=403)
        with self.assertLogs(LOG):
            self.assertEqual(self.get(route())[0], 503)

    def test_a_missing_section_drops_the_old_copy(self):
        server = self.boot()
        self.browse(route("movies", "moods"))
        self.age += 130
        self.fail(section_path("movies", "moods"), status=404)
        with self.assertLogs(LOG):
            self.assertEqual(self.get(route("movies", "moods"))[0], 404)
        self.assertNotIn("browse section movies moods", server.browses.cache)

    def test_no_key_is_503_without_a_call(self):
        self.start(self.fake.url, key=None)
        with self.assertLogs(LOG):
            self.assertEqual(self.get(route())[0], 503)
        self.assertEqual(self.fake.requests, [])


class CacheTest(SectionCase):
    def test_parts_are_cached_120_seconds_and_named_publicly(self):
        server = self.boot()
        self.browse(route())
        self.browse(route())
        self.assertEqual(len(self.fake.requests), 2)
        self.assertEqual(set(server.browses.cache), {"browse index movies", "browse section movies genres"})
        self.age += 121
        self.browse(route())
        self.assertEqual(len(self.fake.requests), 4)

    def test_one_index_serves_every_section_of_a_type(self):
        self.boot()
        self.browse(route("movies", "genres"))
        self.browse(route("movies", "moods"))
        self.assertEqual(self.asked().count(index_path("movies")), 1)

    def test_section_parts_stay_within_the_browse_cache_bound(self):
        server = self.boot()
        for kind in KINDS:
            for section in SECTIONS:
                self.browse(route(kind, section))
        self.assertEqual(len(server.browses.cache), 24)


class HeadersTest(SectionCase):
    def test_cors_for_the_null_origin_only(self):
        self.boot()
        status, headers, body = self.request(route(), headers=NULL)
        self.assertEqual((status, headers["Access-Control-Allow-Origin"], headers["Vary"]), (200, "null", "Origin"))
        self.assertEqual(headers["Content-Type"], "application/json; charset=utf-8")
        status, headers, body = self.request(route())
        self.assertNotIn("Access-Control-Allow-Origin", headers)
        self.assertEqual(self.request("/tv/v2/browse/section?type=x", headers=NULL)[1]["Access-Control-Allow-Origin"], "null")
        self.assertEqual(self.request(route(), headers=[("Origin", "http://evil.test")])[0], 403)
        self.assertEqual(self.request(route(), host="evil.test")[0], 403)

    def test_only_get(self):
        self.boot()
        self.assertEqual(self.request(route(), method="POST", body=b"")[0], 405)

    def test_nothing_private_reaches_the_answer(self):
        self.boot()
        status, headers, body = self.request(route())
        text = (body + json.dumps(headers).encode()).decode()
        for leak in (KEY, "api/v1", "image.tmdb.org", "127.0.0.1", "http://", "https://"):
            self.assertNotIn(leak, text)

    def test_the_existing_routes_are_unchanged(self):
        self.boot()
        self.assertEqual(self.request("/healthz")[0], 200)
        self.assertEqual(self.request("/tv/v2/browse?type=movies&cat=example-set")[0], 200)
        self.assertEqual(self.request("/tv/v2/browse/")[0], 404)


if __name__ == "__main__":
    unittest.main()
