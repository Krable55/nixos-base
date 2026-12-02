"""Shared fixtures: a local fake HolyArrs and a proxy under test, both on loopback."""
import contextlib
import http.client
import json
import os
import sys
import tempfile
import threading
import time
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

sys.path.insert(0, os.path.join(os.path.dirname(__file__), "..", "..", "packages", "holyarrs-tv-proxy"))

# Sentinel shaped like a real key; it must never show up in output.
KEY = "hak_SENTINEL" + "Zz9_-" * 7
assert len(KEY) == 47


def serve(test, server):
    """Serve until the test ends, then leave no listening socket or server thread behind."""
    server.daemon_threads = False  # so that server_close() joins the request threads
    thread = threading.Thread(target=server.serve_forever, kwargs={"poll_interval": 0.01}, daemon=True)

    def stop():
        server.shutdown()
        thread.join(timeout=5)
        server.server_close()
        test.assertFalse(thread.is_alive(), "server thread did not stop")

    thread.start()
    test.addCleanup(stop)
    return server


class FakeUpstream:
    def __init__(self, test):
        self.routes = {}
        self.requests = []
        fake = self

        class Handler(BaseHTTPRequestHandler):
            def do_GET(self):
                fake.requests.append((self.path, {k.lower(): v for k, v in self.headers.items()}))
                reply = fake.routes.get(self.path, {"status": 404})
                reply.get("before", lambda: None)()
                time.sleep(reply.get("delay", 0))
                body = reply.get("body", b"")
                if "json" in reply:
                    body = json.dumps(reply["json"]).encode()
                try:
                    self.send_response(reply.get("status", 200))
                    for name, value in reply.get("headers", {}).items():
                        self.send_header(name, value)
                    if reply.get("length", True):
                        self.send_header("Content-Length", str(reply.get("claim", len(body))))
                    self.end_headers()
                    self.wfile.write(body)
                    reply.get("more", lambda out: None)(self.wfile)
                    reply.get("after", lambda: None)()
                except OSError:
                    pass

            def log_message(self, *args):
                pass

        self.server = serve(test, ThreadingHTTPServer(("127.0.0.1", 0), Handler))
        self.url = "http://127.0.0.1:%d" % self.server.server_address[1]


class ProxyCase(unittest.TestCase):
    def credentials(self, key=KEY):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        if key is not None:
            with open(os.path.join(directory.name, "api-key"), "w") as handle:
                handle.write(key + "\n")
        return {"CREDENTIALS_DIRECTORY": directory.name}

    def start(self, upstream="http://127.0.0.1:9", key=KEY, **options):
        import proxy
        server = proxy.make_server(("127.0.0.1", 0), upstream, environ=self.credentials(key), **options)
        self.port = serve(self, server).server_address[1]
        return server

    def request(self, path, method="GET", headers=None, body=None, host=None):
        connection = http.client.HTTPConnection("127.0.0.1", self.port, timeout=5)
        with contextlib.closing(connection):
            connection.putrequest(method, path, skip_host=True, skip_accept_encoding=True)
            if host != "":
                connection.putheader("Host", host or "127.0.0.1:%d" % self.port)
            for name, value in (headers or []):
                connection.putheader(name, value)
            connection.endheaders(body)
            with connection.getresponse() as response:
                return response.status, dict(response.getheaders()), response.read()


TRENDING = "/api/v1/discover?row=trending"
POPULAR = "/api/v1/discover?row=popular"
HOME = "/api/v1/home"
TMDB = "https://image.tmdb.org/t/p/"
CACHED = "0123456789abcdef0123456789abcdef.jpg"


def item(tmdb_id, name, kind="movie", **extra):
    return dict({"tmdb_id": str(tmdb_id), "kind": kind, "name": name, "genres": []}, **extra)


def catalog(fake):
    """Answers in the shapes HolyArrs sends (DiscoverItem and HomeCard)."""
    lighthouse = item(1001, "The Last Lighthouse", year=2024, overview="A signal.",
                      poster=TMDB + "w342/abc_1.jpg", backdrop=TMDB + "w1280/def-2.jpg")
    fake.routes[TRENDING] = {"json": {"row": "trending", "items": [lighthouse, item(2001, "Night Freight", "show")]}}
    fake.routes[POPULAR] = {"json": {"row": "popular", "items": [item(2001, "Night Freight", "show")]}}
    fake.routes[HOME] = {"json": {"arrived": [
        {"key": "a7", "kind": "show", "title_id": 7, "name": "Paper Satellites", "year": 2025,
         "poster": "/api/v1/artwork/" + CACHED, "backdrop": ""},
        {"key": "a8", "kind": "artist", "title_id": 8, "name": "A Band"},
    ]}}


MOVIE_TRAILER = "/api/v1/trailer/movie/603"
NOW = 1_800_000_000  # the proxy's wall clock in preview tests
VIDEO = "https://rr3---sn-ab5l6n7s.googlevideo.com/videoplayback?sig=SENTINELSIG"
VIDEO_MP4 = "https://rr4---sn-ab5l6n7s.googlevideo.com/videoplayback?sig=SENTINELMP4"


def rfc3339(seconds):
    return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(seconds))


def trailer(**changes):
    """A TrailerStream as HolyArrs sends it, good for an hour after NOW. None removes a field."""
    value = dict({"type": "mp4", "url": VIDEO, "expires_at": rfc3339(NOW + 3600), "audio": True,
                  "key": "SENTINELKEYID", "proxy_url": "/api/v1/trailer/relay?k=SENTINELRELAY"}, **changes)
    return {"json": {name: field for name, field in value.items() if field is not None}}
