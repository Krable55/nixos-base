"""GET /tv/v2/home and /tv/v2/home/rows: the home.v2 contract."""
import json
import unittest

from explore_support import HEAD, HOME2, STRIP, TAIL, TOP, ExploreCase, fixture
from support import CACHED, KEY, TMDB


class HomeShapeTest(ExploreCase):
    def test_head_rows_reference_titles_by_id(self):
        self.boot()
        body = self.home()
        self.assertEqual((body["schema_version"], body["type"], body["source"], body["generated_at"]),
                         (2, "shows", "live", "2026-01-15T12:00:00Z"))
        row = body["rows"][0]
        self.assertEqual(row, {"id": "top_picks", "type": "top_picks", "layout": "wide",
                               "heading": "Top picks for you", "subtitle": "Generic subtitle",
                               "items": [{"id": "show:101", "fresh": {"kind": "new_episode", "text": "New Episode"}},
                                         {"id": "show:102"}, {"id": "show:103"}]})
        self.assertEqual(body["titles"]["show:102"]["title"], "Example Show 102")
        self.assertIn(HEAD, self.asked())


class TitleTest(ExploreCase):
    def titles(self, *changes):
        """The titles, with their reference fields, when the first head row holds one item per change set."""
        items = self.items(9, len(changes))
        for value, change in zip(items, changes):
            value.update(change)
        self.upstream[HEAD]["head"] = [dict(self.upstream[HEAD]["head"][0], items=items)]
        self.upstream[HEAD]["hero"] = []
        self.boot()
        body = self.home()
        return [dict(body["titles"][entry["id"]], **{k: v for k, v in entry.items() if k != "id"})
                for entry in body["rows"][0]["items"]]

    def test_a_full_title(self):
        self.boot()
        self.assertEqual(self.home()["titles"]["show:101"], {
            "title": "Example Show 101", "kind": "show", "year": 2020, "summary": "Generic summary 101.",
            "genres": ["Drama", "Mystery"], "poster": "/img/t/w342/poster101.jpg",
            "backdrop": "/img/t/w1280/backdrop101.jpg", "card_art": "/img/t/w780/card101.jpg",
            "card_logo": "/img/t/w500/logo101.png", "art_has_title": True, "mark": "available",
            "trailer": True})

    def test_artwork_is_resized_per_field_and_foreign_urls_are_dropped(self):
        resized, cached, foreign = self.titles(
            {"poster": TMDB + "original/a.jpg", "backdrop": TMDB + "w780/b.jpg",
             "card_art": "/api/v1/artwork/tmdb/original/c.jpg", "card_logo": TMDB + "original/d.png"},
            {"poster": "/api/v1/artwork/" + CACHED},
            {"poster": "https://evil.test/a.jpg", "backdrop": TMDB + "w1280/a.jpg?sig=SENTINEL",
             "card_art": "/api/v1/artwork/../auth/me", "card_logo": TMDB + "w500/d.svg", "art_has_title": True})
        self.assertEqual([resized[name] for name in ("poster", "backdrop", "card_art", "card_logo")],
                         ["/img/t/w342/a.jpg", "/img/t/w1280/b.jpg", "/img/t/w780/c.jpg", "/img/t/w500/d.png"])
        self.assertEqual(cached["poster"], "/img/c/" + CACHED)
        self.assertFalse({"poster", "backdrop", "card_art", "card_logo", "art_has_title"} & set(foreign))

    def test_text_caps(self):
        long, short = self.titles(
            {"overview": "word " * 100, "genres": ["g" * 40, 7, "", "Two", "Three", "Four"],
             "name": "n" * 300, "fresh": {"kind": "something_new", "text": "t" * 40}},
            {"overview": "x" * 320})
        self.assertEqual(long["summary"], "word " * 63 + "word\u2026")
        self.assertLessEqual(len(long["summary"]), 320)
        self.assertEqual(long["genres"], ["g" * 24, "Two", "Three"])
        self.assertEqual(len(long["title"]), 200)
        self.assertEqual(long["fresh"], {"kind": "something_new", "text": "t" * 24})
        self.assertEqual(short["summary"], "x" * 320)

    def test_marks(self):
        cases = (({"in_library": True}, "available"), ({"owned_on": ["Server"]}, "available"),
                 ({"ask": {"state": "asked"}}, "requested"), ({"ask": {"state": "approved"}}, "requested"),
                 ({"ask": {"state": "turned_down"}}, "declined"), ({"ask": {"state": "available"}}, "available"),
                 ({"ask": {"state": "unheard_of"}}, None), ({"ask": "asked"}, None), ({}, None))
        plain = {"in_library": False, "ask": None, "art_has_title": False}
        found = self.titles(*[dict(plain, **change) for change, _ in cases])
        self.assertEqual([title.get("mark") for title in found], [mark for _, mark in cases])

    def test_wrong_optional_fields_are_removed_alone(self):
        value, = self.titles({"year": "2020", "genres": "Drama", "overview": 5, "trailer_key": "",
                              "fresh": {"kind": "Bad Kind", "text": "x"}, "art_has_title": "yes",
                              "ask": None, "in_library": "yes"})
        self.assertEqual(value, {"title": "Example Show 101", "kind": "show", "summary": "",
                                 "poster": "/img/t/w342/poster101.jpg",
                                 "backdrop": "/img/t/w1280/backdrop101.jpg",
                                 "card_art": "/img/t/w780/card101.jpg",
                                 "card_logo": "/img/t/w500/logo101.png", "art_has_title": False})

    def test_unusable_items_are_dropped(self):
        items = self.items(9, 1)
        del items[0]["fresh"]
        for change in ({"tmdb_id": "0"}, {"tmdb_id": 5}, {"tmdb_id": "1/2"}, {"kind": "artist"}, {"name": " "}):
            items.append(dict(items[0], **change))
        items += ["not an item", None]
        self.upstream[HEAD]["head"] = [dict(self.upstream[HEAD]["head"][0], items=items)]
        self.upstream[HEAD]["hero"] = []
        self.boot()
        self.assertEqual(self.home()["rows"][0]["items"], [{"id": "show:9001"}])

    def test_no_key_upstream_url_or_private_field_is_sent(self):
        self.boot()
        _, _, raw = self.request(HOME2)
        text = raw.decode()
        for secret in (KEY, "SENTINEL", "424242", "http", "api/v1", "tmdb.org", "trailer_key", "title_id",
                       "in_library", self.fake.url):
            self.assertNotIn(secret, text)
        self.assertEqual({headers["x-api-key"] for _, headers in self.fake.requests}, {KEY})


