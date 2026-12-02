import contextlib
import io
import json
import socket
import unittest

from support import ProxyCase


class GuardTest(ProxyCase):
    def setUp(self):
        self.log = io.StringIO()
        redirect = contextlib.redirect_stderr(self.log)
        redirect.__enter__()
        self.addCleanup(redirect.__exit__, None, None, None)
        self.start()

    def refused(self, status, path="/healthz", **kwargs):
        got, headers, body = self.request(path, **kwargs)
        self.assertEqual(got, status, (path, kwargs))
        envelope = json.loads(body)
        self.assertEqual(envelope["schema_version"], 1)
        self.assertIs(envelope["error"]["retryable"], False)
        self.assertNotIn("Access-Control-Allow-Origin", headers)
        return body

    def raw(self, text):
        with socket.create_connection(("127.0.0.1", self.port), timeout=5) as sock:
            sock.sendall(text.encode())
            return sock.makefile("rb").read()

    def test_query_is_refused(self):
        for path in ("/healthz?", "/healthz?a=1", "/tv/v1/home?row=x"):
            self.refused(400, path)

    def test_body_and_transfer_encoding_are_refused(self):
        self.refused(400, headers=[("Content-Length", "2")], body=b"hi")
        self.refused(400, headers=[("Content-Length", "0"), ("Content-Length", "0")])
        self.refused(400, headers=[("Transfer-Encoding", "chunked")])
        self.assertEqual(self.request("/healthz", headers=[("Content-Length", "0")])[0], 200)

    def test_only_get(self):
        for method in ("POST", "PUT", "DELETE", "OPTIONS", "PATCH", "SECRETVERB"):
            self.assertNotIn(b"SECRETVERB", self.refused(405, method=method))
        self.assertIn(b" 405 ", self.raw("HEAD /healthz HTTP/1.1\r\nHost: 127.0.0.1:%d\r\n\r\n" % self.port))

    def test_unknown_paths(self):
        for path in ("/", "/healthz/", "//healthz", "/tv/v1/home/x", "/api/v1/auth/me", "http://example.test/healthz"):
            self.refused(404, path)

    def test_bad_host(self):
        for host in ("", "evil.test", "127.0.0.1", "127.0.0.1:1", "localhost.evil.test:%d" % self.port):
            self.refused(403, host=host)
        self.refused(403, headers=[("Host", "evil.test")])
        self.assertEqual(self.request("/healthz", host="localhost:%d" % self.port)[0], 200)

    def test_origin_absent_or_null_only(self):
        for origin in ("http://evil.test", "file://", "NULL", ""):
            self.refused(403, headers=[("Origin", origin)])
        self.refused(403, headers=[("Origin", "null"), ("Origin", "http://evil.test")])
        self.assertEqual(self.request("/healthz", headers=[("Origin", "null")])[0], 200)

    def test_nothing_from_the_request_is_logged_or_echoed(self):
        body = self.refused(404, "/SENTINELPATH", headers=[("X-Api-Key", "SENTINELHEADER")])
        reply = self.raw("GET /SENTINELLINE extra junk HTTP/9\r\n\r\n")
        for text in (body.decode(), reply.decode(), self.log.getvalue()):
            self.assertNotIn("SENTINEL", text)


if __name__ == "__main__":
    unittest.main()
