"""home.v2 page route, payload caps, exact request targets and CORS."""
import json
import unittest
from unittest import mock

from explore_support import HEAD, HOME2, PARTS, STRIP, ExploreCase, fixture, tail_path
from support import CACHED, KEY, TMDB

LOG = "holyarrs-tv-proxy"
ROWS2 = "/tv/v2/home/rows?type=shows&page=1"
NULL = [("Origin", "null")]
KIB = 1024


class PagedCase(ExploreCase):
    """The fixture head (three own rows), then tail pages 0..6 of four distinct rows each."""

    def setUp(self):
        super().setUp()
        for number in range(7):
            self.serve_page(number)

    def serve_page(self, number, rows=None, more=True):
        if rows is None:
            rows = [dict(row, id=row["id"] if not number else "%s:%d" % (row["id"], number))
                    for row in fixture("tail")["rows"]]
        value = {"type": "shows", "page": number, "more": more, "rows": rows}
        self.fake.routes[tail_path(number)] = {"json": value}


class PageTest(PagedCase):
    def test_a_page_is_the_four_rows_after_the_last(self):
        self.boot()
        body = self.home("/tv/v2/home/rows?type=shows&page=2")
        self.assertEqual(sorted(body), ["generated_at", "more", "page", "rows", "schema_version", "source",
                                        "titles", "type"])
        self.assertEqual((body["schema_version"], body["type"], body["page"], body["source"], body["more"]),
                         (2, "shows", 2, "live", True))
        # Rows 11 to 14: three from the head, then the tail's eighth onwards.
        self.assertEqual([row["id"] for row in body["rows"]], ["mood:cozy:1", "genre:drama:2", "returning:2", "best:2"])
        self.assertEqual(sorted(body["titles"]), ["show:106", "show:107", "show:108", "show:109"])
        self.assertEqual(self.asked(), sorted([HEAD] + [tail_path(n) for n in range(3)]))

    def test_past_the_end_is_empty_not_an_error(self):
        self.serve_page(0, [], more=False)
        self.boot()
        body = self.home("/tv/v2/home/rows?type=shows&page=2")
        self.assertEqual((body["rows"], body["titles"], body["more"], body["source"]), ([], {}, False, "live"))

    def test_a_ranked_marker_never_reaches_a_page(self):
        self.serve_page(0, [self.upstream[HEAD]["head"][1]] + fixture("tail")["rows"])
        self.boot()
        self.assertNotIn("top_services", [row["type"] for row in self.home(ROWS2)["rows"]])

    def test_each_part_has_its_own_cache_and_goes_stale(self):
        self.boot()
        self.home(ROWS2)
        self.fake.requests.clear()
        self.home(ROWS2)
        self.assertEqual(self.asked(), [])
        self.home("/tv/v2/home/rows?type=shows&page=2")
        self.assertEqual(self.asked(), [tail_path(2)])
        self.age = 200
        self.fake.routes[tail_path(1)] = {"status": 500}
        with self.assertLogs(LOG):
            self.assertEqual(self.home(ROWS2)["source"], "stale")

    def test_a_page_without_upstream_is_unavailable(self):
        self.fake.routes[tail_path(1)] = {"status": 500}
        self.boot()
        with self.assertLogs(LOG):
            self.assertEqual(self.get(ROWS2)[0], 503)


