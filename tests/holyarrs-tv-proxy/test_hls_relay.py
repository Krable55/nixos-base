"""GET /tv/v2/preview and /tv/v1/hls: resolve an HLS trailer and relay it through opaque local paths."""
import contextlib
import io
import json
import re
import socket
import threading
import time
import unittest
from unittest import mock

from hls_support import (AAC, MASTER, MPEGURL, ROOT, TITLE, TOKEN, TRAILER, TS, HlsCase, fixture, hls_trailer,
                         manifest, segment)
from support import KEY, VIDEO_MP4
import hls  # importable once support has extended the path
import media


class ResolveTest(HlsCase):
    def test_h9_both_sources_with_nothing_from_upstream(self):
        status, headers, raw = self.request("/tv/v2/preview/" + TITLE, headers=[("Origin", "null")])
        body = json.loads(raw)
        token = body["preview"]["sources"][0]["url"].split("/")[-2]
        self.assertRegex(token, r"^[A-Za-z0-9_-]{32}$")
        self.assertEqual((status, body), (200, {"schema_version": 2, "preview": {"expires_in": 1200, "sources": [
            {"type": "hls", "url": "/tv/v1/hls/%s/m.m3u8" % token, "audio": True, "width": 1280, "height": 720},
            {"type": "mp4", "url": "/tv/v1/media/" + token, "audio": False}]}}))
        self.assertEqual((headers["Cache-Control"], headers["Access-Control-Allow-Origin"]), ("no-store", "null"))
        self.assertEqual(self.asked(), [TRAILER, MASTER])
        for _, sent in self.fake.requests:
            self.assertEqual(sent["x-api-key"], KEY)
        for secret in (b"proxy_url", KEY.encode(), TOKEN.encode(), b"googlevideo", b"api/v1", b"SENTINEL"):
            self.assertNotIn(secret, raw)

    def test_an_mp4_trailer_offers_mp4_only_and_reads_no_manifest(self):
        self.fake.routes[TRAILER] = hls_trailer(type="mp4", url=VIDEO_MP4, audio=True)
        self.assertEqual(list(self.sources()), ["mp4"])
        self.assertTrue(self.sources()["mp4"]["audio"])
        self.assertNotIn(MASTER, self.asked())

    def test_any_other_proxy_url_is_never_fetched(self):
        for number, bad in enumerate((None, 7, ROOT + "seg/6", MASTER + "?a=1", "http://127.0.0.1" + MASTER,
                                      "/api/v1/trailer/stream/../manifest.m3u8", "/api/v1/auth/me",
                                      "/api/v1/trailer/stream/%s/manifest.m3u8" % ("t" * 129))):
            title = "movie:%d" % (number + 1)
            self.fake.routes["/api/v1/trailer/movie/%d" % (number + 1)] = hls_trailer(proxy_url=bad)
            del self.fake.requests[:]
            self.assertEqual(list(self.sources(title)), ["mp4"], bad)
            self.assertEqual(len(self.asked()), 1, bad)

    def test_h2_h13_h16_a_master_that_cannot_be_used_leaves_mp4(self):
        good = fixture("master")
        vp9 = b"\n".join(line for line in good.split(b"\n") if b"avc1" not in line)
        bad = (manifest(vp9), manifest(good, "text/plain"), manifest(good, status=500),
               manifest(good, headers={"Content-Type": MPEGURL, "Content-Encoding": "gzip"}),
               manifest(good + b"#" * (256 * 1024)), manifest(good, claim=len(good) + 1),
               manifest(b"", status=302, headers={"Location": ROOT + "elsewhere", "Content-Type": MPEGURL}),
               manifest(good.replace(b"seg/48", b"https://x.googlevideo.com/v")),
               manifest(good.replace(b'"seg/43"', b'"../../other"')))
        for number, reply in enumerate(bad):
            title = "movie:%d" % (number + 1)
            self.fake.routes["/api/v1/trailer/movie/%d" % (number + 1)] = hls_trailer()
            self.fake.routes[MASTER] = reply
            self.assertEqual(list(self.sources(title)), ["mp4"], number)
        self.assertNotIn(ROOT + "elsewhere", self.asked())

    def test_a_slow_master_is_given_up_within_the_resolve_deadline(self):
        self.server.resolve_deadline = 0.3
        self.fake.routes[MASTER] = manifest(fixture("master"), delay=1)
        started = time.monotonic()
        self.assertEqual(list(self.sources()), ["mp4"])
        self.assertLess(time.monotonic() - started, 0.9)

    def test_the_default_limits(self):
        self.assertEqual((self.server.resolve_deadline, self.server.manifest_timeout), (3.5, 2.0))

    def test_hls_alone_is_offered_by_v2_and_not_by_v1(self):
        self.fake.routes[TRAILER] = hls_trailer(mp4_url=None)
        found = self.sources()
        self.assertEqual(list(found), ["hls"])
        self.assertEqual(self.resolve(version=1)[0], 404)
        token = found["hls"]["url"].split("/")[-2]
        self.assertEqual(self.request("/tv/v1/media/" + token)[0], 404)

    def test_neither_source_is_not_found(self):
        self.fake.routes[TRAILER] = hls_trailer(mp4_url=None, proxy_url=None)
        status, headers, body = self.resolve(headers=[("Origin", "null")])
        self.assertEqual((status, body["error"]), (404, {"code": "not_found", "message": "No preview is available.",
                                                         "retryable": False}))
        self.assertEqual(headers["Access-Control-Allow-Origin"], "null")

    def test_errors_match_v1(self):
        for reply in ({"status": 500}, {"status": 404}, {"json": []}, hls_trailer(expires_at="soon"),
                      hls_trailer(mp4_audio="yes"), hls_trailer(expires_at="2000-01-01T00:00:00Z")):
            self.fake.routes[TRAILER] = reply
            first, second = self.resolve(version=1), self.resolve(version=2)
            self.assertEqual((first[0], first[2]), (second[0], second[2]))
        self.assertNotIn(MASTER, self.asked())

    def test_queries_and_other_ids_are_not_found_without_an_upstream_call(self):
        for path in ("/tv/v2/preview/%s?x=1" % TITLE, "/tv/v2/preview/%s?" % TITLE, "/tv/v2/preview/movie:0",
                     "/tv/v2/preview/%s/" % TITLE, "/tv/v2/preview/"):
            status, headers, body = self.request(path)
            self.assertEqual((status, json.loads(body)["error"]["code"], headers["Cache-Control"]),
                             (404, "not_found", "no-store"), path)
        self.assertEqual(self.asked(), [])

    def test_v1_and_v2_share_one_token_and_the_master_is_read_once(self):
        first = self.resolve(version=1)[2]
        self.assertEqual(set(first["preview"]), {"url", "expires_in", "audio"})
        self.assertNotIn(MASTER, self.asked())
        token = first["preview"]["url"].rpartition("/")[2]
        self.assertEqual(self.token(), token)
        self.assertEqual(self.token(), token)
        self.assertEqual(self.resolve(version=1)[2], first)
        self.assertEqual(self.asked().count(MASTER), 1)


