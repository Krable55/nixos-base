"""GET /tv/v1/preview/{id}: resolve a saved trailer into a short-lived local media path."""
import contextlib
import io
import json
import secrets
import threading
import unittest
from unittest import mock

from support import KEY, MOVIE_TRAILER, NOW, VIDEO, VIDEO_MP4, FakeUpstream, ProxyCase, rfc3339, trailer

PATH = "/tv/v1/preview/movie:603"
NULL = [("Origin", "null")]
NOT_FOUND = (404, {"schema_version": 1, "error": {
    "code": "not_found", "message": "No preview is available.", "retryable": False}})
UNAVAILABLE = (503, {"schema_version": 1, "error": {
    "code": "unavailable", "message": "The preview cannot be resolved.", "retryable": True}})


class PreviewCase(ProxyCase):
    def setUp(self):
        self.fake = FakeUpstream(self)
        self.fake.routes[MOVIE_TRAILER] = trailer()
        self.age = 0
        self.server = self.start(self.fake.url, now=lambda: NOW + self.age, clock=lambda: 500.0 + self.age,
                                 timeout=0.5, resolve=lambda host: [])  # media never reaches DNS here

    def resolve(self, path=PATH):
        status, _, body = self.request(path)
        self.assertEqual(status, 200, body)
        return json.loads(body)["preview"]


class ResolveTest(PreviewCase):
    def test_exact_answer_and_headers(self):
        status, headers, body = self.request(PATH, headers=NULL)
        answer = json.loads(body)
        token = answer["preview"]["url"].rpartition("/")[2]
        self.assertRegex(token, r"\A[A-Za-z0-9_-]{32}\Z")
        self.assertEqual((status, answer), (200, {"schema_version": 1, "preview": {
            "url": "/tv/v1/media/" + token, "expires_in": 1200, "audio": True}}))
        self.assertEqual(headers, {
            "Content-Type": "application/json; charset=utf-8", "Content-Length": str(len(body)),
            "X-Content-Type-Options": "nosniff", "Cache-Control": "no-store",
            "Access-Control-Allow-Origin": "null", "Vary": "Origin"})

    def test_upstream_sees_the_key_and_the_trailer_path(self):
        self.resolve()
        [(path, headers)] = self.fake.requests
        self.assertEqual((path, headers["x-api-key"]), (MOVIE_TRAILER, KEY))

    def test_show(self):
        self.fake.routes["/api/v1/trailer/show/1399"] = trailer()
        self.resolve("/tv/v1/preview/show:1399")


class PathTest(PreviewCase):
    def test_one_literal_or_percent_encoded_colon(self):
        for separator in (":", "%3A", "%3a"):
            self.resolve("/tv/v1/preview/movie%s603" % separator)
        self.assertEqual({path for path, _ in self.fake.requests}, {MOVIE_TRAILER})

    def test_longest_id(self):
        self.fake.routes["/api/v1/trailer/movie/9999999999"] = trailer()
        self.resolve("/tv/v1/preview/movie:9999999999")

    def test_other_targets_never_reach_upstream(self):
        for rest in ("movie:0", "tv:1", "movie:01", "movie:12345678901", "movie:", "movie", "movie603",
                     "movie::603", "movie%3A%3A603", "movie:%3A603", "movie%253A603", "movie%3B603",
                     "movie%3603", "movie;603", "movie/603", "%6Dovie:603", "movie:%36%303", "movie%3A603%0A",
                     "Movie:603", "movie:603/", "movie:603/x", "movie:603#x", "movie:603%3F", "/movie:603",
                     "artist:603", "movie:-1", ""):
            status, headers, body = self.request("/tv/v1/preview/" + rest, headers=NULL)
            self.assertEqual((status, json.loads(body)), NOT_FOUND, rest)
            self.assertEqual(headers["Access-Control-Allow-Origin"], "null", rest)
        self.assertEqual(self.fake.requests, [])

    def test_any_query_is_not_found(self):
        for path in (PATH + "?", PATH + "?x", PATH + "?a=1", "/tv/v1/preview/nope?", "/tv/v1/preview/?x"):
            status, headers, body = self.request(path, headers=NULL)
            self.assertEqual((status, json.loads(body)), NOT_FOUND, path)
            self.assertEqual((headers["Cache-Control"], headers["Access-Control-Allow-Origin"]),
                             ("no-store", "null"), path)
        self.assertEqual(self.fake.requests, [])

    def test_host_and_origin_are_checked_before_the_query(self):
        for request in ({"headers": [("Origin", "http://evil.test")]}, {"headers": NULL + NULL},
                        {"headers": NULL, "host": "evil.test"}):
            for path in (PATH + "?", PATH + "?x"):
                status, headers, body = self.request(path, **request)
                self.assertEqual((status, json.loads(body)), (403, {"schema_version": 1, "error": {
                    "code": "forbidden", "message": "The request is not allowed.", "retryable": False}}),
                    (path, request))
                self.assertNotIn("Access-Control-Allow-Origin", headers)
        self.assertEqual(self.fake.requests, [])

    def test_a_query_is_answered_before_the_body_refusals(self):
        for extra in ([], [("Content-Length", "1")], [("Transfer-Encoding", "chunked")]):
            for origin in ([], NULL):
                status, _, body = self.request(PATH + "?", headers=origin + extra)
                self.assertEqual((status, json.loads(body)), NOT_FOUND, origin + extra)
        self.assertEqual(self.fake.requests, [])

    def test_no_origin_is_served_without_cors(self):
        status, headers, _ = self.request(PATH)
        self.assertEqual(status, 200)
        self.assertNotIn("Access-Control-Allow-Origin", headers)
        self.assertNotIn("Vary", headers)

    def test_other_origins_and_hosts_never_reach_upstream(self):
        for request in ({"headers": [("Origin", "http://evil.test")]}, {"headers": NULL + NULL},
                        {"headers": NULL, "host": "evil.test"}):
            status, headers, _ = self.request(PATH, **request)
            self.assertEqual(status, 403, request)
            self.assertNotIn("Access-Control-Allow-Origin", headers)
        self.assertEqual(self.fake.requests, [])


