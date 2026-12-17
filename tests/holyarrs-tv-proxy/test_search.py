"""search.v2: the request target, the term, the ranking of top matches and the token bucket."""
import unittest

import search_support  # noqa: F401  puts the package on the path
import search


class TargetTest(unittest.TestCase):
    def test_accepted_targets(self):
        for kind in ("all", "movies", "shows"):
            for q in ("dune", "Dune%202021", "tmdb%3A603", "%E3%82%A2%E3%83%8B%E3%83%A1", "a-b_c.d!e~f*g'h(i)", "a" * 64):
                with self.subTest(kind=kind, q=q):
                    self.assertEqual(search.target("/tv/v2/search?type=%s&q=%s" % (kind, q)), ("search", (kind, q)))

    def test_refused_targets(self):
        for path in ("/tv/v2/search", "/tv/v2/search?q=dune&type=all", "/tv/v2/search?type=all", "/tv/v2/search?type=all&q=",
                     "/tv/v2/search?type=all&q=a", "/tv/v2/search?type=all&q=%41", "/tv/v2/search?type=all&q=ab&x=1",
                     "/tv/v2/search?type=all&q=ab&q=cd", "/tv/v2/search?type=all&q=ab%ZZ", "/tv/v2/search?type=all&q=a+b",
                     "/tv/v2/search?type=all&q=a b", "/tv/v2/search?type=all&q=ab#x", "/tv/v2/search?type=all&q=a?b",
                     "/tv/v2/search??type=all&q=ab", "/tv/v2/search/?type=all&q=ab", "/tv/v2/search?type=person&q=ab",
                     "/tv/v2/search?type=ALL&q=ab", "/tv/v2/search?type=all&q=%0A", "/tv/v2/search?type=all&q=ab%",
                     "/tv/v2/search?type=all&q=" + "a" * 577, "/tv/v2/search?type=all&q=aé", "/tv/v2/search?type=all&q=a/b",
                     "/tv/v2/search?type=all&q=a\n", "/tv/v2/search?type=all&q=ab\n"):
            with self.subTest(path=path):
                self.assertIsNone(search.target(path))

    def test_people_targets(self):
        self.assertEqual(search.target("/tv/v2/search?type=people&q=dune"), ("search", ("people", "dune")))
        self.assertEqual(search.target("/tv/v2/search?type=people"), ("search", ("people", None)))
        for path in ("/tv/v2/search?type=people&q=", "/tv/v2/search?type=people&q=a", "/tv/v2/search?type=people&",
                     "/tv/v2/search?type=people&x=1", "/tv/v2/search?type=people&q=ab&x=1", "/tv/v2/search?type=People",
                     "/tv/v2/search?type=people\n", "/tv/v2/search/?type=people", "/tv/v2/search?type=peopl%65"):
            with self.subTest(path=path):
                self.assertIsNone(search.target(path))

    def test_the_raw_cap_is_576_atoms(self):
        full = "%E3%82%A2" * 64  # 192 atoms, 576 characters
        self.assertEqual(len(full), 576)
        self.assertEqual(search.target("/tv/v2/search?type=all&q=" + full), ("search", ("all", full)))
        self.assertEqual(len(full), 9 * 64)
        escaped = "%41" * 576
        self.assertEqual(search.target("/tv/v2/search?type=all&q=" + escaped), ("search", ("all", escaped)))
        self.assertIsNone(search.target("/tv/v2/search?type=all&q=" + "%41" * 577))

    def test_the_path_alone_is_listed_for_cors(self):
        self.assertEqual(search.PATHS, ("/tv/v2/search",))


class TermTest(unittest.TestCase):
    def test_a_term_is_decoded_normalized_and_collapsed(self):
        for raw, term in (("dune", "dune"), ("Dune%202021", "Dune 2021"), ("tmdb%3A603", "tmdb:603"),
                          ("%20%20a%20%20%20b%20", "a b"), ("e%CC%81e", "ée"), ("a%00b%0Ac%09d", "a b c d"),
                          ("a%E2%80%8Bb", "a b"), ("a%C2%A0%C2%A0b", "a b"), ("%E3%82%A2%E3%83%8B%E3%83%A1", "アニメ"),
                          ("a%E2%80%A8b", "a b")):
            with self.subTest(raw=raw):
                self.assertEqual(search.decode_term(raw), term)

    def test_a_bad_term_is_a_400(self):
        for raw in ("%C3%28", "%ED%A0%80%ED%A0%80", "%FF%FF", "%00%00", "%0A%0A", "%20%20", "a%20", "%20a",
                    "%E2%80%8B%E2%80%8B", "a" * 65, "%F0%9F%98%80" * 33):
            with self.subTest(raw=raw):
                with self.assertRaises(search.Rejected) as caught:
                    search.decode_term(raw)
                self.assertEqual(caught.exception.status, 400)

    def test_length_counts_utf16_units(self):
        self.assertEqual(search.decode_term("ab"), "ab")
        self.assertEqual(search.decode_term("a" * 64), "a" * 64)
        self.assertEqual(search.decode_term("%F0%9F%98%80" * 32), "\U0001f600" * 32)  # 64 units
        self.assertEqual(search.decode_term("%F0%9F%98%80"), "\U0001f600")  # one character, two units

    def test_the_term_never_exceeds_the_200_byte_upstream_limit(self):
        term = search.decode_term("%E3%82%A2" * 64)
        self.assertEqual(len(term.encode("utf-8")), 192)
        self.assertLessEqual(len(term.encode("utf-8")), 200)
        self.assertLessEqual(search.MAX_UNITS * 3, 200)

    def test_a_lone_surrogate_is_refused(self):
        with self.assertRaises(search.Rejected):
            search.normalize("ab\ud800")