class RowTest(ExploreCase):
    def body(self, head=None, tail=None):
        if head is not None:
            self.upstream[HEAD]["head"] = head
        if tail is not None:
            self.upstream[TAIL]["rows"] = tail
        self.boot()
        return self.home()

    def row(self, ident="genre:drama", count=1, **changes):
        return dict({"id": ident, "type": "genre", "title": "Generic row", "items": self.items(9, count)}, **changes)

    def test_the_tail_fills_the_head_to_six_rows(self):
        body = self.body()
        self.assertEqual([row["id"] for row in body["rows"]],
                         ["top_picks", "top_services", "because_have:show:101", "trending", "genre:drama", "returning",
                          "best"])
        self.assertTrue(body["more"])

    def test_a_long_head_gives_six_rows_and_hidden_rows_never_show(self):
        head = [self.row("hidden", type="hidden")] + [self.row("row%d" % n) for n in range(8)]
        body = self.body(head=head)
        self.assertEqual([row["id"] for row in body["rows"]], ["row%d" % n for n in range(6)])

    def test_more_follows_the_tail(self):
        self.upstream[TAIL].update(more=False, rows=self.upstream[TAIL]["rows"][:3])
        self.assertFalse(self.body()["more"])

    def test_item_caps_and_empty_rows(self):
        rows = [self.row("empty", count=0), self.row("many", count=25),
                self.row("twice", items=self.items(8, 1) * 2)]
        body = self.body(head=rows, tail=[])
        self.assertEqual([(row["id"], len(row["items"])) for row in body["rows"]], [("many", 20), ("twice", 1)])

    def test_row_ids_are_derived_safe_and_unique(self):
        ids = ["Genre:Drama & More", "genre:drama---more", "__x", "a" * 80, "a" * 80, "!!!", 7]
        rows = [self.row(ident) for ident in ids]
        got = [row["id"] for row in self.body(head=rows, tail=[])["rows"]]
        # A repeated upstream id is one row. Changed ids carry a digest of the upstream one.
        self.assertEqual(len(got), 5)
        self.assertEqual(got[1], "genre:drama---more")
        for ident, start in zip(got, ("genre:drama-more-", "genre:drama---more", "x-", "a" * 53 + "-", "row-")):
            self.assertTrue(ident.startswith(start), ident)
            self.assertRegex(ident, r"^[a-z0-9][a-z0-9_:-]{0,63}$")

    def test_row_text_and_type(self):
        rows = [self.row("long", title="h" * 90, subtitle="s" * 100, wide=False),
                self.row("new", type="not_yet_invented"), self.row("untitled", title=" "),
                self.row("badtype", type="Bad Type"), "not a row", self.row("noitems", items="x")]
        got = self.body(head=rows, tail=[])["rows"]
        self.assertEqual([row["id"] for row in got], ["long", "new"])
        self.assertEqual((got[0]["heading"], got[0]["subtitle"]), ("h" * 60, "s" * 80))
        self.assertNotIn("subtitle", got[1])
        # Every movie and show row draws wide cards on the web, whatever its "wide" flag says.
        self.assertEqual([(row["type"], row["layout"]) for row in got],
                         [("genre", "wide"), ("not_yet_invented", "wide")])

    def test_only_referenced_titles_are_sent(self):
        self.upstream[HEAD]["hero"] = []
        body = self.body(head=[self.row("many", count=25)], tail=[])
        wanted = {entry["id"] for row in body["rows"] for entry in row["items"]}
        wanted |= {entry["id"] for entry in body.get("hero", [])}
        self.assertEqual(set(body["titles"]), wanted)

    def test_a_later_copy_fills_what_the_first_lacked(self):
        sparse = self.items(9, 1)[0]
        full = dict(sparse, overview="Later summary.")
        del sparse["backdrop"]
        sparse["overview"] = ""
        body = self.body(head=[self.row("one", items=[sparse]), self.row("two", items=[full])], tail=[])
        title = body["titles"]["show:9001"]
        self.assertEqual((title["summary"], "backdrop" in title), ("Later summary.", True))

    def test_no_row_at_all_is_unavailable(self):
        self.upstream[HEAD]["head"] = []
        self.upstream[TAIL]["rows"] = []
        self.boot()
        self.assertEqual(self.get()[0], 503)


