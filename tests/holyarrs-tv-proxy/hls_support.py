"""A fake HolyArrs serving the sanitized HLS fixtures, and a proxy pointed at it."""
import json
import os

from support import NOW, VIDEO_MP4, FakeUpstream, ProxyCase, trailer

TITLE = "movie:1003596"
TRAILER = "/api/v1/trailer/movie/1003596"
TOKEN = "u0pstream" + "t" * 23  # shaped like HolyArrs' stream token
ROOT = "/api/v1/trailer/stream/%s/" % TOKEN
MASTER = ROOT + "manifest.m3u8"
MPEGURL = "application/vnd.apple.mpegurl"
TS = b"G@\x000" + b"v" * 400  # MPEG-TS starts with 0x47
AAC = b"ID3\x03\x00" + b"a" * 300  # packed audio starts with an ID3 tag


def fixture(name):
    with open(os.path.join(os.path.dirname(__file__), "hls", name + ".m3u8"), "rb") as handle:
        return handle.read()


def manifest(body, content_type=MPEGURL, **extra):
    return dict({"body": body, "headers": {"Content-Type": content_type}}, **extra)


def segment(body, content_type="application/octet-stream", **extra):
    return dict({"body": body, "headers": {"Content-Type": content_type}}, **extra)


def hls_trailer(**changes):
    return trailer(**dict({"type": "hls", "mp4_url": VIDEO_MP4, "proxy_url": MASTER, "width": 1280,
                           "height": 720}, **changes))


class HlsCase(ProxyCase):
    def setUp(self):
        self.fake = FakeUpstream(self)
        self.fake.routes.update({
            TRAILER: hls_trailer(),
            MASTER: manifest(fixture("master")),
            ROOT + "seg/48": manifest(fixture("video")),
            ROOT + "seg/43": manifest(fixture("audio")),
            ROOT + "seg/60": segment(TS),
            ROOT + "seg/84": segment(AAC),
        })
        self.age = 0
        self.server = self.start(self.fake.url, now=lambda: NOW + self.age, clock=lambda: 500.0 + self.age)

    def asked(self):
        return [path for path, _ in self.fake.requests]

    def resolve(self, version=2, title=TITLE, headers=()):
        status, headers, body = self.request("/tv/v%d/preview/%s" % (version, title), headers=headers)
        return status, headers, json.loads(body)

    def sources(self, title=TITLE):
        status, _, body = self.resolve(title=title)
        self.assertEqual(status, 200, body)
        return {source["type"]: source for source in body["preview"]["sources"]}

    def token(self):
        return self.sources()["hls"]["url"].split("/")[-2]

    def get(self, name, token=None, **options):
        return self.request("/tv/v1/hls/%s/%s" % (token or self.token(), name), **options)
