"""Home and its pages are one flat list: the head's rows, then the tail's."""
import unittest

from explore_support import HEAD, TAIL, TOP, ExploreCase, tail_path

LOG = "holyarrs-tv-proxy"


class FlatCase(ExploreCase):
    def setUp(self):
        super().setUp()
        self.marker = self.upstream[HEAD]["head"][1]
        self.made = 0

    def row(self, ident):
        self.made += 1
        return {"id": ident, "type": "genre", "title": "Row " + ident, "items": self.items(100 + self.made, 1)}

    def serve(self, head, tail, marker_at=None):
        """head own rows h0.., tail rows t0.. served four to a page. Returns the flat ids."""
        rows = [self.row("h%d" % n) for n in range(head)]
        if marker_at is not None:
            rows.insert(marker_at, self.marker)
        self.upstream[HEAD].update(head=rows, tail_rows=tail, hero=[])
        rest = [self.row("t%d" % n) for n in range(tail)]
        for number in range(8):
            self.fake.routes[tail_path(number)] = {"json": {
                "type": "shows", "page": number, "rows": rest[4 * number:4 * number + 4],
                "more": 4 * number + 4 < tail}}
        return ["h%d" % n for n in range(head)] + ["t%d" % n for n in range(tail)]

    def page(self, number):
        return self.home("/tv/v2/home/rows?type=shows&page=%d" % number)

    def ids(self, body):
        return [row["id"] for row in body["rows"]]

    def walk(self):
        """Every own row id the TV receives by following `more`, and the page sizes."""
        body = self.home()
        ids = [ident for ident in self.ids(body) if ident != "top_services"]
        sizes, number = [], 0
        while body["more"]:
            number += 1
            body = self.page(number)
            sizes.append(len(body["rows"]))
            ids += self.ids(body)
        return ids, sizes


class ContinuityTest(FlatCase):
    def test_no_row_is_skipped_or_repeated(self):
        for head, tail in ((11, 8), (12, 8), (5, 8), (3, 8), (0, 20), (6, 0), (7, 0), (2, 3), (6, 20)):
            with self.subTest(head=head, tail=tail):
                wanted = self.serve(head, tail, marker_at=min(1, head))
                self.boot()
                ids, sizes = self.walk()
                # Home's six and five pages of four: 26 rows at most.
                self.assertEqual(ids, wanted[:26])
                self.assertEqual(sizes[:-1], [4] * len(sizes[:-1]))

    def test_home_takes_six_rows_from_head_then_tail(self):
        self.serve(1, 20)
        self.boot()
        self.assertEqual(self.ids(self.home()), ["h0", "t0", "t1", "t2", "t3", "t4"])

    def test_the_ranked_row_is_extra_and_home_only(self):
        for marker_at in (1, 9):
            self.serve(10, 4, marker_at=marker_at)
            self.boot()
            rows = self.ids(self.home())
            self.assertEqual(len(rows), 7)
            self.assertEqual(rows.index("top_services"), min(marker_at, 6))
            self.assertEqual(self.ids(self.page(1)), ["h6", "h7", "h8", "h9"])

    def test_pages_do_not_move_when_the_streaming_list_fails(self):
        wanted = self.serve(8, 4, marker_at=1)
        self.fake.routes[TOP] = {"status": 500}
        self.boot()
        with self.assertLogs(LOG):
            self.assertEqual(self.walk()[0], wanted)

    def test_five_pages_at_most(self):
        self.serve(11, 20)
        self.boot()
        self.assertEqual([self.page(n)["more"] for n in range(1, 6)], [True] * 4 + [False])
        self.assertEqual(self.get("/tv/v2/home/rows?type=shows&page=6")[0], 400)

    def test_a_row_in_both_head_and_tail_is_served_once(self):
        self.serve(6, 8)
        self.fake.routes[tail_path(0)]["json"]["rows"][0] = self.upstream[HEAD]["head"][2]
        self.boot()
        self.assertEqual(self.walk()[0], ["h%d" % n for n in range(6)] + ["t%d" % n for n in range(1, 8)])

    def test_short_tail_pages_are_filled_from_the_next(self):
        self.serve(6, 12)
        del self.fake.routes[tail_path(0)]["json"]["rows"][1:3]
        self.boot()
        self.assertEqual(self.ids(self.page(1)), ["t0", "t3", "t4", "t5"])
        self.assertEqual(self.ids(self.page(2)), ["t6", "t7", "t8", "t9"])


class HoleTest(FlatCase):
    def test_a_page_never_jumps_over_a_failed_tail_page(self):
        self.serve(6, 12)
        self.fake.routes[tail_path(0)] = {"status": 500}
        self.boot()
        with self.assertLogs(LOG):
            for number in (1, 2):
                self.assertEqual(self.get("/tv/v2/home/rows?type=shows&page=%d" % number)[0], 503)

    def test_a_failed_tail_page_is_asked_once_a_request(self):
        self.serve(0, 20)
        self.fake.routes[tail_path(1)] = {"status": 500}
        self.boot()
        for path in ("/tv/v2/home/rows?type=shows&page=1", "/tv/v2/home?type=shows"):
            self.age += 200
            self.fake.requests.clear()
            with self.assertLogs(LOG):
                self.get(path)
            self.assertEqual(self.asked().count(tail_path(1)), 1, path)

    def test_a_short_home_with_a_hole_offers_no_more(self):
        self.serve(3, 12)
        self.fake.routes[tail_path(0)] = {"status": 500}
        self.boot()
        with self.assertLogs(LOG):
            body = self.home()
        self.assertEqual((len(body["rows"]), body["more"], body["source"]), (3, False, "partial"))

    def test_a_full_home_does_not_need_the_tail(self):
        self.serve(8, 4)
        self.fake.routes[tail_path(0)] = {"status": 500}
        self.boot()
        with self.assertLogs(LOG):
            self.assertTrue(self.home()["more"])


class StableIdTest(FlatCase):
    def by_item(self, body):
        return {row["items"][0]["id"]: row["id"] for row in body["rows"]}

    def test_an_id_does_not_depend_on_its_neighbours(self):
        names = ["Same Name", "same-name", "same name!", "a" * 80, "a" * 79 + "b"]
        rows = [self.row(name) for name in names]
        self.upstream[HEAD].update(head=rows, tail_rows=0)
        self.upstream[TAIL]["rows"] = []
        self.fake.routes[TAIL] = {"json": self.upstream[TAIL]}
        self.boot()
        before = self.by_item(self.home())
        self.assertEqual(len(set(before.values())), 5)
        for ident in before.values():
            self.assertRegex(ident, r"^[a-z0-9][a-z0-9_:-]{0,63}$")
        self.upstream[HEAD]["head"] = rows[::-1][1:]
        self.boot()
        after = self.by_item(self.home())
        self.assertEqual(after, {item: before[item] for item in after})

    def test_a_safe_upstream_id_is_kept(self):
        self.boot()
        self.assertEqual(self.home()["rows"][0]["id"], "top_picks")


if __name__ == "__main__":
    unittest.main()