class HeroTest(ExploreCase):
    def hero(self, items, **head):
        self.upstream[HEAD].update(head, hero=items)
        self.boot()
        return self.home()

    def test_hero_titles_come_first_with_their_badges(self):
        self.boot()
        body = self.home()
        # 201 shares both taste genres it was given; 202 shares only one of three.
        self.assertEqual(body["hero"], [{"id": "show:201", "badge": "Picked for you"}, {"id": "show:202"}])
        self.assertEqual(list(body["titles"])[:3], ["show:201", "show:202", "show:101"])

    def test_a_new_season_outranks_taste(self):
        fresh = {"kind": "new_season", "text": "New Season"}
        item = dict(self.items(9, 1)[0], fresh=fresh)
        self.assertEqual(self.hero([item])["hero"], [{"id": "show:9001", "badge": "New season", "fresh": fresh}])

    def test_a_short_taste_needs_one_match(self):
        self.assertEqual(self.hero(self.items(9, 1), taste=["Drama"])["hero"][0]["badge"], "Picked for you")

    def test_no_taste_no_badge(self):
        item = self.items(9, 1)[0]
        del item["fresh"]
        self.assertEqual(self.hero([item], taste=None)["hero"], [{"id": "show:9001"}])

    def test_at_most_six_distinct(self):
        items = self.items(9, 8)
        body = self.hero(items[:1] + items, taste=[])
        self.assertEqual([entry["id"] for entry in body["hero"]], ["show:900%d" % n for n in range(1, 7)])

    def test_without_an_upstream_hero_the_first_backdrop_serves(self):
        first, second = self.items(8, 2)
        del first["backdrop"]
        self.upstream[HEAD]["head"] = [dict(self.upstream[HEAD]["head"][0], items=[first, second])]
        self.assertEqual(self.hero([])["hero"], [{"id": "show:8002"}])


