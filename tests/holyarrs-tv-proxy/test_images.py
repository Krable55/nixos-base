import json
import unittest

from support import CACHED, KEY, FakeUpstream, ProxyCase

TMDB_PATH, TMDB_UP = "/img/t/w342/abc_1.jpg", "/api/v1/artwork/tmdb/w342/abc_1.jpg"
CACHE_PATH, CACHE_UP = "/img/c/" + CACHED, "/api/v1/artwork/" + CACHED
CAP = 5 * 1024 * 1024


class ImageTest(ProxyCase):
    def setUp(self):
        self.fake = FakeUpstream(self)
        self.start(self.fake.url)

    def image(self, body=b"\xff\xd8img", content_type="image/jpeg", path=TMDB_PATH, **reply):
        self.fake.routes[TMDB_UP] = dict({"body": body, "headers": {"Content-Type": content_type}}, **reply)
        return self.request(path)

    def test_both_routes_pass_the_picture_through(self):
        self.fake.routes[CACHE_UP] = {"body": b"png", "headers": {
            "Content-Type": "image/png", "Set-Cookie": "s=1", "Location": "http://evil.test/"}}
        status, headers, body = self.request(CACHE_PATH)
        self.assertEqual((status, body), (200, b"png"))
        self.assertEqual(headers, {"Content-Type": "image/png", "Content-Length": "3",
                                   "X-Content-Type-Options": "nosniff"})
        self.assertEqual(self.image()[::2], (200, b"\xff\xd8img"))
        self.assertEqual([path for path, _ in self.fake.requests], [CACHE_UP, TMDB_UP])
        for _, sent in self.fake.requests:
            self.assertEqual(set(sent), {"host", "x-api-key", "accept", "user-agent"})
            self.assertEqual((sent["x-api-key"], sent["accept"]), (KEY, "image/jpeg, image/png, image/webp"))

    def test_accepted_content_types(self):
        for sent, got in (("image/webp", "image/webp"), ("IMAGE/PNG; x=1", "image/png")):
            self.assertEqual(self.image(content_type=sent)[1]["Content-Type"], got)
        for sent in ("image/svg+xml", "image/gif", "text/html", "application/json", ""):
            with self.assertLogs("holyarrs-tv-proxy"):
                status, _, body = self.image(b"SENTINELBODY", sent)
            self.assertEqual(status, 503, sent)
            self.assertNotIn(b"SENTINEL", body)
        with self.assertLogs("holyarrs-tv-proxy"):
            self.assertEqual(self.image(headers={"Content-Type": "image/png", "Content-Encoding": "gzip"})[0], 503)

    def test_cap_is_five_mebibytes(self):
        self.assertEqual(len(self.image(b"a" * CAP)[2]), CAP)
        for length in (True, False):
            with self.assertLogs("holyarrs-tv-proxy"):
                self.assertEqual(self.image(b"a" * (CAP + 1), length=length)[0], 503)

    def test_failures_are_normalized(self):
        for upstream, expected in ((401, 503), (403, 503), (429, 503), (302, 503), (500, 503), (404, 404)):
            with self.assertLogs("holyarrs-tv-proxy") as logs:
                status, _, body = self.image(b"SENTINELBODY", status=upstream)
            self.assertEqual(status, expected)
            self.assertNotIn("SENTINEL", body.decode() + "\n".join(logs.output))
            self.assertNotIn("abc_1", "\n".join(logs.output))
        self.assertEqual(json.loads(body)["error"]["retryable"], False)

    def test_only_validated_routes_reach_upstream(self):
        for path in ("/img/t/w1/abc.jpg", "/img/t/w342/abc.svg", "/img/t/w342/..", "/img/t/w342/.abc.jpg",
                     "/img/t/w342/a%2f.jpg", "/img/t/w342/a/b.jpg", "/img/t/w342/abc.jpg/", "/img/c/..",
                     "/img/c/../auth/me", "/img/c/%2e%2e.jpg", "/img/c/a..jpg", "/img/c/.a.jpg", "/img/c/a",
                     "/img/c/tmdb/w342/abc.jpg", "/img/c/a\\b.jpg", "/img/x/abc.jpg", "/img/c/" + "a" * 200 + ".jpg"):
            self.assertEqual(self.request(path)[0], 404, path)
        self.assertEqual(self.request(TMDB_PATH + "?a=1")[0], 400)
        self.assertEqual(self.fake.requests, [])


if __name__ == "__main__":
    unittest.main()
