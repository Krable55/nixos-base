"""GET /tv/v2/new and /tv/v2/new/rows: validation, routing, page-0-first, ranks, caching, failures, privacy."""
import json
import os
import unittest

from support import FakeUpstream, ProxyCase, KEY  # first: it puts the proxy package on sys.path

import newpop

START = 1768478400
NULL = [("Origin", "null")]
KIB = 1024
SENTINELS = (b"SENTINEL", b"tmdb_vote", b"imdb_id", b"title_id", b"owned_on", b"trailer_key", b"state_label",
             b"requested_by", b'"rail"', b'"following"', b"services_set", b"image.tmdb.org", b"http")


def fixture(name):
    with open(os.path.join(os.path.dirname(__file__), "new", name + ".json")) as handle:
        return json.load(handle)


def clone(raw, number, **change):
    """A copy of an upstream ItemView under another tmdb_id."""
    return dict(raw, tmdb_id=str(number), name="Example %d" % number, **change)


def ranked_rows(raw):
    """page 0 with the contract's two ranked rows in front, 11 titles each (the proxy keeps 10)."""
    sample = raw["rows"][0]["items"]
    shows = [clone(sample[0], 700 + n, kind="show") for n in range(11)]
    movies = [clone(sample[0], 800 + n, kind="movie") for n in range(11)]
    return dict(raw, rows=[{"id": "np_top_shows", "title": "Top 10 new shows", "items": shows},
                           {"id": "np_top_movies", "title": "Top 10 new movies", "items": movies}]
                + raw["rows"][:3])


def up(kind="all", number=0):
    return "/api/v1/explore/new?type=%s&page=%d" % (kind, number)


class NewCase(ProxyCase):
    def setUp(self):
        self.fake = FakeUpstream(self)
        self.fake.routes[up()] = {"json": fixture("page0")}
        self.fake.routes[up("all", 1)] = {"json": fixture("page1")}
        self.age = 0

    def boot(self, **options):
        options.setdefault("now", lambda: START + self.age)
        options.setdefault("clock", lambda: 500.0 + self.age)
        options.setdefault("timeout", 5.0)  # generous: a loaded machine must not turn a good answer into a 503
        return self.start(self.fake.url, **options)

    def get(self, path, **request):
        status, headers, body = self.request(path, **request)
        return status, headers, body

    def ok(self, path="/tv/v2/new?type=all"):
        status, headers, body = self.get(path)
        self.assertEqual(status, 200, body)
        return json.loads(body)

    def asked(self):
        return [path for path, _ in self.fake.requests]