class StripTest(ExploreCase):
    def strip(self, tiles=None):
        if tiles is not None:
            self.upstream[STRIP]["tiles"] = tiles
        self.boot()
        return self.home()["strip"]

    def tile(self, name="Cozy", **changes):
        return dict(self.upstream[STRIP]["tiles"][0], name=name, category="", **changes)

    def test_tiles(self):
        self.assertEqual(self.strip(), [
            {"id": "mood:cozy", "kicker": "Mood", "label": "Cozy", "art": "/img/t/w780/tile1.jpg",
             "to": {"type": "shows", "cat": "cozy"}},
            {"id": "genre:family", "kicker": "Genre", "label": "Family", "art": "/img/t/w780/tile2.jpg",
             "to": {"type": "shows", "genre": 2}}])
        self.assertIn(STRIP, self.asked())

    def test_every_section_has_the_web_kicker(self):
        kickers = {"genres": "Genre", "moods": "Mood", "stories": "Story", "worlds": "World", "eras": "Era",
                   "world": "Around the world", "collections": "Collection", "new_thing": "Browse"}
        got = self.strip([self.tile("Name %d" % n, section=name) for n, name in enumerate(kickers)])
        self.assertEqual([tile["kicker"] for tile in got], list(kickers.values()))

    def test_caps_unique_ids_and_bad_tiles(self):
        tiles = [self.tile("n" * 50, backdrop="https://evil.test/a.jpg"), self.tile(" "), "x",
                 self.tile("Same"), self.tile("Same"), self.tile("!!!")]
        tiles += [self.tile("More %d" % n) for n in range(20)]
        got = self.strip(tiles)
        self.assertEqual(len(got), 12)
        self.assertEqual((got[0]["label"], "art" in got[0]), ("n" * 32, False))
        ids = [tile["id"] for tile in got]
        self.assertEqual(ids[1:4], ["mood:same", "mood:same-2", "mood"])
        for ident in ids:
            self.assertRegex(ident, r"^[a-z0-9][a-z0-9_:-]{0,63}$")