class OutcomeCase(PreviewCase):
    def outcome(self, expected, reply):
        self.fake.routes[MOVIE_TRAILER] = reply
        with self.assertLogs("holyarrs-tv-proxy"):
            status, headers, body = self.request(PATH, headers=NULL)
        self.assertEqual((status, json.loads(body)), expected, reply)
        self.assertEqual((headers["Cache-Control"], headers["X-Content-Type-Options"],
                          headers["Access-Control-Allow-Origin"], headers["Vary"]),
                         ("no-store", "nosniff", "null", "Origin"))


class SelectionTest(OutcomeCase):
    def stored(self, reply):
        self.fake.routes[MOVIE_TRAILER] = reply
        status, _, body = self.request(PATH)
        self.assertEqual(status, 200, body)
        for secret in (b"googlevideo", b"SENTINEL", b"proxy_url", b'"key"', b"hak_"):
            self.assertNotIn(secret, body)
        answer = json.loads(body)["preview"]
        return self.server.tokens.get(answer["url"].rpartition("/")[2]).url, answer["audio"]

    def test_mp4_uses_url_and_audio(self):
        self.assertEqual(self.stored(trailer(mp4_url=VIDEO_MP4, mp4_audio=True, audio=False)), (VIDEO, False))

    def test_hls_uses_mp4_url_and_mp4_audio(self):
        hls = {"type": "hls", "url": "https://manifest.googlevideo.com/x.m3u8", "mp4_url": VIDEO_MP4}
        self.assertEqual(self.stored(trailer(**hls, mp4_audio=True, audio=False)), (VIDEO_MP4, True))

    def test_hls_without_mp4_audio_is_silent(self):
        self.assertEqual(self.stored(trailer(type="hls", mp4_url=VIDEO_MP4, audio=True)), (VIDEO_MP4, False))

    def test_explicit_default_port_and_host_case(self):
        for url in ("https://a.googlevideo.com:443/v", "https://A.GoogleVideo.com/v"):
            self.assertEqual(self.stored(trailer(url=url))[0], url)
            self.age += 1200  # let the token die, or the next answer reuses it

    def test_no_mp4_is_not_found(self):
        for reply in (trailer(type="hls"), trailer(type="hls", mp4_url=""), trailer(url=None), trailer(url="")):
            self.outcome(NOT_FOUND, reply)

    def test_foreign_urls_are_not_found(self):
        for url in ("http://a.googlevideo.com/v", "https://googlevideo.com/v", "https://evilgooglevideo.com/v",
                    "https://googlevideo.com.evil/v", "https://a.googlevideo.com.evil/v",
                    "https://user@a.googlevideo.com/v", "https://u:p@a.googlevideo.com/v", "https://@a.googlevideo.com/v",
                    "https://a.googlevideo.com:80/v", "https://a.googlevideo.com:8443/v",
                    "https://a.googlevideo.com:/v", "https://192.168.50.1/v", "https://142.250.1.1/v",
                    "https://[::1]/v", "https://[::1].googlevideo.com/v", "https://.googlevideo.com/v",
                    "https://a..googlevideo.com/v", "https://a.googlevideo.com./v",
                    "https://evil.test\\.googlevideo.com/v", "https://evil.test%2f.googlevideo.com/v",
                    "https://evil.test/.googlevideo.com", "https://evil.test?.googlevideo.com",
                    "https://evil.test#.googlevideo.com", "https://a.googlevideo.com/v\r\nX: y",
                    " https://a.googlevideo.com/v", "https://a.googlevideo.com/v v", "https://\u00e9.googlevideo.com/v",
                    "https:a.googlevideo.com/v", "//a.googlevideo.com/v", 7, ["https://a.googlevideo.com/v"]):
            self.outcome(NOT_FOUND, trailer(url=url))