class ValidationTest(NewCase):
    GOOD = ("/tv/v2/new?type=all", "/tv/v2/new?type=movies", "/tv/v2/new?type=shows",
            "/tv/v2/new/rows?type=all&page=1", "/tv/v2/new/rows?type=shows&page=5")
    BAD = ("type=ALL", "type=movie", "type=", "type=all&x=1", "x=1&type=all", "type=all&type=all",
           "type=all&page=1", "type=all%20", "type=%61ll", "type=all&", "page=1&type=all", "type=all#x",
           "type=all?type=all")
    BAD_ROWS = ("type=all", "type=all&page=0", "type=all&page=6", "type=all&page=01", "type=all&page=+1",
                "type=all&page=1&x=1", "page=1&type=all", "type=all&page=", "type=all&page=%31",
                "type=all&page=1&page=2", "type=all&page=a", "type=all&page=%201", "type=ALL&page=1",
                "type=all&page=1.0", "type=all&page=-1", "type=all&page=10")

    def test_malformed_targets_are_400_before_any_upstream_call(self):
        self.boot()
        for path, queries in (("/tv/v2/new?", self.BAD), ("/tv/v2/new/rows?", self.BAD_ROWS)):
            for query in queries:
                with self.subTest(path=path, query=query):
                    status, _, body = self.get(path + query)
                    self.assertEqual((status, json.loads(body)["error"]["code"]), (400, "bad_request"))
        for path in ("/tv/v2/new?", "/tv/v2/new/rows?", "/tv/v2/new?type=all?x", "/tv/v2/new??type=all"):
            self.assertEqual(self.get(path)[0], 400, path)
        self.assertEqual(self.fake.requests, [])

    def test_bare_new_and_new_rows_are_400_other_bare_paths_404_without_a_call(self):
        self.boot()
        for path, want in (("/tv/v2/new", 400), ("/tv/v2/new/rows", 400), ("/tv/v2/new/", 404),
                           ("/tv/v2/new/rows/", 404), ("/tv/v2/new/other", 404), ("/tv/v2/new/rows/1", 404),
                           ("/tv/v2/newer", 404)):
            with self.subTest(path=path):
                status, headers, body = self.get(path, headers=NULL)
                self.assertEqual(status, want)
                self.assertEqual(json.loads(body)["error"]["code"], "bad_request" if want == 400 else "not_found")
        self.assertEqual(self.fake.requests, [])

    def test_a_trailing_slash_or_unknown_path_with_a_query_is_404_without_a_call(self):
        self.boot()
        for path in ("/tv/v2/new/?type=all", "/tv/v2/new/rows/?type=all&page=1", "/tv/v2/new/x?type=all",
                     "/tv/v2/new/rows/1?type=all&page=1", "/tv/v2/new/?", "/tv/v2/new/rows/x?"):
            with self.subTest(path=path):
                status, _, body = self.get(path)
                self.assertEqual((status, json.loads(body)["error"]["code"]), (404, "not_found"))
        self.assertEqual(self.fake.requests, [])

    def test_exact_targets_map_to_exact_upstream_paths(self):
        for kind in ("all", "movies", "shows"):
            self.fake.routes[up(kind)] = {"json": fixture("page0")}
            self.fake.routes[up(kind, 5)] = {"json": fixture("page1")}
        self.boot()
        for path, want in (("/tv/v2/new/rows?type=shows&page=5", [up("shows"), up("shows", 5)]),
                           ("/tv/v2/new?type=movies", [up("movies")]),
                           ("/tv/v2/new?type=shows", [])):
            self.fake.requests.clear()
            self.ok(path)
            self.assertEqual(self.asked(), want)

    def test_no_credentials_or_body_go_upstream_and_a_body_is_refused(self):
        self.boot()
        self.ok()
        headers = self.fake.requests[0][1]
        self.assertEqual(headers.get("x-api-key"), KEY)
        for name in ("cookie", "authorization"):
            self.assertNotIn(name, headers)
        status, _, _ = self.request("/tv/v2/new?type=all", headers=[("Content-Length", "2")], body=b"{}")
        self.assertEqual(status, 400)
        self.assertEqual(self.request("/tv/v2/new?type=all", method="POST")[0], 405)


