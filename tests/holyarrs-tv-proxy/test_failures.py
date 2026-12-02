import contextlib
import http.client
import json
import time
import unittest
from unittest import mock

from support import KEY, POPULAR, TRENDING, FakeUpstream, ProxyCase, catalog

ENVELOPE = {"schema_version": 1, "error": {
    "code": "upstream_unavailable", "message": "Titles are temporarily unavailable.", "retryable": True}}
SECRET = b'{"error": "SENTINELBODY ' + KEY.encode() + b'"}'


class FailureTest(ProxyCase):
    def setUp(self):
        self.fake = FakeUpstream(self)

    def failing(self, reply, kind, upstream=None, **options):
        for path in (TRENDING, POPULAR):
            self.fake.routes[path] = reply
        self.start(upstream or self.fake.url, **options)
        with self.assertLogs("holyarrs-tv-proxy") as logs:
            status, headers, body = self.request("/tv/v1/home")
        self.assertEqual((status, json.loads(body)), (503, ENVELOPE), reply.get("status"))
        output = "\n".join(logs.output)
        self.assertIn("upstream trending: " + kind, output)
        for secret in ("SENTINEL", "hak_", "evil"):
            self.assertNotIn(secret, output + str(headers) + body.decode())

    def test_statuses_are_normalized_without_the_body(self):
        for status, kind in ((401, "auth"), (403, "auth"), (429, "rate_limited"), (404, "unavailable"),
                             (500, "unavailable")):
            self.failing({"status": status, "body": SECRET, "headers": {"X-Evil": "evil"}}, kind)

    def test_redirects_are_not_followed(self):
        for status in (301, 302, 307, 308):
            self.fake.requests.clear()
            self.failing({"status": status, "headers": {"Location": self.fake.url + "/evil"}}, "unavailable")
            self.assertNotIn("/evil", [path for path, _ in self.fake.requests])

    def test_connection_refused(self):
        self.failing({}, "unavailable", upstream="http://127.0.0.1:1")

    def test_timeout(self):
        started = time.monotonic()
        self.failing({"delay": 0.5, "json": {"items": []}}, "timeout", timeout=0.1)
        self.assertLess(time.monotonic() - started, 1.4)

    def test_unusable_bodies(self):
        for body in (SECRET[:-3], b"[]", b'{"items": 5, "arrived": 5}', b"[" * 200000, b"\xff"):
            self.failing({"body": body}, "unavailable")
        self.failing({"body": b'{"items": [], "arrived": []}', "claim": 500}, "unavailable")

    def test_json_cap_is_two_mebibytes(self):
        frame = b'{"items": [], "arrived": [], "pad": "%s"}'
        fits = frame % (b"a" * (2 * 1024 * 1024 - len(frame) + 2))
        over = fits + b" "
        for length in (True, False):
            self.failing({"body": over, "length": length}, "unavailable")
        catalog(self.fake)
        self.fake.routes[TRENDING]["body"] = json.dumps(self.fake.routes[TRENDING].pop("json")).encode().ljust(len(fits))
        self.start(self.fake.url)
        self.assertEqual(self.request("/tv/v1/home")[0], 200)

    def test_no_key_means_no_upstream_call(self):
        self.start(self.fake.url, key=None)
        with self.assertLogs("holyarrs-tv-proxy"):
            self.assertEqual(self.request("/tv/v1/home")[0], 503)
        self.assertEqual(self.fake.requests, [])

    def test_every_upstream_response_is_closed(self):
        import proxy
        opened = []

        class Recorded(http.client.HTTPResponse):
            def __init__(self, *args, **kwargs):
                super().__init__(*args, **kwargs)
                opened.append(self)  # held here, so only an explicit close counts

        replies = ({"status": 500}, {"status": 302}, {"body": b"{}", "length": False},
                   {"body": b"{}", "claim": 9}, {"body": b"too long", "length": False}, {"body": b"too long"})
        with mock.patch.object(http.client.HTTPConnection, "response_class", Recorded):
            for reply in replies:
                self.fake.routes[TRENDING] = reply
                with contextlib.suppress(proxy.UpstreamError):
                    proxy.fetch(self.fake.url, TRENDING, KEY, cap=4)
                # The fake server's side uses http.server, not HTTPResponse: only fetch is recorded.
                self.assertTrue(opened.pop().isclosed(), reply)

    def test_proxy_bug_is_an_internal_error(self):
        def broken():
            raise ValueError("SENTINELBUG")

        catalog(self.fake)
        self.start(self.fake.url, now=broken)
        with self.assertLogs("holyarrs-tv-proxy") as logs:
            status, _, body = self.request("/tv/v1/home")
        self.assertEqual((status, json.loads(body)["error"]["code"]), (500, "internal"))
        self.assertNotIn("SENTINEL", body.decode() + "\n".join(logs.output))


if __name__ == "__main__":
    unittest.main()