class LandscapeOnlyTest(HlsCase):
    def trailer(self, number, **changes):
        self.fake.routes["/api/v1/trailer/movie/%d" % number] = hls_trailer(**changes)
        return "movie:%d" % number

    def assert_no_preview(self, title):
        status, _, body = self.resolve(title=title)
        self.assertEqual((status, body.get("error", {}).get("code")), (404, "not_found"), title)

    def test_declared_narrow_dimensions_offer_neither_source(self):
        sizes = ((360, 340), (360, 640), (640, 480), (718, 480))
        for number, (width, height) in enumerate(sizes, 1):
            for kind in ({"width": width, "height": height},
                         {"width": width, "height": height, "type": "mp4", "url": VIDEO_MP4}):
                del self.fake.requests[:]
                self.assert_no_preview(self.trailer(number, **kind))
                self.assertNotIn(MASTER, self.asked())

    def test_declared_3_2_and_16_9_keep_both_sources(self):
        for number, (width, height) in enumerate(((720, 480), (1920, 1080)), 1):
            self.assertEqual(list(self.sources(self.trailer(number, width=width, height=height))), ["hls", "mp4"])

    def test_missing_dimensions_keep_the_mp4(self):
        portrait = fixture("master").replace(b"RESOLUTION=", b"RESOLUTION=1x1,X=")
        for number, absent in enumerate(({"width": None, "height": None}, {"width": None}, {"height": None}), 1):
            self.fake.routes[MASTER] = manifest(portrait)
            self.assertEqual(list(self.sources(self.trailer(number, **absent))), ["mp4"], absent)
            title = self.trailer(number + 10, type="mp4", url=VIDEO_MP4, **absent)
            self.assertEqual(list(self.sources(title)), ["mp4"], absent)

    def test_a_portrait_only_master_without_an_mp4_is_not_found(self):
        self.fake.routes[MASTER] = manifest(b'#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=900000,RESOLUTION=360x640,'
                                            b'CODECS="avc1.4D401E,mp4a.40.2"\nseg/48\n')
        self.assert_no_preview(self.trailer(1, mp4_url=None, width=None, height=None))

    def test_v1_still_serves_a_narrow_mp4_and_its_token_does_not_reach_v2(self):
        title = self.trailer(1, width=360, height=640)
        status, _, first = self.resolve(version=1, title=title)
        self.assertEqual((status, set(first["preview"])), (200, {"url", "expires_in", "audio"}))
        self.assert_no_preview(title)
        self.assertEqual(self.resolve(version=1, title=title)[2], first)