class PageZeroTest(NewCase):
    def test_shape_hero_rows_and_ranks(self):
        self.boot()
        body = self.ok()
        self.assertEqual(list(body), ["schema_version", "generated_at", "source", "type", "building", "titles",
                                      "hero", "rows", "more"])
        self.assertEqual((body["schema_version"], body["source"], body["type"], body["building"], body["more"]),
                         (2, "live", "all", False, True))
        self.assertEqual([r["id"] for r in body["rows"]],
                         ["np_watching", "np_acclaimed", "np_services", "np_episodes", "np_picks"])
        self.assertTrue(all(r["type"] == r["id"] and r["layout"] == "wide" for r in body["rows"]))
        self.assertEqual([len(r["items"]) for r in body["rows"]], [8, 7, 8, 7, 6])
        self.assertTrue(all("rank" not in i for r in body["rows"] for i in r["items"]))
        self.assertEqual(body["rows"][2]["subtitle"], "Streaming now")
        self.assertEqual({i["id"].split(":")[0] for i in body["rows"][3]["items"]}, {"show"})
        self.assertEqual(body["rows"][3]["items"][0]["fresh"], {"kind": "new_episode", "text": "New Episode"})
        self.assertEqual([h["id"] for h in body["hero"]],
                         ["show:100", "movie:200", "show:101", "movie:201", "show:102", "movie:202"])
        self.assertEqual(body["hero"][0]["fresh"], {"kind": "new_season", "text": "New Season"})
        self.assertNotIn("rank", body["hero"][1])

    def test_hero_badges_are_derived_as_hero_why_does(self):
        self.boot()
        hero = self.ok()["hero"]
        # new season; streaming rank 3 and 7; coming has none; a fresh strip, even under rank 12, is new this week.
        self.assertEqual([h.get("badge") for h in hero],
                         ["New season", "#3 on Netflix", "#7 on Max", None, "New this week", "New this week"])
        self.assertEqual(hero[3]["fresh"], {"kind": "coming", "text": "Coming Feb 3"})

    def test_hero_why_order_and_edges(self):
        show, movie = {"kind": "show"}, {"kind": "movie"}

        def fresh(kind):
            return {"fresh": {"kind": kind, "text": "x"}}

        def on(rank, name="Netflix"):
            return {"streaming": {"service": 8, "name": name, "rank": rank}}

        cases = [
            ({}, show, fresh("new_season"), "New season"),
            (on(1), show, fresh("new_season"), "New season"),  # new season beats the chart
            ({}, movie, fresh("new_season"), "New this week"),  # a movie has no new season
            (on(1), movie, {}, "#1 on Netflix"), (on(10), show, {}, "#10 on Netflix"),
            (on(11), show, {}, None), (on(0), movie, {}, None), (on(True), movie, {}, None),
            (on("3"), movie, {}, None), (on(2, ""), movie, {}, None), (on(2, None), movie, {}, None),
            ({"streaming": "Netflix"}, movie, {}, None), ({"rank": 2}, movie, {}, None),  # no top-level rank
            (on(2), movie, fresh("coming"), "#2 on Netflix"), (on(11), movie, fresh("new_release"), "New this week"),
            ({}, show, {}, None),
        ]
        cases += [({}, show, fresh(kind), "New this week")
                  for kind in ("new_episode", "recently_added", "season_coming", "new_release")]
        cases += [({}, show, fresh("coming"), None), ({}, movie, fresh("coming"), None)]
        for raw, title, extra, want in cases:
            with self.subTest(raw=raw, extra=extra, kind=title["kind"]):
                self.assertEqual(newpop.hero_badge(raw, title, extra), want)

    def test_hero_badge_is_one_sanitized_badge_within_24_characters(self):
        raw = fixture("page0")
        raw["hero"][1]["streaming"]["name"] = "<b>Very Long Streaming Service Name</b>"
        self.fake.routes[up()] = {"json": raw}
        self.boot()
        badge = self.ok()["hero"][1]["badge"]
        self.assertEqual(badge, "#3 on Very Long Streamin")
        self.assertEqual(len(badge), 24)
        self.assertNotIn("<", badge)

    def test_an_upstream_badge_field_is_ignored(self):
        raw = fixture("page0")
        raw["hero"][4]["badge"] = "Our pick"
        raw["hero"][3]["badge"] = "Our pick"
        self.fake.routes[up()] = {"json": raw}
        self.boot()
        hero = self.ok()["hero"]
        self.assertEqual((hero[3].get("badge"), hero[4]["badge"]), (None, "New this week"))

    def test_ranked_rows_keep_one_kind_and_number_their_items(self):
        self.fake.routes[up()] = {"json": ranked_rows(fixture("page0"))}
        self.boot()
        body = self.ok()
        self.assertEqual([r["id"] for r in body["rows"]],
                         ["np_top_shows", "np_top_movies", "np_watching", "np_acclaimed", "np_services"])
        self.assertEqual([r["layout"] for r in body["rows"]], ["ranked", "ranked", "wide", "wide", "wide"])
        for row, kind in zip(body["rows"][:2], ("show", "movie")):
            self.assertEqual([i["rank"] for i in row["items"]], list(range(1, 11)))
            self.assertEqual({i["id"].split(":")[0] for i in row["items"]}, {kind})

    def test_titles_are_public_fields_only_and_art_stays_local(self):
        self.boot()
        body = self.ok()
        allowed = {"title", "kind", "year", "summary", "genres", "poster", "backdrop", "card_art", "card_logo",
                   "art_has_title", "mark", "trailer"}
        for ident, title in body["titles"].items():
            self.assertRegex(ident, r"^(movie|show):[1-9][0-9]{0,17}$")
            self.assertLessEqual(set(title), allowed)
            self.assertNotIn("fresh", title)
            self.assertTrue(title["trailer"])
            self.assertEqual(title["poster"], "/img/t/w342/p%s.jpg" % ident.split(":")[1])
        self.assertEqual(body["titles"]["movie:200"]["mark"], "available")
        self.assertEqual(body["titles"]["show:101"]["mark"], "requested")
        refs = [e["id"] for r in body["rows"] for e in r["items"]] + [h["id"] for h in body["hero"]]
        self.assertEqual(set(refs), set(body["titles"]))

    def test_private_fields_never_reach_the_body_or_headers(self):
        self.boot()
        status, headers, raw = self.get("/tv/v2/new?type=all", headers=NULL)
        for word in SENTINELS:
            self.assertNotIn(word, raw, word)
        self.assertNotIn(KEY.encode(), raw)
        self.assertNotIn(KEY, repr(headers))
        self.assertNotRegex(raw.decode(), r"https?://")

    def test_typed_requests_keep_only_that_kind_and_its_ranked_row(self):
        self.fake.routes[up("movies")] = {"json": ranked_rows(fixture("page0"))}
        self.fake.routes[up("shows")] = {"json": ranked_rows(fixture("page0"))}
        self.boot()
        for kind, other, ranked, gone in (("movies", "show", "np_top_movies", "np_top_shows"),
                                          ("shows", "movie", "np_top_shows", "np_top_movies")):
            body = self.ok("/tv/v2/new?type=" + kind)
            ids = [r["id"] for r in body["rows"]]
            self.assertIn(ranked, ids)
            self.assertNotIn(gone, ids)
            self.assertIn("np_watching", ids)
            self.assertTrue(all(not i.startswith(other + ":") for i in body["titles"]), kind)
            self.assertTrue(all(not h["id"].startswith(other + ":") for h in body["hero"]), kind)
            self.assertEqual(body["type"], kind)

    def test_row_and_hero_limits(self):
        raw = fixture("page0")
        sample = raw["rows"][2]["items"][0]
        raw["hero"] = [clone(sample, 900 + n) for n in range(9)]
        raw["hero"].append(raw["hero"][0])
        raw["rows"] += [{"id": "np_extra_%d" % n, "title": "Extra", "items": raw["rows"][2]["items"][:1]}
                        for n in range(4)]
        raw["rows"][2]["items"] = [clone(sample, 950 + n) for n in range(30)]
        raw["rows"].append({"id": "np_watching", "title": "Dupe", "items": raw["rows"][0]["items"]})
        raw["rows"].append({"id": "Bad Id", "title": "x", "items": raw["rows"][0]["items"]})
        raw["rows"].append({"id": "np_empty", "title": "x", "items": []})
        self.fake.routes[up()] = {"json": raw}
        self.boot()
        body = self.ok()
        self.assertEqual(len(body["hero"]), 6)
        self.assertEqual(len({h["id"] for h in body["hero"]}), 6)
        self.assertEqual(len(body["rows"]), 5)
        self.assertEqual(len(body["rows"][2]["items"]), 20)
        self.assertEqual(len({r["id"] for r in body["rows"]}), 5)

    def test_cors_and_headers(self):
        self.boot()
        for path in ("/tv/v2/new?type=all", "/tv/v2/new/rows?type=all&page=1"):
            status, headers, _ = self.get(path, headers=NULL)
            self.assertEqual(status, 200)
            self.assertEqual(headers["Access-Control-Allow-Origin"], "null")
            self.assertEqual(headers["Vary"], "Origin")
            self.assertEqual(headers["Content-Type"], "application/json; charset=utf-8")
            self.assertEqual(headers["X-Content-Type-Options"], "nosniff")
            self.assertNotIn("Access-Control-Allow-Origin", self.get(path)[1])
        self.assertEqual(self.get("/tv/v2/new?type=all", headers=[("Origin", "https://x.example")])[0], 403)
        self.assertEqual(self.get("/tv/v2/new?type=all", host="evil.example")[0], 403)
        status, headers, _ = self.get("/tv/v2/new?type=x", headers=NULL)
        self.assertEqual(status, 400)
        self.assertEqual(headers["Access-Control-Allow-Origin"], "null")