class TopServicesTest(ExploreCase):
    def top(self, **changes):
        """The top row, with the first service changed."""
        self.upstream[TOP]["services"][0].update(changes)
        self.boot()
        body = self.home()
        return next((row for row in body["rows"] if row["type"] == "top_services"), None), body

    def test_the_default_service_fills_the_marker_row(self):
        row, body = self.top()
        self.assertEqual(body["rows"][1], row)
        self.assertEqual(row, {"id": "top_services", "type": "top_services", "layout": "ranked",
                               "heading": "Trending shows on streaming", "subtitle": "Trending now on Netflix",
                               "service": {"id": 8, "name": "Netflix"}, "attribution": "Generic attribution",
                               "items": [{"id": "show:301", "rank": 1}, {"id": "show:101", "rank": 2}]})
        self.assertEqual(body["titles"]["show:301"]["title"], "Example Show 301")
        # The ranked copy of 101 has no summary or backdrop; the Library copy keeps them.
        self.assertEqual(body["titles"]["show:101"]["summary"], "Generic summary 101.")
        self.assertIn("backdrop", body["titles"]["show:101"])
        self.assertEqual([r["type"] for r in body["rows"]][:3], ["top_picks", "top_services", "because_have"])
        self.assertEqual(len(body["rows"]), 7)  # six, and the streaming row
        self.assertIn(TOP, self.asked())

    def test_a_list_that_is_not_a_ranking_has_no_numbers(self):
        row, _ = self.top(ranked=False, source="tmdb-popular")
        self.assertEqual((row["layout"], row["subtitle"], row["items"][0]),
                         ("poster", "Popular on Netflix", {"id": "show:301"}))

    def test_an_old_list_does_not_say_now(self):
        self.assertEqual(self.top(age_seconds=86400)[0]["subtitle"], "Trending on Netflix")

    def test_ten_ranked_items_with_usable_ranks(self):
        items = [dict(value, rank=rank) for value, rank in zip(self.items(9, 14), [1, 0, "3", 99] + [5] * 10)]
        row, _ = self.top(items=items, name="N" * 60)
        self.assertEqual([entry["rank"] for entry in row["items"]], [1, 2, 3, 4, 5, 5, 5, 5, 5, 5])
        self.assertEqual(len(row["service"]["name"]), 32)

    def test_an_unusable_first_service_is_passed_over(self):
        for change in ({"items": []}, {"service": 0}, {"service": "8"}, {"name": ""}):
            self.upstream[TOP] = fixture("service-top")
            self.upstream[TOP]["services"][0].update(change)
            self.fake.routes[TOP] = {"json": self.upstream[TOP]}
            self.boot()
            row = self.home()["rows"][1]
            self.assertEqual(row["service"], {"id": 337, "name": "Disney+"}, change)

    def test_no_service_drops_the_row_without_calling_it_partial(self):
        self.upstream[TOP]["services"] = []
        self.boot()
        body = self.home()
        self.assertNotIn("top_services", [row["type"] for row in body["rows"]])
        self.assertEqual((body["source"], len(body["rows"])), ("live", 6))


if __name__ == "__main__":
    unittest.main()