class Held:
    """An upstream hook that waits until the test lets it go."""

    def __init__(self, test):
        self.reached, self.released = threading.Event(), threading.Event()
        test.addCleanup(self.released.set)

    def __call__(self, *ignored):
        self.reached.set()
        if not self.released.wait(5):
            raise AssertionError("hold was never released")


class RelayCase(HlsCase):
    def setUp(self):
        super().setUp()
        self.live = self.token()
        del self.fake.requests[:]

    def fetch(self, name, **options):
        return self.get(name, token=self.live, **options)

    def ready(self):
        for name in ("v.m3u8", "a.m3u8"):
            self.assertEqual(self.fetch(name)[0], 200)
        del self.fake.requests[:]

    def in_background(self, name):
        answers = []
        thread = threading.Thread(target=lambda: answers.append(self.fetch(name)), daemon=True)
        thread.start()
        self.addCleanup(thread.join, 5)
        return thread, answers

    def wait_for(self, condition):
        deadline = time.monotonic() + 5
        while not condition():
            self.assertLess(time.monotonic(), deadline)
            time.sleep(0.005)


class PlaylistTest(RelayCase):
    def test_the_master_is_synthesized_without_an_upstream_call(self):
        status, headers, body = self.fetch("m.m3u8", headers=[("Origin", "null")])
        self.assertEqual((status, body.decode()), (200, hls.master(hls.select(fixture("master")))))
        self.assertEqual({name: headers[name] for name in headers}, {
            "Content-Type": MPEGURL, "Content-Length": str(len(body)), "Cache-Control": "no-store",
            "X-Content-Type-Options": "nosniff"})
        self.assertEqual(self.asked(), [])

    def test_media_playlists_are_read_once_when_first_asked_for(self):
        for name, path, track in (("v.m3u8", "seg/48", "v"), ("a.m3u8", "seg/43", "a")):
            expected = hls.media(fixture("video" if track == "v" else "audio"), ROOT + path, TOKEN, track).text
            for _ in range(2):
                status, headers, body = self.fetch(name)
                self.assertEqual((status, body.decode()), (200, expected))
                self.assertEqual((headers["Content-Type"], headers["Cache-Control"]), (MPEGURL, "no-store"))
                self.assertNotIn("Access-Control-Allow-Origin", headers)
        self.assertEqual(self.asked(), [ROOT + "seg/48", ROOT + "seg/43"])
        self.assertEqual(self.fake.requests[0][1]["x-api-key"], KEY)

    def test_h13_h16_a_playlist_that_cannot_be_used_is_502_and_may_be_asked_again(self):
        self.server.manifest_timeout = 0.3
        good = fixture("video")
        for reply in (manifest(good, "text/html"), manifest(good, status=404), manifest(good + b"#" * 262144),
                      manifest(good, delay=0.6), manifest(good.replace(b"#EXT-X-ENDLIST", b"")),
                      manifest(good, status=302, headers={"Location": ROOT + "elsewhere", "Content-Type": MPEGURL})):
            self.fake.routes[ROOT + "seg/48"] = reply
            self.assertEqual(self.fetch("v.m3u8")[0], 502, reply.get("status"))
        self.assertNotIn(ROOT + "elsewhere", self.asked())
        self.fake.routes[ROOT + "seg/48"] = manifest(good)
        self.assertEqual(self.fetch("v.m3u8")[0], 200)

    def test_a_muxed_title_has_no_audio_playlist(self):
        muxed = (b'#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=900000,RESOLUTION=640x360,'
                 b'CODECS="avc1.4D401E,mp4a.40.2"\nseg/48\n')
        self.fake.routes[MASTER] = manifest(muxed)
        self.fake.routes["/api/v1/trailer/movie/5"] = hls_trailer()
        self.live = self.sources("movie:5")["hls"]["url"].split("/")[-2]
        self.assertEqual(self.fetch("a.m3u8")[0], 404)
        self.assertEqual(self.fetch("a/0")[0], 404)
        self.assertEqual(self.fetch("v.m3u8")[0], 200)

    def test_h11_only_the_exact_paths_exist_and_nothing_else_reaches_upstream(self):
        base = "/tv/v1/hls/" + self.live
        for path in (base, base + "/", base + "/m.m3u8?x=1", base + "/m.m3u8?", base + "/m.m3u8/",
                     base + "/v/01", base + "/v/10000", base + "/v/-1", base + "/b/0", base + "/x.m3u8",
                     base + "%2Fm.m3u8", base + "/v%2F0", base + "/v/../m.m3u8", base + "//m.m3u8",
                     "/tv/v1/hls/" + self.live[:-1] + "/m.m3u8", "/tv/v1/hls/", "/" + base + "/m.m3u8"):
            self.assertEqual(self.request(path)[0], 404, path)
        for name in ("v/0", "a/0", "v/i"):  # their playlist has not been read
            self.assertEqual(self.fetch(name)[0], 404, name)
        self.assertEqual(self.asked(), [])
        self.ready()
        for name in ("v/24", "a/9999", "v/i", "a/i"):
            self.assertEqual(self.fetch(name)[0], 404, name)
        self.assertEqual(self.asked(), [])

    def test_guards_and_methods(self):
        for headers in ([("Origin", "http://evil.test")],):
            self.assertEqual(self.fetch("m.m3u8", headers=headers)[0], 403)
        self.assertEqual(self.fetch("m.m3u8", host="evil.test")[0], 403)
        for method in ("POST", "HEAD", "OPTIONS"):
            self.assertEqual(self.fetch("m.m3u8", method=method)[0], 405, method)

    def test_h12_bad_expired_and_revoked_tokens_answer_alike(self):
        self.ready()
        unknown = self.get("m.m3u8", token="x" * 32)
        self.age = 1200
        for name in ("m.m3u8", "v.m3u8", "v/0"):
            answer = self.fetch(name)
            self.assertEqual((answer[0], answer[2]), (404, unknown[2]), name)
        self.age = 0
        self.fake.routes["/api/v1/trailer/movie/5"] = hls_trailer()
        self.sources("movie:5")
        del self.fake.requests[:]
        for name in ("m.m3u8", "v.m3u8", "v/0"):
            self.assertEqual(self.fetch(name)[::2], unknown[::2], name)
        self.assertEqual(self.asked(), [])