class SanitizeTest(NewCase):
    MARKUP = ("<b>Bold</b> Name", "<script>alert(1)</script>Name", "&lt;img src=x onerror=1&gt;Name",
              "&amp;lt;i&amp;gt;Name", "Name <a href='x'>", "a < b > c", "<<b>b>Name")
    PRIVATE = ("https://evil.example/x", "see www.example.com", "10.0.0.5", "hak_" + "A" * 43, "api/v1/auth",
               "me@example.com", "token=abc", "key: abc", "localhost", "box.local", "cdn.example.org/path",
               "Bearer abc", "Z9" * 25)

    def one(self, **change):
        """page 0 with one clean hero and one row whose first title has the changed fields."""
        raw = fixture("page0")
        sample = raw["rows"][0]["items"][0]
        raw["hero"] = [clone(sample, 900, kind="show")]
        raw["rows"] = [{"id": "np_watching", "title": "Everyone's watching",
                        "items": [dict(clone(sample, 901, kind="show"), **change), clone(sample, 902, kind="show")]}]
        self.fake.routes[up()] = {"json": raw}
        self.boot()
        return self.ok()

    def test_markup_and_control_characters_are_stripped_from_every_text_field(self):
        for text in self.MARKUP + ("Na\x00me\x1b[31m", "Na\u2028me"):
            with self.subTest(text=text):
                body = self.one(name=text, overview=text + " and more", genres=[text], fresh={"kind": "x", "text": text})
                entry = body["titles"]["show:901"]
                for value in (entry["title"], entry["summary"], *entry["genres"]):
                    self.assertNotRegex(value, "[<>\\x00-\\x1f\\u2028]")
                    self.assertNotIn("&lt;", value)
                self.assertTrue(entry["title"].endswith("Name") or "Name" not in text or "Na" in entry["title"], entry)
                raw = json.dumps(body, ensure_ascii=False)
                self.assertNotRegex(raw, "[<>]")
                self.assertNotIn("script", raw)

    def test_text_is_plain_after_stripping(self):
        body = self.one(name="<b>Bold</b>  Name", overview="<p>One</p><p>Two &amp; three</p>", genres=["<i>Drama</i>"],
                        fresh={"kind": "new_season", "text": "<b>New</b> Season"})
        entry = body["titles"]["show:901"]
        self.assertEqual((entry["title"], entry["summary"], entry["genres"]), ("Bold Name", "One Two & three", ["Drama"]))
        self.assertEqual(body["rows"][0]["items"][0]["fresh"], {"kind": "new_season", "text": "New Season"})

    def test_address_or_credential_like_text_is_omitted_whole(self):
        for text in self.PRIVATE:
            with self.subTest(text=text):
                body = self.one(overview="A story. " + text, genres=["Drama", text], fresh={"kind": "new_season", "text": text})
                entry = body["titles"]["show:901"]
                self.assertEqual((entry["summary"], entry["genres"]), ("", ["Drama"]))
                self.assertNotIn("fresh", body["rows"][0]["items"][0])
                self.assertEqual(body["rows"][0]["items"][0]["id"], "show:901")
                self.assertNotRegex(json.dumps(body), r"evil|example|hak_|10\.0|api/v1|token|Bearer|localhost|\.local|Z9Z9")

    def test_a_title_with_a_private_name_is_dropped_and_not_replaced(self):
        for text in self.PRIVATE + ("<b></b>", "   ", "<>"):
            with self.subTest(text=text):
                body = self.one(name=text)
                self.assertEqual([i["id"] for i in body["rows"][0]["items"]], ["show:902"])
                self.assertNotIn("show:901", body["titles"])

    def test_a_private_hero_name_drops_the_hero_and_private_row_text_drops_or_omits(self):
        for text in self.PRIVATE:
            with self.subTest(text=text):
                raw = fixture("page0")
                raw["hero"][0]["name"] = text
                raw["rows"][0]["title"] = text
                raw["rows"][1]["subtitle"] = text
                self.fake.routes[up()] = {"json": raw}
                self.boot()
                body = self.ok()
                self.assertNotIn("show:100", [h["id"] for h in body["hero"]])
                self.assertEqual([r["id"] for r in body["rows"]], ["np_acclaimed", "np_services", "np_episodes", "np_picks"])
                self.assertNotIn("subtitle", body["rows"][0])

    def test_markup_in_a_row_heading_is_stripped(self):
        raw = fixture("page0")
        raw["rows"][0]["title"] = "<b>Everyone's</b> watching"
        raw["rows"][1]["subtitle"] = "<i>Fresh</i> picks"
        self.fake.routes[up()] = {"json": raw}
        self.boot()
        rows = self.ok()["rows"]
        self.assertEqual((rows[0]["heading"], rows[1]["subtitle"]), ("Everyone's watching", "Fresh picks"))

    def test_text_that_is_only_public_is_kept(self):
        body = self.one(name="Spider-Man: Beyond", overview="It's 2.5 hours. Rated PG-13 (and more)!", genres=["Sci-Fi"])
        entry = body["titles"]["show:901"]
        self.assertEqual((entry["title"], entry["summary"], entry["genres"]),
                         ("Spider-Man: Beyond", "It's 2.5 hours. Rated PG-13 (and more)!", ["Sci-Fi"]))