class StripTargetTest(ExploreCase):
    """A tile's optional "to" comes from the upstream fields, never from the tile id."""

    def strip(self, tiles, kind="shows"):
        for name, part in (("head", HEAD), ("tail", TAIL), ("service-top", TOP)):
            self.fake.routes[part.replace("type=shows", "type=" + kind)] = {"json": fixture(name)}
        self.fake.routes[STRIP.replace("type=shows", "type=" + kind)] = {
            "json": dict(fixture("strip"), type=kind, tiles=tiles)}
        self.boot()
        return self.home("/tv/v2/home?type=" + kind)["strip"]

    def tile(self, name="Cozy", **changes):
        return dict(dict(fixture("strip")["tiles"][0], name=name, category="", genre=0), **changes)

    def to(self, home="shows", **fields):
        got = self.strip([self.tile(**fields)], home)
        self.assertEqual(len(got), 1)
        return got[0].get("to")

    def test_a_category_gives_cat_and_the_home_type(self):
        for kind in ("all", "movies", "shows"):
            with self.subTest(kind=kind):
                self.assertEqual(self.to(kind, category="super-heroes2"), {"type": kind, "cat": "super-heroes2"})

    def test_a_mood_tile_gets_no_target(self):
        for kind in ("all", "movies", "shows"):
            with self.subTest(kind=kind):
                self.assertIsNone(self.to(kind, mood="cozy", category="a-b"))
                self.assertIsNone(self.to(kind, mood="cozy", genre=28, kind="movie"))
        self.assertEqual(self.to("movies", mood="", genre=28), {"type": "movies", "genre": 28})

    def test_a_category_is_taken_as_sent_not_from_the_id(self):
        got = self.strip([self.tile("Same Name", category="a-b"), self.tile("Same Name", category="a-b"),
                          self.tile("Other", category="c0")])
        self.assertEqual([tile["id"] for tile in got], ["mood:a-b", "mood:a-b-2", "mood:c0"])
        self.assertEqual([tile["to"]["cat"] for tile in got], ["a-b", "a-b", "c0"])

    def test_a_category_wins_over_a_genre(self):
        self.assertEqual(self.to(category="cozy", genre=28, kind="movie"), {"type": "shows", "cat": "cozy"})

    def test_a_genre_under_a_kind_home_has_the_home_type(self):
        self.assertEqual(self.to("movies", genre=28, kind="movie"), {"type": "movies", "genre": 28})
        self.assertEqual(self.to("shows", genre=10759, kind="show"), {"type": "shows", "genre": 10759})

    def test_a_genre_under_all_follows_both_then_kind(self):
        self.assertEqual(self.to("all", genre=28, kind="movie", both=True), {"type": "all", "genre": 28})
        self.assertEqual(self.to("all", genre=28, kind="show", both=True), {"type": "all", "genre": 28})
        self.assertEqual(self.to("all", genre=28, kind="movie"), {"type": "movies", "genre": 28})
        self.assertEqual(self.to("all", genre=18, kind="show"), {"type": "shows", "genre": 18})
        self.assertEqual(self.to("all", genre=18, kind="show", both=False), {"type": "shows", "genre": 18})
        self.assertEqual(self.to("all", genre=18, kind="show", both="true"), {"type": "shows", "genre": 18})
        self.assertEqual(self.to("all", genre=18, kind="show", both=1), {"type": "shows", "genre": 18})

    def test_a_genre_under_all_without_a_usable_kind_has_no_target(self):
        for kind in ("artist", "", None, 5, ["movie"]):
            with self.subTest(kind=kind):
                self.assertIsNone(self.to("all", genre=28, kind=kind))

    def test_an_invalid_category_falls_to_the_genre_or_none(self):
        for bad in ("Cozy", "a_b", "a b", "a/b", "x" * 41, "é", "a.b", "-" * 41, 5, ["a"], {"a": 1}, None, True):
            with self.subTest(category=bad):
                self.assertIsNone(self.to(category=bad))
                self.assertEqual(self.to(category=bad, genre=28), {"type": "shows", "genre": 28})

    def test_a_category_of_the_greatest_length_is_kept(self):
        self.assertEqual(self.to(category="a" * 40)["cat"], "a" * 40)
        self.assertEqual(self.to(category="-" * 40)["cat"], "-" * 40)

    def test_only_a_genre_integer_in_range_counts(self):
        for good in (1, 28, 999999):
            self.assertEqual(self.to(genre=good), {"type": "shows", "genre": good})
        for bad in (0, -1, 1000000, 1.5, 28.0, "28", True, False, None, [28], {"id": 28}, 10 ** 30):
            with self.subTest(genre=bad):
                self.assertIsNone(self.to(genre=bad))

    def test_a_tile_without_either_has_no_target_key(self):
        got = self.strip([self.tile()])
        self.assertNotIn("to", got[0])
        self.assertEqual(set(got[0]), {"id", "kicker", "label", "art"})

    def test_every_target_matches_the_browse_route(self):
        import re
        import explore
        browse = next(pattern for name, pattern in explore.ROUTES if name == "browse")
        tiles = [self.tile("T%d" % n, category=c, genre=g, kind=k) for n, (c, g, k) in enumerate(
            [("holiday", 0, "movie"), ("", 28, "movie"), ("big-city", 0, "show"), ("", 10751, "show")])]
        for kind in ("all", "movies", "shows"):
            for tile in self.strip(tiles, kind):
                to = tile["to"]
                query = "type=%s&%s" % (to["type"], "cat=%s" % to["cat"] if "cat" in to else "genre=%d" % to["genre"])
                self.assertTrue(browse.fullmatch("/tv/v2/browse?" + query), query)

    def test_the_home_cache_keeps_the_target_per_type(self):
        shows = self.strip([self.tile(category="cozy")], "shows")
        self.assertEqual(shows[0]["to"]["type"], "shows")