class SegmentTest(RelayCase):
    def setUp(self):
        super().setUp()
        self.ready()

    def serve_segment(self, reply, name="v/0", **options):
        self.fake.routes[ROOT + ("seg/60" if name[0] == "v" else "seg/84")] = reply
        return self.fetch(name, **options)

    def test_segments_are_relayed_with_a_type_chosen_here(self):
        for name, body, kind in (("v/0", TS, "video/mp2t"), ("a/0", AAC, "audio/aac")):
            status, headers, got = self.fetch(name, headers=[("Origin", "null")])
            self.assertEqual((status, got), (200, body))
            self.assertEqual(headers, {"Content-Type": kind, "Content-Length": str(len(body)),
                                       "Cache-Control": "no-store", "X-Content-Type-Options": "nosniff"})
        sent = self.fake.requests[0][1]
        self.assertEqual((sent["x-api-key"], sent["accept-encoding"], sent.get("range")), (KEY, "identity", None))
        self.assertEqual(self.asked(), [ROOT + "seg/60", ROOT + "seg/84"])

    def test_h13_type_mapping(self):
        box = b"\0\0\0\x18ftypiso5" + b"m" * 50
        good = (("v/0", "video/mp2t", TS, "video/mp2t"), ("v/0", "video/mp4", box, "video/mp4"),
                ("v/0", "video/iso.segment", box, "video/mp4"), ("v/0", "application/octet-stream", box, "video/mp4"),
                ("a/0", "audio/mp4", box, "audio/mp4"), ("a/0", "video/mp4", box, "audio/mp4"),
                ("a/0", "audio/aac", AAC, "audio/aac"), ("a/0", "video/mp2t", TS, "audio/mp2t"),
                ("a/0", "application/octet-stream", TS, "audio/mp2t"),
                ("a/0", "application/octet-stream", b"\xff\xf1" + b"a" * 20, "audio/aac"),
                ("a/0", "application/octet-stream", box, "audio/mp4"))
        for name, upstream, body, expected in good:
            status, headers, got = self.serve_segment(segment(body, upstream), name)
            self.assertEqual((status, headers.get("Content-Type"), got), (200, expected, body), (name, upstream))
        bad = (("v/0", "text/html", TS), ("v/0", "audio/aac", AAC), ("v/0", "audio/mp4", box),
               ("v/0", MPEGURL, TS), ("v/0", "application/octet-stream", AAC),
               ("v/0", "application/octet-stream", b"<html>nothing"), ("a/0", "application/octet-stream", b""),
               ("a/0", "application/json", AAC))
        for name, upstream, body in bad:
            self.assertEqual(self.serve_segment(segment(body, upstream), name)[0], 502, (name, upstream, body[:8]))

    def test_h13_h16_unusable_answers_are_502(self):
        encoded = {"Content-Type": "video/mp2t", "Content-Encoding": "gzip"}
        moved = {"Content-Type": "video/mp2t", "Location": ROOT + "elsewhere"}
        for reply in (segment(TS, status=404), segment(TS, headers=encoded), segment(TS, status=302, headers=moved),
                      segment(TS, claim=16 * 1024 * 1024 + 1)):
            self.assertEqual(self.serve_segment(reply)[0], 502)
        self.assertNotIn(ROOT + "elsewhere", self.asked())

    def test_no_answer_in_time_is_502(self):
        self.server.segments.setup_timeout = 0.2
        self.assertEqual(self.serve_segment(segment(TS, delay=0.6))[0], 502)

    def test_without_a_key_nothing_is_asked(self):
        self.server.environ.clear()
        self.assertEqual(self.fetch("v/0")[0], 502)
        self.assertEqual(self.asked(), [])

    def test_an_answer_without_a_length_is_passed_on_without_one_and_capped(self):
        status, headers, body = self.serve_segment(segment(TS, length=False))
        self.assertEqual((status, body, "Content-Length" in headers), (200, TS, False))
        with mock.patch.object(media, "SEGMENT_CAP", 100):
            self.assertEqual(self.serve_segment(segment(TS, length=False))[2], TS[:100])
            self.assertEqual(self.serve_segment(segment(TS))[0], 502)

    def test_h14_one_range_is_forwarded(self):
        partial = segment(TS[:100], status=206, headers={"Content-Type": "application/octet-stream",
                                                         "Content-Range": "bytes 0-99/404"})
        status, headers, body = self.serve_segment(partial, headers=[("Range", "bytes=0-99")])
        self.assertEqual((status, body, headers["Content-Range"]), (206, TS[:100], "bytes 0-99/404"))
        self.assertEqual(self.fake.requests[-1][1]["range"], "bytes=0-99")
        self.assertEqual(self.serve_segment(segment(TS), headers=[("Range", "bytes=0-")])[::2], (200, TS))

    def test_a_later_part_of_an_untyped_segment_cannot_be_identified(self):
        headers = {"Content-Type": "application/octet-stream", "Content-Range": "bytes 100-199/404"}
        reply = segment(TS[100:200], status=206, headers=headers)
        self.assertEqual(self.serve_segment(reply, headers=[("Range", "bytes=100-199")])[0], 502)
        headers["Content-Type"] = "video/mp2t"
        self.assertEqual(self.serve_segment(reply, headers=[("Range", "bytes=100-199")])[0], 206)

    def test_h14_other_ranges_are_416_without_an_upstream_call(self):
        for ranges in (["bytes=0-1,3-4"], ["bytes=-5"], ["bytes=5-4"], ["items=0-1"], ["bytes=0-1", "bytes=2-3"]):
            status = self.fetch("v/0", headers=[("Range", value) for value in ranges])[0]
            self.assertEqual(status, 416, ranges)
        self.assertEqual(self.asked(), [])

    def test_an_init_segment_is_relayed(self):
        box = b"\0\0\0\x18ftypiso5" + b"m" * 50
        self.fake.routes["/api/v1/trailer/movie/5"] = hls_trailer()
        self.fake.routes[ROOT + "seg/48"] = manifest(
            fixture("video").replace(b"#EXTINF", b'#EXT-X-MAP:URI="init"\n#EXTINF', 1))
        self.fake.routes[ROOT + "seg/init"] = segment(box)
        self.live = self.sources("movie:5")["hls"]["url"].split("/")[-2]
        self.assertIn(b'URI="v/i"', self.fetch("v.m3u8")[2])
        self.assertEqual(self.fetch("v/i")[::2], (200, box))

    def test_h12_a_new_title_stops_a_segment_within_one_chunk(self):
        chunk = 64 * 1024
        first = (TS * 200)[:chunk]
        held = Held(self)

        def more(out):
            held()
            out.write(b"x" * (2 * chunk))

        self.fake.routes[ROOT + "seg/60"] = segment(first, claim=3 * chunk, more=more)
        client = socket.create_connection(("127.0.0.1", self.port), timeout=5)
        self.addCleanup(client.close)
        client.sendall(("GET /tv/v1/hls/%s/v/0 HTTP/1.1\r\nHost: 127.0.0.1:%d\r\n\r\n"
                        % (self.live, self.port)).encode())
        data = b""
        while len(data.partition(b"\r\n\r\n")[2]) < chunk:
            data += client.recv(65536)
        self.fake.routes["/api/v1/trailer/movie/5"] = hls_trailer()
        self.sources("movie:5")
        held.released.set()
        data += b"".join(iter(lambda: client.recv(65536), b""))
        self.assertEqual(data.partition(b"\r\n\r\n")[2], first)

    def test_h15_four_segments_at_once_and_mp4_counts_its_own(self):
        held = Held(self)
        self.fake.routes[ROOT + "seg/60"] = segment(TS, before=held)
        running = [self.in_background("v/0") for _ in range(4)]
        self.wait_for(lambda: len(self.asked()) == 4)
        self.assertEqual(self.fetch("a/0")[0], 429)
        self.server.relay.resolve = lambda host: []  # an MP4 request gets a slot and then fails
        self.assertEqual(self.request("/tv/v1/media/" + self.live)[0], 502)
        held.released.set()
        for thread, answers in running:
            thread.join(5)
            self.assertEqual(answers[0][0], 200)
        self.assertEqual(self.fetch("a/0")[0], 200)

    def test_a_client_that_leaves_frees_its_slot(self):
        held = Held(self)
        self.fake.routes[ROOT + "seg/60"] = segment(TS, before=held)
        client = socket.create_connection(("127.0.0.1", self.port), timeout=5)
        client.sendall(("GET /tv/v1/hls/%s/v/0 HTTP/1.1\r\nHost: 127.0.0.1:%d\r\n\r\n"
                        % (self.live, self.port)).encode())
        self.assertTrue(held.reached.wait(5))
        client.close()
        self.wait_for(lambda: self.server.segments.slots._value == 4)

    def test_h17_the_allowance_is_shared_with_mp4(self):
        allowance = self.server.tokens.entry.allowance
        allowance.left = len(TS) + 10
        self.assertEqual(self.fetch("v/0")[0], 200)
        self.assertEqual(allowance.left, 10)
        self.assertEqual(self.fetch("v/0")[0], 429)
        allowance.left = 0
        del self.fake.requests[:]
        self.assertEqual(self.fetch("v/0")[0], 429)
        self.assertEqual(self.request("/tv/v1/media/" + self.live)[0], 429)
        self.assertEqual(self.asked(), [])