class PageTest(NewCase):
    def test_page_reads_page_zero_first_then_the_page(self):
        self.boot()
        body = self.ok("/tv/v2/new/rows?type=all&page=1")
        self.assertEqual(self.asked(), [up(), up("all", 1)])
        self.assertEqual(list(body), ["schema_version", "generated_at", "source", "type", "building", "page",
                                      "titles", "rows", "more"])
        self.assertEqual((body["page"], body["more"], body["building"]), (1, False, False))
        self.assertEqual([r["id"] for r in body["rows"]], ["np_series", "np_cinema", "np_genre", "np_world"])
        self.assertEqual([r["layout"] for r in body["rows"]], ["wide"] * 4)
        self.assertEqual(set(body["titles"]), {e["id"] for r in body["rows"] for e in r["items"]})

    def test_page_zero_is_not_read_again_when_cached(self):
        self.boot()
        self.ok()
        self.ok("/tv/v2/new/rows?type=all&page=1")
        self.assertEqual(self.asked(), [up(), up("all", 1)])

    def test_page_row_cap_and_more_never_after_page_five(self):
        raw = fixture("page1")
        raw["more"] = True
        raw["rows"] = [{"id": "np_r%d" % n, "title": "R", "items": fixture("page0")["rows"][2]["items"][:2]}
                       for n in range(7)]
        self.fake.routes[up("all", 5)] = {"json": raw}
        self.boot()
        body = self.ok("/tv/v2/new/rows?type=all&page=5")
        self.assertEqual(len(body["rows"]), 4)
        self.assertFalse(body["more"])

    def test_page_after_a_failed_page_zero_is_503_without_asking_for_the_page(self):
        self.fake.routes[up()] = {"status": 500}
        self.boot()
        status, headers, body = self.get("/tv/v2/new/rows?type=all&page=1")
        self.assertEqual((status, json.loads(body)["error"]["code"]), (503, "upstream_unavailable"))
        self.assertEqual(self.asked(), [up()])

    def test_page_while_page_zero_builds_is_building_and_empty(self):
        raw = fixture("page0")
        raw["building"], raw["rows"], raw["hero"] = True, [], []
        self.fake.routes[up()] = {"json": raw}
        self.boot()
        status, headers, body = self.get("/tv/v2/new/rows?type=all&page=1")
        answer = json.loads(body)
        self.assertEqual((status, answer["building"], answer["source"], answer["rows"]), (200, True, "partial", []))
        self.assertEqual(headers["Cache-Control"], "no-store")
        self.assertEqual(self.asked(), [up()])