class ExpiryTest(OutcomeCase):
    def expires_in(self, expires_at):
        self.fake.routes[MOVIE_TRAILER] = trailer(expires_at=expires_at)
        return self.resolve()["expires_in"]

    def test_ten_minutes_before_upstream_expiry(self):
        self.assertEqual(self.expires_in(rfc3339(NOW + 900)), 300)

    def test_shortest_accepted(self):
        self.assertEqual(self.expires_in(rfc3339(NOW + 660)), 60)

    def test_offsets_and_nanoseconds(self):
        local = rfc3339(NOW + 900 + 3600)[:-1] + ".123456789+01:00"
        self.assertEqual(self.expires_in(local), 300)

    def test_too_soon_is_not_found(self):
        for seconds in (659, 600, 0, -3600):
            self.outcome(NOT_FOUND, trailer(expires_at=rfc3339(NOW + seconds)))


class FailureTest(OutcomeCase):
    def test_not_found_statuses(self):
        for status in (403, 404, 409):
            self.outcome(NOT_FOUND, {"status": status, "body": b"SENTINELBODY"})

    def test_other_statuses_and_redirects_are_unavailable(self):
        for status in (201, 204, 206, 301, 302, 307, 308, 400, 401, 429, 500, 502, 503):
            self.outcome(UNAVAILABLE, {"status": status, "headers": {"Location": self.fake.url + "/evil"}})
        self.assertNotIn("/evil", [path for path, _ in self.fake.requests])

    def test_timeout(self):
        self.outcome(UNAVAILABLE, dict(trailer(), delay=0.8))

    def test_body_cap(self):
        body = json.dumps(trailer()["json"]).encode()
        self.fake.routes[MOVIE_TRAILER] = {"body": body.ljust(64 * 1024)}
        self.resolve()
        for length in (True, False):
            self.outcome(UNAVAILABLE, {"body": body.ljust(64 * 1024 + 1), "length": length})
        self.outcome(UNAVAILABLE, {"body": body, "claim": len(body) + 5})

    def test_unusable_bodies(self):
        for body in (b"", b"{", b"[]", b"null", b'"x"', b"\xff", b"[" * 60000):
            self.outcome(UNAVAILABLE, {"body": body})

    def test_unusable_fields(self):
        for changes in ({"type": None}, {"type": "webm"}, {"type": ["mp4"]}, {"audio": "yes"}, {"audio": 1},
                        {"type": "hls", "mp4_url": VIDEO_MP4, "mp4_audio": "yes"}, {"expires_at": None},
                        {"expires_at": 5}, {"expires_at": "soon"}, {"expires_at": "2027-13-01T00:00:00Z"},
                        {"expires_at": "2027-01-01T00:00:00"}, {"expires_at": "2027-01-01"}):
            self.outcome(UNAVAILABLE, trailer(**changes))

    def test_connection_refused_and_missing_key(self):
        for options in ({"upstream": "http://127.0.0.1:1"}, {"upstream": self.fake.url, "key": None}):
            self.start(**options)
            with self.assertLogs("holyarrs-tv-proxy"):
                status, _, body = self.request(PATH)
            self.assertEqual((status, json.loads(body)), UNAVAILABLE, options)
        self.assertEqual(self.fake.requests, [])


SHOW = "/tv/v1/preview/show:1399"
SHOW_TRAILER = "/api/v1/trailer/show/1399"