def entry(kind, number, name):
    return ("%s:%s" % (kind, number), {"title": name, "kind": kind}, {})


class RankTest(unittest.TestCase):
    def test_exact_names_first_one_per_group_then_the_groups_interleave(self):
        movies = [entry("movie", n, name) for n, name in ((1, "Dune Part Two"), (2, "DUNE"), (3, "Dune"), (4, "Dune 1984"))]
        shows = [entry("show", n, name) for n, name in ((5, "Dune: Prophecy"), (6, "dune"), (7, "Sandworms"))]
        order = [ident for ident, _, _ in search.top_matches("Dune", movies, shows)]
        self.assertEqual(order, ["movie:2", "show:6", "movie:1", "show:5", "movie:3", "show:7"])

    def test_without_an_exact_name_the_groups_alternate(self):
        movies = [entry("movie", n, "M%d" % n) for n in (1, 2, 3)]
        shows = [entry("show", n, "S%d" % n) for n in (4, 5)]
        order = [ident for ident, _, _ in search.top_matches("zzz", movies, shows)]
        self.assertEqual(order, ["movie:1", "show:4", "movie:2", "show:5", "movie:3"])

    def test_at_most_six(self):
        movies = [entry("movie", n, "M%d" % n) for n in range(1, 21)]
        shows = [entry("show", n, "S%d" % n) for n in range(1, 21)]
        self.assertEqual(len(search.top_matches("zzz", movies, shows)), 6)

    def test_exact_matching_ignores_case_and_surrounding_space(self):
        movies = [entry("movie", 1, "Other"), entry("movie", 2, " Dune ")]
        order = [ident for ident, _, _ in search.top_matches("dUNE", movies, [entry("show", 3, "Z")])]
        self.assertEqual(order[0], "movie:2")


def reference_rank_top(term, movies, shows, cap=6):
    """A literal port of HolyArrs rankTop (search-address.ts): pull the exact hits out, interleave the rest."""
    wanted = term.strip().lower()
    groups = [list(movies), list(shows)]
    first = []
    for group in groups:
        for item in group:
            if item[1]["title"].strip().lower() == wanted:
                first.append(item)
                break
    rest = [[item for item in group if item not in first] for group in groups]
    out = list(first)
    for rank in range(max(len(group) for group in rest)):
        for group in rest:
            if rank < len(group):
                out.append(group[rank])
    return out[:cap]


class RankPortTest(unittest.TestCase):
    def test_an_exact_hit_does_not_cost_its_group_a_turn(self):
        movies = [entry("movie", 1, "Other"), entry("movie", 2, "Dune"), entry("movie", 3, "M3")]
        shows = [entry("show", 4, "S4"), entry("show", 5, "S5")]
        order = [ident for ident, _, _ in search.top_matches("dune", movies, shows)]
        self.assertEqual(order, ["movie:2", "movie:1", "show:4", "movie:3", "show:5"])

    def test_exact_matching_is_lowercase_not_casefold(self):
        movies = [entry("movie", 1, "x"), entry("movie", 2, "Straße")]
        order = [ident for ident, _, _ in search.top_matches("strasse", movies, [entry("show", 3, "y")])]
        self.assertEqual(order[0], "movie:1")

    def test_the_order_matches_the_rank_top_port_on_random_inputs(self):
        import random
        rng = random.Random(7)
        names = ["dune", "Dune", " DUNE ", "a", "b", "c", "d"]
        for _ in range(3000):
            movies = [entry("movie", n, rng.choice(names)) for n in range(rng.randint(0, 9))]
            shows = [entry("show", 100 + n, rng.choice(names)) for n in range(rng.randint(0, 9))]
            got = search.top_matches("dune", movies, shows)
            self.assertEqual(got, reference_rank_top("dune", movies, shows), (movies, shows))


class BucketTest(unittest.TestCase):
    def test_six_then_refused_then_refilled_at_one_and_a_half_a_second(self):
        now = [10.0]
        bucket = search.Bucket(6, 1.5, lambda: now[0])
        self.assertEqual([bucket.take() for _ in range(7)], [True] * 6 + [False])
        now[0] += 0.5
        self.assertFalse(bucket.take())  # 0.75 of a token
        now[0] += 0.2
        self.assertTrue(bucket.take())  # 1.05
        self.assertFalse(bucket.take())
        now[0] += 100
        self.assertEqual([bucket.take() for _ in range(7)], [True] * 6 + [False])  # never above capacity

    def test_a_clock_that_goes_back_gives_nothing(self):
        now = [10.0]
        bucket = search.Bucket(1, 1.5, lambda: now[0])
        self.assertTrue(bucket.take())
        now[0] = 5.0
        self.assertFalse(bucket.take())


if __name__ == "__main__":
    unittest.main()