class BuildingTest(NewCase):
    def building(self, **change):
        raw = fixture("page0")
        raw.update(building=True, **change)
        return raw

    def test_building_is_served_but_never_cached(self):
        self.fake.routes[up()] = {"json": self.building(rows=[], hero=[])}
        self.boot()
        for _ in range(2):
            status, headers, body = self.get("/tv/v2/new?type=all")
            answer = json.loads(body)
            self.assertEqual((status, answer["building"], answer["source"]), (200, True, "partial"))
            self.assertEqual(headers["Cache-Control"], "no-store")
        self.assertEqual(len(self.fake.requests), 2)
        self.fake.routes[up()] = {"json": fixture("page0")}
        answer = self.ok()
        self.assertFalse(answer["building"])
        status, headers, _ = self.get("/tv/v2/new?type=all")
        self.assertNotIn("Cache-Control", headers)

    def test_building_with_rows_is_still_not_cached_and_keeps_them(self):
        self.fake.routes[up()] = {"json": self.building()}
        self.boot()
        answer = self.ok()
        self.assertTrue(answer["building"] and answer["rows"] and answer["hero"])
        self.ok()
        self.assertEqual(len(self.fake.requests), 2)

    def test_building_is_not_served_as_the_stale_copy_and_does_not_replace_it(self):
        self.boot()
        self.ok()
        self.age = 200
        self.fake.routes[up()] = {"json": self.building(rows=[], hero=[])}
        self.assertTrue(self.ok()["building"])
        self.fake.routes[up()] = {"status": 500}
        stale = self.ok()
        self.assertEqual((stale["source"], stale["building"]), ("stale", False))
        self.assertEqual(stale["generated_at"], "2026-01-15T12:00:00Z")

    def test_empty_hero_with_rows_is_uncached_no_store_and_not_building(self):
        raw = fixture("page0")
        raw["hero"] = []
        self.fake.routes[up()] = {"json": raw}
        self.boot()
        for _ in range(2):
            status, headers, body = self.get("/tv/v2/new?type=all")
            answer = json.loads(body)
            self.assertEqual((status, answer["building"], answer["hero"]), (200, False, []))
            self.assertTrue(answer["rows"])
            self.assertEqual(headers["Cache-Control"], "no-store")
        self.assertEqual(len(self.fake.requests), 2)

    def test_an_empty_ready_page_is_valid_and_cached(self):
        raw = fixture("page0")
        raw.update(hero=[], rows=[])
        self.fake.routes[up()] = {"json": raw}
        self.boot()
        for _ in range(2):
            status, headers, body = self.get("/tv/v2/new?type=all")
            answer = json.loads(body)
            self.assertEqual((status, answer["rows"], answer["hero"], answer["building"]), (200, [], [], False))
            self.assertEqual(answer["source"], "live")
            self.assertNotIn("Cache-Control", headers)
        self.assertEqual(len(self.fake.requests), 1)