class ManifestLimitTest(RelayCase):
    def test_video_and_audio_playlists_are_read_at_the_same_time(self):
        video, audio = Held(self), Held(self)
        self.fake.routes[ROOT + "seg/48"] = manifest(fixture("video"), before=video)
        self.fake.routes[ROOT + "seg/43"] = manifest(fixture("audio"), before=audio)
        running = [self.in_background("v.m3u8")]
        self.assertTrue(video.reached.wait(5))
        running.append(self.in_background("a.m3u8"))
        self.assertTrue(audio.reached.wait(2), "audio waited for video")
        video.released.set()
        audio.released.set()
        for thread, answers in running:
            thread.join(5)
            self.assertEqual(answers[0][0], 200)

    def test_one_track_is_read_once_however_many_ask_at_the_same_time(self):
        for name, path, body in (("v.m3u8", "seg/48", "video"), ("a.m3u8", "seg/43", "audio")):
            del self.fake.requests[:]
            held = Held(self)
            self.fake.routes[ROOT + path] = manifest(fixture(body), before=held)
            running = [self.in_background(name)]
            self.assertTrue(held.reached.wait(5))
            running.append(self.in_background(name))
            self.wait_for(lambda: self.server.segments.manifests._value == 0)
            time.sleep(0.1)  # time for the second request to reach upstream, if it wrongly would
            self.assertEqual(self.asked(), [ROOT + path])
            held.released.set()
            for thread, answers in running:
                thread.join(5)
                self.assertEqual(answers[0][0], 200)
            self.assertEqual(self.asked(), [ROOT + path])

    def test_h15_two_playlist_requests_at_once(self):
        video, audio = Held(self), Held(self)
        self.fake.routes[ROOT + "seg/48"] = manifest(fixture("video"), before=video)
        self.fake.routes[ROOT + "seg/43"] = manifest(fixture("audio"), before=audio)
        running = [self.in_background("v.m3u8"), self.in_background("a.m3u8")]
        self.assertTrue(video.reached.wait(5))
        self.assertTrue(audio.reached.wait(5))
        self.assertEqual(self.fetch("v.m3u8")[0], 429)
        self.assertEqual(self.fetch("m.m3u8")[0], 200)
        video.released.set()
        audio.released.set()
        for thread, answers in running:
            thread.join(5)
            self.assertEqual(answers[0][0], 200)


class LogTest(HlsCase):
    def test_h18_a_whole_flow_logs_no_path_token_or_url(self):
        output = io.StringIO()
        with self.assertLogs("holyarrs-tv-proxy", "DEBUG") as logs, contextlib.redirect_stderr(output):
            token = self.token()
            for name in ("m.m3u8", "v.m3u8", "a.m3u8", "v/0", "a/0", "v/1", "v/99", "nonsense"):
                self.get(name, token=token)
            self.fake.routes[ROOT + "seg/60"] = {"status": 500}
            self.get("v/0", token=token)
            self.fake.routes["/api/v1/trailer/movie/5"] = hls_trailer()
            self.fake.routes[MASTER] = manifest(b"#EXTM3U\n")
            self.sources("movie:5")
        text = "\n".join(logs.output) + output.getvalue()
        self.assertIn("hls: master 200 1280x720 avc audio", text)
        self.assertIn("hls seg: 200", text)
        self.assertIsNone(re.search(
            r"(?i)hak_|/tv/v1/(media|hls)/|https?://|googlevideo|videoplayback|api/v1/trailer/stream|seg/|"
            r"[A-Za-z0-9_-]{32}", text), text)


if __name__ == "__main__":
    unittest.main()
