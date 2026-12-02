"""home.v2 fields: region, attribution, per-reference freshness, strict numbers and times."""
import unittest

from explore_support import HEAD, TAIL, TOP, ExploreCase, fixture
from support import KEY

import explore
import media
import proxy

CREDIT = "Streaming data by Streaming Availability (Movie of the Night)"


class RegionTest(ExploreCase):
    def test_head_and_tail_name_the_region_and_never_services(self):
        self.boot()
        self.home()
        asked = self.asked()
        for path in (HEAD, TAIL, TOP):
            self.assertIn("region=US", path)
            self.assertIn(path, asked)
        self.assertNotIn("services", "".join(path.partition("?")[2] for path in asked))


class AttributionTest(ExploreCase):
    def row(self, credit):
        self.upstream[TOP] = dict(fixture("service-top"), attribution=credit)
        self.fake.routes[TOP] = {"json": self.upstream[TOP]}
        self.boot()
        body = self.home()
        return next(row for row in body["rows"] if row["type"] == "top_services"), body

    def test_the_streaming_row_carries_it(self):
        row, body = self.row(CREDIT)
        self.assertEqual(row["attribution"], CREDIT)
        self.assertEqual([r["id"] for r in body["rows"] if "attribution" in r], ["top_services"])

    def test_it_is_bounded_plain_text(self):
        self.assertEqual(self.row("Data\n" + "x " * 200)[0]["attribution"], ("Data " + "x " * 200)[:120].rstrip())

    def test_blank_or_not_text_is_omitted(self):
        for credit in ("", "  ", None, 5, ["a"], {"a": 1}):
            self.assertNotIn("attribution", self.row(credit)[0], credit)

    def test_anything_like_a_url_or_credential_is_omitted_whole(self):
        for credit in ("Data from https://user:SENTINEL@host/x", "see www.example.test", "Data " + KEY,
                       "/api/v1/auth", "at 192.168.50.154:6262", "holyarrs.local", "localhost data",
                       "api_key=SENTINEL", "token: SENTINEL", "Bearer SENTINELabc123", "me@example.test",
                       "example.test/private", "id " + "A1" * 20, "x " * 100 + "http://late.test"):
            self.assertNotIn("attribution", self.row(credit)[0], credit)

    def test_a_service_name_like_a_url_is_passed_over(self):
        self.upstream[TOP]["services"][0]["name"] = "http://10.0.0.1/"
        self.fake.routes[TOP] = {"json": self.upstream[TOP]}
        self.boot()
        self.assertEqual(self.home()["rows"][1]["service"]["name"], "Disney+")


class FreshTest(ExploreCase):
    NEW = {"kind": "new_release", "text": "New Release"}

    def rows(self, first, second):
        item = self.items(9, 1)[0]
        item.pop("fresh", None)
        made = []
        for kind, fresh in (("best", first), ("trending", second)):
            copy = dict(item, **({"fresh": fresh} if fresh else {}))
            made.append({"id": kind, "type": kind, "title": kind, "items": [copy]})
        self.upstream[HEAD].update(head=made, hero=[])
        self.boot()
        return self.home()

    def test_a_strip_belongs_to_the_row_that_sent_it(self):
        for first, second in ((None, self.NEW), (self.NEW, None)):
            body = self.rows(first, second)
            self.assertEqual([row["items"][0].get("fresh") for row in body["rows"][:2]], [first, second])
            self.assertNotIn("fresh", body["titles"]["show:9001"])

    def test_the_hero_has_its_own(self):
        self.upstream[HEAD]["hero"] = [dict(self.items(9, 1)[0], fresh=self.NEW)]
        self.boot()
        body = self.home()
        self.assertEqual(body["hero"][0]["fresh"], self.NEW)
        self.assertNotIn("fresh", body["titles"]["show:9001"])


class FakeInt(int):
    pass


class FakeFloat(float):
    pass


FAKES = (True, False, FakeInt(5), 5.0, FakeFloat(5), "5", float("nan"), float("inf"))


class NumberTest(ExploreCase):
    def setUp(self):
        super().setUp()
        self.parser = explore.Explore(None, proxy.plain_text, proxy.artwork)

    def test_tail_rows(self):
        for value in FAKES + (-1,):
            self.assertEqual(self.parser.head(dict(fixture("head"), tail_rows=value))["tail_rows"], 0, repr(value))

    def test_year(self):
        for value in (True, FakeInt(2020), 2020.0, "2020"):
            raw = dict(self.items(9, 1)[0], year=value)
            self.assertNotIn("year", self.parser.title(raw)[1], repr(value))
            self.assertNotIn("year", proxy.title(raw), repr(value))

    def test_service_number_rank_and_age(self):
        for value in FAKES:
            raw = fixture("service-top")
            first = raw["services"][0]
            self.assertIsNone(self.parser.top(dict(raw, services=[dict(first, service=value)]))["row"], repr(value))
            first["items"][0]["rank"] = value
            first["age_seconds"] = value
            meta, entries = self.parser.top(raw)["row"]
            self.assertEqual(entries[0][2]["rank"], 1)
            self.assertEqual(meta["subtitle"], "Trending on Netflix", repr(value))
        first["age_seconds"] = -1
        self.assertEqual(self.parser.top(raw)["row"][0]["subtitle"], "Trending on Netflix")

    def test_video_dimensions(self):
        for value in (True, FakeInt(100), 100.0, "100"):
            self.assertFalse(media.narrow({"width": value, "height": 720}), repr(value))


class TimeTest(unittest.TestCase):
    def test_rfc3339_in_utc(self):
        base = 1768478400.0  # 2026-01-15T12:00:00Z
        for text in ("2026-01-15T12:00:00Z", "2026-01-15T13:00:00+01:00", "2026-01-15T06:30:00-05:30",
                     "2026-01-15T12:00:00.999999999Z", "2026-01-15T12:00:00+00:00"):
            self.assertEqual(media.utc_seconds(text), base, text)

    def test_everything_else_is_refused_without_raising(self):
        good = "2026-01-15T12:00:00Z"
        for value in (None, 5, True, b"2026-01-15T12:00:00Z", "", "2026-01-15", good[:-1], good + "\n", " " + good,
                      good.lower(), "２０２６-01-15T12:00:00Z", "2026-01-15T1٢:00:00Z",
                      "2026-02-30T12:00:00Z", "2026-13-01T12:00:00Z", "0000-01-01T00:00:00Z",
                      "2026-01-15T24:00:00Z", "2026-01-15T12:00:60Z", "2026-01-15T12:00:00+24:00",
                      "2026-01-15T12:00:00+01:60", "2026-01-15T12:00:00+0100",
                      "2026-01-15T12:00:00." + "1" * 100000 + "Z"):
            self.assertIsNone(media.utc_seconds(value), repr(value)[:60])


if __name__ == "__main__":
    unittest.main()