class CacheAndFailureTest(NewCase):
    def test_fresh_for_120_seconds_then_refreshed(self):
        self.boot()
        self.ok()
        self.age = 119
        self.ok()
        self.assertEqual(len(self.fake.requests), 1)
        self.age = 121
        self.ok()
        self.assertEqual(len(self.fake.requests), 2)

    def test_cache_key_is_the_validated_target_not_the_raw_query(self):
        self.boot()
        self.ok("/tv/v2/new?type=all")
        self.assertEqual(self.get("/tv/v2/new?type=all&x=1")[0], 400)
        self.assertEqual(len(self.fake.requests), 1)

    def test_stale_copy_within_24_hours_then_503(self):
        self.boot()
        first = self.ok()
        for status in (500, 503, 429):
            self.fake.routes[up()] = {"status": status}
            self.age = 200
            stale = self.ok()
            self.assertEqual(stale["source"], "stale")
            self.assertEqual(stale["generated_at"], first["generated_at"])
        self.age = 24 * 3600 - 1
        self.assertEqual(self.ok()["source"], "stale")
        self.age = 24 * 3600 + 1
        status, _, body = self.get("/tv/v2/new?type=all")
        self.assertEqual((status, json.loads(body)["error"]["retryable"]), (503, True))

    def test_timeout_serves_stale_else_503(self):
        self.boot(timeout=0.2)
        self.ok()
        self.age = 200
        self.fake.routes[up()] = {"json": fixture("page0"), "delay": 0.6}
        self.assertEqual(self.ok()["source"], "stale")
        self.fake.routes[up("movies")] = {"json": fixture("page0"), "delay": 0.6}
        self.assertEqual(self.get("/tv/v2/new?type=movies")[0], 503)

    def test_upstream_400_and_404_without_a_copy_are_a_retryable_503(self):
        for status in (400, 404):
            self.fake.routes[up("shows")] = {"status": status}
            self.boot()
            with self.subTest(status=status):
                status, _, body = self.get("/tv/v2/new?type=shows")
                error = json.loads(body)["error"]
                self.assertEqual((status, error["code"], error["retryable"]), (503, "upstream_unavailable", True))

    def test_upstream_400_and_404_serve_a_valid_stale_copy(self):
        self.boot()
        first = self.ok()
        for status in (400, 404):
            self.age += 200
            self.fake.routes[up()] = {"status": status}
            stale = self.ok()
            self.assertEqual((stale["source"], stale["generated_at"]), ("stale", first["generated_at"]))
            self.assertEqual(stale["rows"], first["rows"])
        self.age = 24 * 3600 + 1
        self.assertEqual(self.get("/tv/v2/new?type=all")[0], 503)

    def test_a_page_after_a_404_page_zero_is_503_without_asking_for_the_page(self):
        self.fake.routes[up()] = {"status": 404}
        self.boot()
        status, _, body = self.get("/tv/v2/new/rows?type=all&page=1")
        self.assertEqual((status, json.loads(body)["error"]["code"]), (503, "upstream_unavailable"))
        self.assertEqual(self.asked(), [up()])

    def test_upstream_400_and_404_for_a_later_page_serve_its_stale_copy_else_503(self):
        self.boot()
        first = self.ok("/tv/v2/new/rows?type=all&page=1")
        self.age = 200
        self.fake.routes[up("all", 1)] = {"status": 404}
        stale = self.ok("/tv/v2/new/rows?type=all&page=1")
        self.assertEqual((stale["source"], stale["rows"]), ("stale", first["rows"]))
        self.fake.routes[up("all", 2)] = {"status": 400}
        self.assertEqual(self.get("/tv/v2/new/rows?type=all&page=2")[0], 503)

    def test_429_without_stale_is_a_retryable_503(self):
        self.fake.routes[up()] = {"status": 429}
        self.boot()
        status, _, body = self.get("/tv/v2/new?type=all")
        error = json.loads(body)["error"]
        self.assertEqual((status, error["code"], error["retryable"]), (503, "upstream_unavailable", True))
        self.assertNotIn(self.fake.url.encode(), body)

    def test_refused_key_drops_the_cache_and_is_503(self):
        self.boot()
        self.ok()
        self.age = 200
        self.fake.routes[up()] = {"status": 401}
        status, _, body = self.get("/tv/v2/new?type=all")
        self.assertEqual(status, 503)
        self.fake.routes[up()] = {"status": 500}
        self.assertEqual(self.get("/tv/v2/new?type=all")[0], 503)

    def test_unusable_upstream_bodies_are_503(self):
        for bad in ({"json": []}, {"json": {"rows": "x"}}, {"body": b"not json"}, {"json": {"hero": []}}):
            self.fake.routes[up()] = bad
            self.boot()
            with self.subTest(bad=bad):
                self.assertEqual(self.get("/tv/v2/new?type=all")[0], 503)

    def test_missing_key_is_503_without_a_call(self):
        self.start(self.fake.url, key=None)
        self.assertEqual(self.get("/tv/v2/new?type=all")[0], 503)
        self.assertEqual(self.fake.requests, [])