class PayloadTest(PagedCase):
    def rows(self, count, text, prefix="row"):
        """count upstream rows of 20 distinct items with every field at its longest in text."""
        out = []
        for number in range(count):
            items = self.items(100 + number, 20)
            for value in items:
                art = "a" * 75 + ".jpg"
                value.update(name=text * 300, overview=text * 600, genres=[text * 40] * 5,
                             poster=TMDB + "original/" + art, backdrop=TMDB + "original/" + art,
                             card_art=TMDB + "original/" + art, card_logo="/api/v1/artwork/" + CACHED,
                             fresh={"kind": "k" * 32, "text": text * 40})
            out.append({"id": "%s%d%s" % (prefix, number, "i" * 80), "type": "t" * 32, "title": text * 90,
                        "subtitle": text * 120, "items": items})
        return out

    def fill(self, text):
        head = self.rows(20, text)
        self.upstream[HEAD].update(head=head, hero=self.items(99, 20))
        for value in self.upstream[HEAD]["hero"]:
            value.update(name=text * 300, overview=text * 600)
        self.upstream[STRIP]["tiles"] = [dict(self.upstream[STRIP]["tiles"][0], name=text * 50,
                                              category="c%d" % n) for n in range(40)]
        self.serve_page(0, self.rows(20, text, "tail"))
        # HolyArrs (Go) sends UTF-8, not \u escapes, which would double these past the 2 MiB input cap.
        for path in (HEAD, STRIP, tail_path(0)):
            value = self.fake.routes[path]["json"]
            self.fake.routes[path] = {"body": json.dumps(value, ensure_ascii=False).encode()}

    def answer(self, path):
        status, headers, body = self.request(path)
        self.assertEqual(status, 200)
        self.assertEqual(int(headers["Content-Length"]), len(body))
        value = json.loads(body)
        referenced = {e["id"] for row in value["rows"] for e in row["items"]}
        referenced |= {e["id"] for e in value.get("hero", [])}
        self.assertEqual(set(value["titles"]), referenced)
        self.assertLessEqual(len(value["titles"]), 160)
        return len(body), value

    def test_ordinary_text_keeps_every_row_inside_the_typical_size(self):
        self.fill("s")
        self.boot()
        size, body = self.answer(HOME2)
        self.assertEqual((body["source"], len(body["rows"]), len(body["hero"]), len(body["strip"])),
                         ("live", 6, 6, 12))
        self.assertEqual({len(row["items"]) for row in body["rows"]}, {20})
        self.assertLessEqual(size, 240 * KIB)
        size, body = self.answer(ROWS2)
        self.assertEqual((body["source"], len(body["rows"])), ("live", 4))
        self.assertLessEqual(size, 120 * KIB)

    def test_maximal_text_drops_items_never_rows_or_the_hero(self):
        self.fill("\u6f22")  # three bytes each
        self.boot()
        for path, limit, count, prefix in ((HOME2, 240 * KIB, 6, "row"), (ROWS2, 120 * KIB, 4, "row")):
            size, body = self.answer(path)
            self.assertLessEqual(size, limit)
            self.assertGreater(size, limit * 3 // 4)  # no more is dropped than needed
            self.assertEqual((body["source"], len(body["rows"]), body["more"]), ("partial", count, True))
            first = 0 if path == HOME2 else 6
            self.assertEqual([row["id"].split("i")[0] for row in body["rows"]],
                             ["%s%d" % (prefix, n) for n in range(first, first + count)])
            kept = {len(row["items"]) for row in body["rows"]}
            self.assertTrue(len(kept) == 1 and 1 <= min(kept) < 20, kept)
        body = self.answer(HOME2)[1]
        self.assertEqual((len(body["hero"]), len(body["strip"])), (6, 12))

    def test_trimming_does_not_touch_the_cache(self):
        self.fill("漢")
        self.boot()
        self.assertEqual(self.answer(HOME2), self.answer(HOME2))


class TargetTest(PagedCase):
    REFUSED = ("/tv/v2/home?", "/tv/v2/home?type=", "/tv/v2/home?type=music", "/tv/v2/home?type=Shows",
               "/tv/v2/home?type=shows&", "/tv/v2/home?type=shows&type=movies", "/tv/v2/home?type=shows&page=1",
               "/tv/v2/home?type=shows&region=US", "/tv/v2/home?type=sho%77s", "/tv/v2/home?type=shows?",
               "/tv/v2/home/rows?type=shows", "/tv/v2/home/rows?type=shows&page=0",
               "/tv/v2/home/rows?type=shows&page=6", "/tv/v2/home/rows?type=shows&page=01",
               "/tv/v2/home/rows?page=1&type=shows", "/tv/v2/home/rows?type=shows&page=1&x=1",
               "/tv/v1/home?type=shows", "/healthz?type=shows", "//tv/v2/home?type=shows")

    def test_every_type_is_accepted(self):
        for kind in ("all", "movies", "shows"):
            for path, answer in list(self.fake.routes.items()):
                self.fake.routes[path.replace("type=shows", "type=" + kind)] = answer
        self.boot()
        for kind in ("all", "movies", "shows"):
            self.assertEqual(self.home("/tv/v2/home?type=" + kind)["type"], kind)
            self.assertEqual(self.home("/tv/v2/home/rows?type=%s&page=5" % kind)["type"], kind)

    def test_only_the_exact_targets_take_a_query(self):
        self.boot()
        for path in self.REFUSED:
            self.assertEqual(self.request(path)[0], 400, path)
        for path in ("/tv/v2/home", "/tv/v2/home/", "/tv/v2/home/rows", "/tv/v2/top"):
            self.assertEqual(self.request(path)[0], 404, path)
        self.assertEqual(self.fake.requests, [])

    def test_the_other_guards_still_apply(self):
        self.boot()
        for path in (HOME2, ROWS2):
            self.assertEqual(self.request(path, method="POST")[0], 405)
            self.assertEqual(self.request(path, host="evil.test")[0], 403)
            self.assertEqual(self.request(path, headers=[("Origin", "http://evil.test")])[0], 403)
            self.assertEqual(self.request(path, headers=[("Content-Length", "2")])[0], 400)
            self.assertEqual(self.request(path, headers=[("Transfer-Encoding", "chunked")])[0], 400)
        self.assertEqual(self.fake.requests, [])


class CorsTest(PagedCase):
    def check(self, status, path, headers=NULL):
        got, answer, body = self.request(path, headers=headers)
        self.assertEqual(got, status, path)
        cors = {k: v for k, v in answer.items() if k == "Vary" or k.startswith("Access-Control-")}
        self.assertEqual(cors, {"Access-Control-Allow-Origin": "null", "Vary": "Origin"} if headers else {}, path)
        return body

    def test_answers_and_errors_are_readable_by_the_tv(self):
        self.boot()
        for path in (HOME2, ROWS2):
            self.check(200, path)
            self.check(200, path, headers=[])
            self.check(400, path + "&x=1")
        self.check(404, "/tv/v2/home")
        self.check(404, "/tv/v2/home/rows")

    def test_unavailable_and_internal_errors(self):
        for path in list(PARTS) + [tail_path(1)]:
            self.fake.routes[path] = {"status": 500, "body": b"SENTINELUPSTREAM " + KEY.encode()}
        self.boot()
        for path in (HOME2, ROWS2):
            with self.assertLogs(LOG) as logs:
                body = self.check(503, path)
            self.assertNotIn(b"SENTINEL", body)
            self.assertNotIn("SENTINEL", "".join(logs.output))
        with mock.patch("explore.Explore.home", side_effect=RuntimeError("SENTINEL")), self.assertLogs(LOG) as logs:
            self.assertNotIn(b"SENTINEL", self.check(500, HOME2))
        self.assertNotIn("SENTINEL", "".join(logs.output))

    def test_upstream_redirects_are_not_followed(self):
        self.fake.routes[HEAD] = {"status": 302, "headers": {"Location": "/api/v1/auth/me?SENTINEL"}}
        self.boot()
        with self.assertLogs(LOG):
            self.assertNotIn(b"SENTINEL", self.check(503, HOME2))
        self.assertNotIn("/api/v1/auth/me?SENTINEL", self.asked())

    def test_without_a_key_nothing_is_asked(self):
        self.start(self.fake.url, key=None)
        with self.assertLogs(LOG):
            self.check(503, HOME2)
            self.check(503, ROWS2)
        self.assertEqual(self.fake.requests, [])


if __name__ == "__main__":
    unittest.main()
