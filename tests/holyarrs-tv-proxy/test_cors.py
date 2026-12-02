"""CORS for the TV page, whose Origin is the literal "null"."""
import json
import socket
import unittest
from unittest import mock

from support import POPULAR, TRENDING, FakeUpstream, ProxyCase, catalog

NULL = [("Origin", "null")]


class CorsTest(ProxyCase):
    def setUp(self):
        self.fake = FakeUpstream(self)
        catalog(self.fake)
        self.age = 0
        self.start(self.fake.url, clock=lambda: 500.0 + self.age)

    def exchange(self, path="/tv/v1/home", method="GET", headers=NULL, host=None):
        """(status, every response header line in order, body), duplicates kept."""
        lines = ["%s %s HTTP/1.1" % (method, path), "Host: " + (host or "127.0.0.1:%d" % self.port)]
        lines += ["%s: %s" % pair for pair in headers]
        with socket.create_connection(("127.0.0.1", self.port), timeout=5) as sock:
            sock.sendall(("\r\n".join(lines) + "\r\n\r\n").encode("latin-1"))
            reply = sock.makefile("rb").read()
        head, _, body = reply.partition(b"\r\n\r\n")
        status, *fields = head.decode("latin-1").split("\r\n")
        return int(status.split()[1]), [tuple(field.split(": ", 1)) for field in fields], body

    def cors(self, fields):
        return sorted((name, value) for name, value in fields
                      if name.lower() == "vary" or name.lower().startswith("access-control-"))

    def allowed(self, status, **request):
        got, fields, body = self.exchange(**request)
        self.assertEqual(got, status, request)
        self.assertEqual(self.cors(fields), [("Access-Control-Allow-Origin", "null"), ("Vary", "Origin")], request)
        return json.loads(body)

    def denied(self, status, **request):
        got, fields, body = self.exchange(**request)
        self.assertEqual(got, status, request)
        self.assertEqual(self.cors(fields), [], request)
        return fields, body

    def break_upstream(self, *paths):
        for path in paths:
            self.fake.routes[path] = {"status": 500}

    def test_live_home(self):
        self.assertEqual(self.allowed(200)["source"], "live")

    def test_partial_home(self):
        self.break_upstream(POPULAR)
        with self.assertLogs("holyarrs-tv-proxy"):
            self.assertEqual(self.allowed(200)["source"], "partial")

    def test_stale_home(self):
        self.allowed(200)
        self.age = 200
        self.break_upstream(TRENDING, POPULAR)
        with self.assertLogs("holyarrs-tv-proxy"):
            self.assertEqual(self.allowed(200)["source"], "stale")

    def test_unavailable_home(self):
        self.break_upstream(TRENDING, POPULAR)
        with self.assertLogs("holyarrs-tv-proxy"):
            self.allowed(503)

    def test_internal_error(self):
        with mock.patch("proxy.Catalog.home", side_effect=RuntimeError), self.assertLogs("holyarrs-tv-proxy"):
            self.allowed(500)

    def test_health(self):
        self.allowed(200, path="/healthz")

    def test_guard_errors_on_an_allowed_origin_are_readable(self):
        for path in ("/tv/v1/home", "/healthz"):
            self.allowed(400, path=path + "?a=1")
            self.allowed(400, path=path, headers=NULL + [("Content-Length", "2")])
            self.allowed(400, path=path, headers=NULL + [("Transfer-Encoding", "chunked")])

    def test_no_origin_is_served_without_cors(self):
        for path in ("/tv/v1/home", "/healthz"):
            self.denied(200, path=path, headers=[])
            self.denied(400, path=path + "?a=1", headers=[])

    def test_other_origins_are_refused_and_never_reflected(self):
        for origin in ("http://evil.test", "*", "NULL", "", "null ", "null, http://evil.test"):
            for path in ("/tv/v1/home", "/healthz", "/tv/v1/home?a=1"):
                fields, body = self.denied(403, path=path, headers=[("Origin", origin)])
                self.assertNotIn("evil", str(fields) + body.decode())
        self.denied(403, headers=NULL + NULL)
        self.denied(403, headers=NULL + [("Origin", "http://evil.test")])
        self.assertEqual(self.fake.requests, [])

    def test_newlines_cannot_inject_headers(self):
        for origin in ("null\r\n X-Evil: evil", "null\r\n\tevil", "null\n evil", "null\r evil"):
            fields, body = self.denied(403, headers=[("Origin", origin)])
            self.assertNotIn("evil", (str(fields) + body.decode()).lower(), repr(origin))
        # A line break that starts a new request header leaves "Origin: null"; nothing is copied out.
        _, fields, _ = self.exchange(headers=[("Origin", "null\r\nAccess-Control-Allow-Origin: evil")])
        self.assertEqual(self.cors(fields), [("Access-Control-Allow-Origin", "null"), ("Vary", "Origin")])

    def test_bad_host_gets_no_cors(self):
        self.denied(403, host="evil.test")

    def test_other_methods_and_preflight_get_no_cors(self):
        for method in ("OPTIONS", "POST", "PUT", "DELETE"):
            self.denied(405, method=method)

    def test_other_paths_get_no_cors(self):
        self.denied(404, path="/api/v1/auth/me")


if __name__ == "__main__":
    unittest.main()