class SizeTest(NewCase):
    def big(self, rows, text):
        base = fixture("page0")
        counter = [1000]

        def items(count):
            out = []
            for _ in range(count):
                counter[0] += 1
                out.append(dict(base["rows"][2]["items"][0], tmdb_id=str(counter[0]),
                                overview="x" * 300, name="N" * 150, genres=["G" * 20] * 3))
            return out
        return {"building": False, "more": True, "hero": items(6),
                "rows": [{"id": "np_r%d" % n, "title": "Row %d" % n, "items": items(20)} for n in range(rows)]}

    def test_page_zero_fits_256_kib_by_dropping_rows_from_the_end(self):
        raw = self.big(5, 300)
        raw["hero"] = raw["hero"][:6]
        self.fake.routes[up()] = {"json": raw}
        self.boot()
        status, _, body = self.get("/tv/v2/new?type=all")
        self.assertEqual(status, 200)
        self.assertLessEqual(len(body), 256 * KIB)
        answer = json.loads(body)
        refs = {e["id"] for r in answer["rows"] for e in r["items"]} | {h["id"] for h in answer["hero"]}
        self.assertEqual(set(answer["titles"]), refs)
        self.assertEqual([r["id"] for r in answer["rows"]], ["np_r%d" % n for n in range(len(answer["rows"]))])

    def test_a_small_limit_trims_rows_then_unneeded_titles(self):
        full = {"source": "live", "titles": {}, "hero": [], "rows": []}
        titles = {}
        rows = []
        for n in range(4):
            items = []
            for k in range(20):
                ident = "movie:%d" % (n * 100 + k + 1)
                titles[ident] = {"title": "T" * 200, "kind": "movie", "summary": "S" * 300}
                items.append({"id": ident})
            rows.append({"id": "np_r%d" % n, "type": "np_r%d" % n, "layout": "wide", "heading": "H", "items": items})
        titles["movie:999"] = {"title": "unreferenced", "kind": "movie", "summary": ""}
        full.update(titles=titles, rows=rows)
        one = newpop.fit(full, 40 * KIB)
        self.assertLessEqual(len(newpop.encode(one)), 40 * KIB)
        self.assertLess(len(one["rows"]), 4)
        self.assertEqual(one["source"], "partial")
        self.assertNotIn("movie:999", one["titles"])
        self.assertEqual(set(one["titles"]), {e["id"] for r in one["rows"] for e in r["items"]})
        self.assertEqual(newpop.fit(full, 10 * 1024 * KIB)["rows"], rows)

    def test_later_page_fits_128_kib(self):
        raw = self.big(4, 300)
        raw["hero"] = []
        self.fake.routes[up("all", 2)] = {"json": raw}
        self.boot()
        status, _, body = self.get("/tv/v2/new/rows?type=all&page=2")
        self.assertEqual(status, 200)
        self.assertLessEqual(len(body), 128 * KIB)
        answer = json.loads(body)
        self.assertGreaterEqual(len(answer["rows"]), 1)
        self.assertLessEqual(len(answer["rows"]), 4)
        self.assertLessEqual(len(answer["titles"]), 160)


if __name__ == "__main__":
    unittest.main()