class RegistryTest(PreviewCase):
    def setUp(self):
        super().setUp()
        self.fake.routes[SHOW_TRAILER] = trailer(url=VIDEO_MP4)

    def token(self, path=PATH):
        return self.resolve(path)["url"].rpartition("/")[2]

    def held(self, token):
        return self.server.tokens.get(token) is not None

    def test_same_title_reuses_its_token_url_expiry_and_audio(self):
        first = self.resolve()
        self.age = 100
        self.fake.routes[MOVIE_TRAILER] = trailer(url=VIDEO_MP4, audio=False)
        again = self.resolve("/tv/v1/preview/movie%3A603")
        self.assertEqual(again, dict(first, expires_in=1100))
        self.assertEqual(self.server.tokens.get(first["url"].rpartition("/")[2]).url, VIDEO)

    def test_a_token_is_reused_only_while_thirty_seconds_remain(self):
        first = self.token()
        self.age = 1170
        self.fake.routes[MOVIE_TRAILER] = trailer(expires_at=rfc3339(NOW + 7200))
        self.assertEqual(self.resolve()["expires_in"], 30)
        self.age = 1171
        answer = self.resolve()
        self.assertEqual(answer["expires_in"], 1200)
        self.assertNotEqual(answer["url"].rpartition("/")[2], first)
        self.assertFalse(self.held(first))

    def test_expired_tokens_are_gone(self):
        token = self.token()
        self.age = 1199.9
        self.assertTrue(self.held(token))
        self.age = 1200
        self.assertFalse(self.held(token))

    def test_tokens_are_compared_in_constant_time(self):
        token = self.token()
        with mock.patch("media.secrets.compare_digest", wraps=secrets.compare_digest) as compare:
            self.assertTrue(self.held(token))
            self.assertFalse(self.held("A" * 32))
            self.assertFalse(self.held("\u00e9" * 32))  # a str compare_digest would raise here
        self.assertEqual(compare.call_count, 3)

    def test_a_new_title_revokes_older_tokens(self):
        movie = self.token()
        show = self.token(SHOW)
        self.assertEqual((self.held(movie), self.held(show)), (False, True))
        again = self.token()
        self.assertNotIn(again, (movie, show))
        self.assertEqual((self.held(show), self.held(again)), (False, True))

    def test_never_more_than_four_tokens(self):
        issued = []
        for number in range(1, 9):
            self.fake.routes["/api/v1/trailer/movie/%d" % number] = trailer()
            issued.append(self.token("/tv/v1/preview/movie:%d" % number))
        self.assertEqual(len(set(issued)), 8)
        self.assertLessEqual(sum(map(self.held, issued)), 4)
        self.assertTrue(self.held(issued[-1]))

    def test_a_failed_resolve_revokes_nothing(self):
        movie = self.token()
        for reply in ({"status": 404}, {"status": 500}, trailer(url="https://evil.test/v")):
            self.fake.routes[SHOW_TRAILER] = reply
            with self.assertLogs("holyarrs-tv-proxy"):
                self.request(SHOW)
        self.assertTrue(self.held(movie))

    def test_a_slow_older_request_cannot_revoke_a_newer_token(self):
        arrived, release = threading.Event(), threading.Event()

        def hold():
            arrived.set()
            release.wait(5)

        self.server = self.start(self.fake.url, now=lambda: NOW, timeout=5)
        self.fake.routes[MOVIE_TRAILER] = dict(trailer(), before=hold)
        old = []
        worker = threading.Thread(target=lambda: old.append(self.request(PATH)))
        with self.assertLogs("holyarrs-tv-proxy"):
            worker.start()
            self.assertTrue(arrived.wait(5))
            newer = self.token(SHOW)
            release.set()
            worker.join(5)
        self.assertEqual((old[0][0], json.loads(old[0][2])), UNAVAILABLE)
        self.assertTrue(self.held(newer))


class MediaAndLogTest(PreviewCase):
    def test_every_bad_media_path_gets_the_same_404_without_cors_or_upstream_calls(self):
        token = self.resolve()["url"].rpartition("/")[2]
        del self.fake.requests[:]
        answers = []
        for rest in ("A" * 32, "short", "A" * 33, "!" * 32, token + "/x", ""):
            status, headers, body = self.request("/tv/v1/media/" + rest, headers=NULL)
            self.assertNotIn("Access-Control-Allow-Origin", headers, rest)
            answers.append((status, body))
        self.assertEqual(set(answers), {(404, answers[0][1])})
        self.assertEqual(json.loads(answers[0][1])["error"]["code"], "not_found")
        self.assertEqual(self.fake.requests, [])

    def test_no_log_holds_a_token_url_or_key(self):
        errors = io.StringIO()
        with contextlib.redirect_stderr(errors), self.assertLogs("holyarrs-tv-proxy", "DEBUG") as logs:
            token = self.resolve()["url"].rpartition("/")[2]
            self.request("/tv/v1/media/" + token)
            self.request(PATH + "?t=" + token)
            for reply in (trailer(url="https://evil.test/SENTINELEVIL"), trailer(expires_at="SENTINELDATE"),
                          {"status": 500, "body": b"SENTINELBODY"}, {"body": VIDEO.encode()}):
                self.fake.routes["/api/v1/trailer/show/1399"] = reply
                self.request("/tv/v1/preview/show:1399")
            self.fake.routes["/api/v1/trailer/show/1399"] = trailer()
            with mock.patch("media.secrets.token_urlsafe", side_effect=RuntimeError(VIDEO + KEY + token)):
                self.assertEqual(self.request("/tv/v1/preview/show:1399")[0], 500)
        output = "\n".join(logs.output) + errors.getvalue()
        self.assertIn("upstream preview", output)
        for secret in (token, "googlevideo", "SENTINEL", "hak_", "evil"):
            self.assertNotIn(secret, output)


if __name__ == "__main__":
    unittest.main()
