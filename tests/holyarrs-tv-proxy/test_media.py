"""GET /tv/v1/media/{token}: relay a resolved trailer through injected DNS and fake sockets."""
import contextlib
import io
import json
import socket
import ssl
import threading
import unittest
from unittest import mock

from support import KEY, MOVIE_TRAILER, NOW, VIDEO, FakeUpstream, ProxyCase, rfc3339, trailer
import media  # importable once support has extended the path
import proxy

HOST = "rr3---sn-ab5l6n7s.googlevideo.com"
PUBLIC = "142.250.1.1"
MIB = 1024 * 1024
BLOCK = b"v" * MIB
CHUNK = 64 * 1024
SHOW = "/tv/v1/preview/show:1399"


def head(status=200, headers=(("Content-Type", "video/mp4"),), length=None):
    lines = ["HTTP/1.1 %d X" % status] + ["%s: %s" % pair for pair in headers]
    if length is not None:
        lines.append("Content-Length: %d" % length)
    return ("\r\n".join(lines) + "\r\n\r\n").encode("latin-1")


class Stall:
    """A read that blocks until the test releases it or the proxy shuts the socket down."""

    def __init__(self):
        self.reached, self.released = threading.Event(), threading.Event()


class FakeSocket:
    """An upstream connection that plays back parts: bytes, a Stall or an exception to raise."""

    def __init__(self, *parts):
        self.parts = iter(parts)
        self.sent, self.timeouts = b"", []
        self.down, self.closed = threading.Event(), threading.Event()
        self.stall = None

    def sendall(self, data):
        self.sent += bytes(data)

    def settimeout(self, value):
        self.timeouts.append(value)

    def shutdown(self, how):
        self.down.set()
        if self.stall:
            self.stall.released.set()

    def close(self):
        pass  # as with a real socket, the connection lives until its reader closes too

    def makefile(self, mode):
        fake = self

        class Reader(io.RawIOBase):
            pending = memoryview(b"")

            def readable(self):
                return True

            def readinto(self, buffer):
                while not self.pending:
                    if fake.down.is_set():
                        return 0
                    part = next(fake.parts, None)
                    if part is None:
                        return 0
                    if isinstance(part, BaseException):
                        raise part
                    if isinstance(part, Stall):
                        fake.stall = part
                        part.reached.set()
                        if not fake.down.is_set() and not part.released.wait(5):
                            raise AssertionError("stall was never released")
                        continue
                    self.pending = memoryview(part)
                count = min(len(buffer), len(self.pending))
                buffer[:count] = self.pending[:count]
                self.pending = self.pending[count:]
                return count

            def close(self):
                fake.closed.set()
                super().close()

        return io.BufferedReader(Reader())


def video(body=b"MP4DATA", status=200, extra=(), length=True):
    headers = (("Content-Type", "video/mp4"),) + tuple(extra)
    return FakeSocket(head(status, headers, len(body) if length else None), body)


class Net:
    """Injected DNS and connection hooks."""

    def __init__(self):
        self.addresses = {}
        self.sockets, self.resolved, self.connected = [], [], []

    def resolve(self, host):
        self.resolved.append(host)
        return self.addresses.get(host, [PUBLIC])

    def connect(self, address, host, timeout):
        self.connected.append((address, host, timeout))
        return self.sockets.pop(0)


class MediaCase(ProxyCase):
    def setUp(self):
        self.fake = FakeUpstream(self)
        self.fake.routes[MOVIE_TRAILER] = trailer()
        self.net = Net()
        self.age = 0
        self.server = self.start(self.fake.url, now=lambda: NOW + self.age, clock=lambda: 500.0 + self.age,
                                 resolve=self.net.resolve, connect=self.net.connect)

    def token(self, path="/tv/v1/preview/movie:603"):
        status, _, body = self.request(path)
        self.assertEqual(status, 200, body)
        return json.loads(body)["preview"]["url"].rpartition("/")[2]

    def media(self, token=None, headers=()):
        """(status, headers, body), read until the proxy closes: its slot is free again by then."""
        client = self.open(token, headers)
        with contextlib.closing(client):
            data = b"".join(iter(lambda: client.recv(65536), b""))
        top, _, body = data.partition(b"\r\n\r\n")
        lines = top.decode("latin-1").split("\r\n")
        return int(lines[0].split()[1]), dict(line.split(": ", 1) for line in lines[1:]), body

    def open(self, token=None, headers=()):
        client = socket.create_connection(("127.0.0.1", self.port), timeout=5)
        lines = ["GET /tv/v1/media/%s HTTP/1.1" % (token or self.token()), "Host: 127.0.0.1:%d" % self.port]
        lines += ["%s: %s" % pair for pair in headers]
        client.sendall(("\r\n".join(lines) + "\r\n\r\n").encode("latin-1"))
        return client


class WatchTest(unittest.TestCase):
    def test_a_thread_that_cannot_start_leaves_no_socket_open(self):
        pair = socket.socketpair()
        for end in pair:
            self.addCleanup(end.close)
        with mock.patch.object(media.socket, "socketpair", return_value=pair), \
                mock.patch.object(media.threading.Thread, "start", side_effect=RuntimeError("no thread")):
            with self.assertRaises(RuntimeError):
                media.Watch(None, 5).__enter__()
        self.assertEqual([end.fileno() for end in pair], [-1, -1])


class RelayTest(MediaCase):
    """R5P6"""

    def test_full_response_with_exact_headers_and_no_cors(self):
        upstream = video(extra=[("Accept-Ranges", "bytes"), ("Set-Cookie", "a=b"), ("Cache-Control", "public"),
                                ("Access-Control-Allow-Origin", "*")])
        self.net.sockets.append(upstream)
        status, headers, body = self.media(headers=[("Origin", "null")])
        self.assertEqual((status, body), (200, b"MP4DATA"))
        self.assertEqual(headers, {"Content-Type": "video/mp4", "Content-Length": "7", "Accept-Ranges": "bytes",
                                   "Cache-Control": "no-store", "X-Content-Type-Options": "nosniff"})
        self.assertTrue(upstream.closed.wait(5))

    def test_connects_to_the_resolved_address_for_the_original_host(self):
        upstream = video()
        self.net.sockets.append(upstream)
        self.media()
        self.assertEqual(self.net.resolved, [HOST])
        [(address, host, timeout)] = self.net.connected
        self.assertEqual((address, host), (PUBLIC, HOST))
        self.assertTrue(0 < timeout <= 5)
        request = upstream.sent.decode("latin-1").split("\r\n")
        self.assertEqual(request[0], "GET " + VIDEO.partition(".com")[2] + " HTTP/1.1")
        self.assertEqual(sorted(request[1:-2]), ["Accept-Encoding: identity", "Host: " + HOST,
                                                 "User-Agent: holyarrs-tv-proxy/1"])

    def test_streams_in_64_kib_chunks_and_idles_for_20_seconds(self):
        body = bytes(range(256)) * 1024
        upstream = video(body)
        self.net.sockets.append(upstream)
        self.assertEqual(self.media()[2], body)
        self.assertEqual(upstream.timeouts[-1], 20)


class RangeTest(MediaCase):
    """R5P7"""

    def test_a_valid_range_is_forwarded_verbatim(self):
        token = self.token()
        for value in ("bytes=100-", "bytes=100-199", "bytes=7-7", "bytes=007-010",
                      "bytes=999999999999-999999999999"):
            upstream = video(status=206, extra=[("Content-Range", "bytes 100-106/200")])
            self.net.sockets.append(upstream)
            status, headers, body = self.media(token, [("Range", value)])
            self.assertEqual((status, headers["Content-Range"], body), (206, "bytes 100-106/200", b"MP4DATA"))
            self.assertIn(b"\r\nRange: " + value.encode() + b"\r\n", upstream.sent, value)

    def test_every_other_range_is_416_with_zero_upstream_calls(self):
        token = self.token()
        values = ("bytes=-500", "bytes=0-1,3-4", "bytes=0-1, 3-4", "bytes=1-0", "bytes=200-100", "bytes= 0-",
                  "bytes =0-", "bytes=0 -", "bytes=0- 1", "bytes=0- ", "bytes=0-\t", "bytes=1000000000000-",
                  "bytes=0-1000000000000", "bytes=", "bytes=-", "Bytes=0-", "items=0-", "0-", "bytes=+1-",
                  "bytes=0x1-", "bytes=1_0-", "bytes=\xb2-", "garbage", "", "bytes=0-\r\n 1")
        requests = [[("Range", value)] for value in values]
        requests.append([("Range", "bytes=0-"), ("Range", "bytes=0-")])
        for headers in requests:
            status, answer, body = self.media(token, headers)
            self.assertEqual(status, 416, headers)
            self.assertEqual(json.loads(body)["error"]["code"], "bad_range", headers)
            self.assertEqual((answer["Cache-Control"], answer["X-Content-Type-Options"]), ("no-store", "nosniff"))
        self.assertEqual((self.net.resolved, self.net.connected), ([], []))


def redirect(location, status=302):
    return FakeSocket(head(status, [("Location", location)] if location is not None else [], 0))


class UpstreamCase(MediaCase):
    def failed(self, token=None, headers=()):
        """The request ends in the one 502 answer."""
        with self.assertLogs("holyarrs-tv-proxy"):
            status, answer, body = self.media(token, headers)
        self.assertEqual((status, json.loads(body)["error"]["code"]), (502, "bad_gateway"))
        self.assertEqual(answer["Cache-Control"], "no-store")
        self.assertNotIn("Location", answer)


class RedirectTest(UpstreamCase):
    """R5P8"""

    def test_three_hops_are_followed_each_revalidated_with_the_range(self):
        hops = [redirect("https://b.googlevideo.com/two?x=1", 301), redirect("/three", 303),
                redirect("https://c.googlevideo.com:443/four", 307)]
        last = video(status=206)
        self.net.sockets += hops + [last]
        self.net.addresses = {"b.googlevideo.com": ["142.250.1.2"], "c.googlevideo.com": ["142.250.1.3"]}
        self.assertEqual(self.media(headers=[("Range", "bytes=0-")])[0], 206)
        self.assertEqual(self.net.resolved, [HOST, "b.googlevideo.com", "b.googlevideo.com", "c.googlevideo.com"])
        self.assertEqual([call[:2] for call in self.net.connected],
                         [(PUBLIC, HOST), ("142.250.1.2", "b.googlevideo.com"),
                          ("142.250.1.2", "b.googlevideo.com"), ("142.250.1.3", "c.googlevideo.com")])
        for upstream, target, host in zip(hops[1:] + [last], ("/two?x=1", "/three", "/four"),
                                          ("b.googlevideo.com", "b.googlevideo.com", "c.googlevideo.com")):
            self.assertTrue(upstream.sent.startswith(b"GET " + target.encode() + b" HTTP/1.1\r\n"))
            self.assertIn(b"\r\nHost: " + host.encode() + b"\r\n", upstream.sent)
            self.assertIn(b"\r\nRange: bytes=0-\r\n", upstream.sent)
        self.assertTrue(all(upstream.closed.is_set() for upstream in hops + [last]))

    def test_308_is_followed(self):
        self.net.sockets += [redirect("/next", 308), video()]
        self.assertEqual(self.media()[0], 200)

    def test_a_fourth_hop_is_refused(self):
        self.net.sockets += [redirect("/n%d" % number) for number in range(4)] + [video()]
        self.failed()
        self.assertEqual(len(self.net.connected), 4)

    def test_other_destinations_are_refused_before_dns(self):
        token = self.token()
        for location in ("http://b.googlevideo.com/v", "https://evil.test/v", "https://googlevideo.com.evil/v",
                         "https://evilgooglevideo.com/v", "https://u@b.googlevideo.com/v",
                         "https://b.googlevideo.com:8443/v", "https://142.250.1.1/v", "//evil.test/v",
                         "https://evil.test\\.googlevideo.com/v", "https://b.googlevideo.com/a b",
                         "/a b", "", None):
            del self.net.resolved[:], self.net.connected[:]
            self.net.sockets[:] = [redirect(location)]
            self.failed(token)
            self.assertEqual((self.net.resolved, len(self.net.connected)), ([HOST], 1), location)


class AddressTest(UpstreamCase):
    """R5P8: only a global address is ever connected to."""

    PRIVATE = ("10.0.0.1", "172.16.0.1", "192.168.50.154", "127.0.0.1", "169.254.169.254", "100.64.0.1",
               "100.127.255.254", "0.0.0.0", "224.0.0.1", "224.0.1.1", "239.1.1.1", "240.0.0.1",
               "255.255.255.255", "192.0.2.1", "198.18.0.1", "::", "::1", "fc00::1", "fd12::1", "fe80::1",
               "fe80::1%en0", "fec0::1", "ff02::1", "ff0e::1", "100::1", "2001:db8::1", "::ffff:10.0.0.1",
               "::ffff:142.250.1.1", "64:ff9b::a00:1", "2002:a00:1::1", "2001::1", "not-an-address", "")

    def test_non_global_addresses_are_never_connected(self):
        token = self.token()
        for address in self.PRIVATE:
            for answer in ([address], [PUBLIC, address]):  # one bad address spoils the whole answer
                self.net.addresses[HOST] = answer
                self.failed(token)
        self.assertEqual(self.net.connected, [])

    def test_a_redirect_to_a_private_address_is_refused(self):
        self.net.sockets.append(redirect("https://b.googlevideo.com/v"))
        self.net.addresses["b.googlevideo.com"] = ["192.168.50.1"]
        self.failed()
        self.assertEqual(len(self.net.connected), 1)

    def test_dns_is_checked_again_on_every_hop(self):
        self.net.sockets.append(redirect("/again"))
        answers = iter([[PUBLIC], ["127.0.0.1"]])
        self.server.relay.resolve = lambda host: next(answers)
        self.failed()
        self.assertEqual(len(self.net.connected), 1)

    def test_no_answer_or_a_failed_lookup_is_refused(self):
        token = self.token()
        self.net.addresses[HOST] = []
        self.failed(token)

        def broken(host):
            raise socket.gaierror("SENTINELDNS")

        self.server.relay.resolve = broken
        self.failed(token)

    def test_the_ip_parameter_picks_the_family(self):
        both = [PUBLIC, "2607:f8b0::1"]
        for query, expected in (("ip=2600%3A1700%3A%3A9&x=1", "2607:f8b0::1"), ("x=1&ip=203.0.113.9", PUBLIC),
                                ("x=1", PUBLIC), ("ip=junk", PUBLIC)):
            self.age += 1200  # a fresh token for the next URL
            self.fake.routes[MOVIE_TRAILER] = trailer(url="https://%s/v?%s" % (HOST, query),
                                                    expires_at=rfc3339(NOW + self.age + 3600))
            self.net.addresses[HOST] = both
            self.net.sockets.append(video())
            self.assertEqual(self.media()[0], 200)
            self.assertEqual(self.net.connected[-1][0], expected, query)

    def test_a_redirect_without_ip_keeps_the_family_and_one_with_ip_replaces_it(self):
        both = [PUBLIC, "2607:f8b0::1"]
        self.fake.routes[MOVIE_TRAILER] = trailer(url="https://%s/v?ip=2600::9" % HOST)
        self.net.addresses = {HOST: both}
        self.net.sockets += [redirect("/b"), redirect("/c?ip=203.0.113.9"), video()]
        self.assertEqual(self.media()[0], 200)
        self.assertEqual([call[0] for call in self.net.connected], ["2607:f8b0::1", "2607:f8b0::1", PUBLIC])

    def test_no_address_of_the_wanted_family_is_refused(self):
        self.fake.routes[MOVIE_TRAILER] = trailer(url="https://%s/v?ip=2600::9" % HOST)
        self.failed()
        self.assertEqual(self.net.connected, [])


def sized(mib, length=True, extra=b""):
    """An upstream sending mib MiB and then extra."""
    size = mib * MIB + len(extra)
    return FakeSocket(head(length=size if length else None), *[BLOCK] * mib, extra)


class ResponseTest(UpstreamCase):
    """R5P9: what upstream may answer."""

    def refused(self, token, *replies):
        for reply in replies:
            upstream = FakeSocket(reply, b"SENTINELBODY")
            self.net.sockets.append(upstream)
            self.failed(token)
            self.assertTrue(upstream.closed.wait(5), reply)

    def test_only_200_and_206(self):
        self.refused(self.token(), *[head(status, length=12) for status in (201, 204, 304, 403, 404, 416, 429, 500, 503)])

    def test_the_status_is_logged_for_the_live_probe(self):
        self.net.sockets.append(FakeSocket(head(403, length=0)))
        with self.assertLogs("holyarrs-tv-proxy") as logs:
            self.media()
        self.assertEqual(logs.output, ["WARNING:holyarrs-tv-proxy:upstream media: status 403"])
        self.net.sockets.append(video(status=206))
        with self.assertLogs("holyarrs-tv-proxy") as logs:
            self.media()
        self.assertEqual(logs.output, ["INFO:holyarrs-tv-proxy:media: 206"])

    def test_only_video_types(self):
        token = self.token()
        types = ([], ["video"], ["text/html"], ["application/octet-stream"], ["audio/mp4"],
                 ["video/mp4", "text/html"])
        self.refused(token, *[head(headers=[("Content-Type", t) for t in each], length=12) for each in types])
        self.net.sockets.append(FakeSocket(head(headers=[("Content-Type", "Video/WebM; x=1")], length=2), b"ok"))
        self.assertEqual(self.media(token)[1]["Content-Type"], "video/mp4")

    def test_only_identity_encoding(self):
        token = self.token()
        base = ("Content-Type", "video/mp4")
        for codings in (["gzip"], ["br"], ["identity, gzip"], ["identity", "gzip"]):
            self.refused(token, head(headers=[base] + [("Content-Encoding", c) for c in codings], length=12))
        self.refused(token, head(headers=[base, ("Transfer-Encoding", "gzip")]))
        self.net.sockets.append(video(extra=[("Content-Encoding", "Identity")]))
        status, headers, _ = self.media(token)
        self.assertEqual(status, 200)
        self.assertNotIn("Content-Encoding", headers)

    def test_unusable_lengths_and_range_headers(self):
        base = ("Content-Type", "video/mp4")
        bad = [[("Content-Length", v)] for v in ("-1", "abc", "1_0", "+1", "", str(64 * MIB + 1), "9" * 30)]
        bad += [[("Content-Length", "12"), ("Content-Length", "13")],
                [("Content-Length", "12"), ("Transfer-Encoding", "chunked")]]
        for name in ("Content-Range", "Accept-Ranges"):
            bad += [[(name, "a\r\n b")], [(name, "a"), (name, "b")], [(name, "x" * 101)], [(name, "\xe9")]]
        self.refused(self.token(), *[head(headers=[base] + each) for each in bad])

    def test_chunked_is_decoded(self):
        self.net.sockets.append(FakeSocket(head(headers=[("Content-Type", "video/mp4"),
                                                         ("Transfer-Encoding", "chunked")]),
                                           b"3\r\nMP4\r\n4\r\nDATA\r\n0\r\n\r\n"))
        status, headers, body = self.media()
        self.assertEqual((status, body), (200, b"MP4DATA"))
        self.assertNotIn("Content-Length", headers)

    def test_a_short_or_broken_body_ends_the_response_without_a_second_answer(self):
        token = self.token()
        for parts in ((head(length=100), b"short"),
                      (head(length=100), b"short", ConnectionResetError("SENTINELRESET")),
                      (head(headers=[("Content-Type", "video/mp4"), ("Transfer-Encoding", "chunked")]), b"zz\r\n")):
            self.net.sockets.append(FakeSocket(*parts))
            status, _, body = self.media(token)
            self.assertEqual(status, 200)
            self.assertNotIn(b"HTTP/", body)
            self.assertNotIn(b"error", body)

    def test_an_unexpected_error_after_the_headers_only_closes_the_connection(self):
        # One whole chunk reaches the TV; the read after it fails.
        upstream = FakeSocket(head(length=2 * CHUNK), BLOCK[:CHUNK], RuntimeError("SENTINELBOOM"))
        self.net.sockets.append(upstream)
        token = self.token()
        with self.assertLogs("holyarrs-tv-proxy") as logs:
            status, _, body = self.media(token)
        self.assertEqual((status, body), (200, BLOCK[:CHUNK]))
        self.assertIn("ERROR:holyarrs-tv-proxy:internal error: RuntimeError", logs.output)
        self.assertNotIn("SENTINEL", "".join(logs.output))
        self.assertTrue(upstream.closed.wait(5))


class CapTest(MediaCase):
    """R5P9: byte limits."""

    def test_exactly_64_mib_is_served(self):
        self.net.sockets.append(sized(64))
        self.assertEqual(len(self.media()[2]), 64 * MIB)

    def test_a_body_without_a_length_is_cut_at_64_mib(self):
        upstream = sized(64, length=False, extra=b"over")
        self.net.sockets.append(upstream)
        self.assertEqual(len(self.media()[2]), 64 * MIB)
        self.assertTrue(upstream.closed.wait(5))

    def test_256_mib_per_token_then_429_without_upstream(self):
        token = self.token()
        for _ in range(4):
            self.net.sockets.append(sized(64))
            self.assertEqual(len(self.media(token)[2]), 64 * MIB)
        calls = len(self.net.resolved)
        status, headers, body = self.media(token)
        self.assertEqual((status, json.loads(body)["error"]["code"]), (429, "rate_limited"))
        self.assertEqual((headers["Cache-Control"], len(self.net.resolved)), ("no-store", calls))
        self.assertEqual(self.token(), token)  # asking again does not refill it
        self.assertEqual(self.media(token)[0], 429)
        self.fake.routes["/api/v1/trailer/show/1399"] = trailer()
        self.net.sockets.append(video())
        self.assertEqual(self.media(self.token(SHOW))[0], 200)  # a new token has its own allowance

    def test_what_is_left_of_the_allowance_limits_the_next_response(self):
        token = self.token()
        for size in (64, 64, 64, 63):
            self.net.sockets.append(sized(size))
            self.media(token)
        self.net.sockets.append(sized(2))
        self.assertEqual(self.media(token)[0], 429)  # announced as longer than what is left
        self.net.sockets.append(sized(2, length=False))
        self.assertEqual(len(self.media(token)[2]), MIB)  # unannounced: cut
        self.assertEqual(self.media(token)[0], 429)

    def test_only_bytes_received_are_counted(self):
        token = self.token()
        for _ in range(8):
            self.net.sockets.append(FakeSocket(head(length=64 * MIB), b"cut short"))
            self.assertEqual(self.media(token)[2], b"cut short")


class StreamCase(MediaCase):
    def start_stream(self, token):
        """(client, upstream, stall): one chunk has been delivered and upstream is now quiet."""
        stall = Stall()
        upstream = FakeSocket(head(length=2 * CHUNK), b"a" * CHUNK, stall, b"b" * CHUNK)
        self.net.sockets.append(upstream)
        client = self.open(token)
        self.addCleanup(client.close)
        self.addCleanup(stall.released.set)
        self.assertTrue(stall.reached.wait(5))
        data = b""
        while len(data.partition(b"\r\n\r\n")[2]) < CHUNK:
            part = client.recv(65536)
            self.assertTrue(part)
            data += part
        return client, upstream, stall

    def rest(self, client):
        return b"".join(iter(lambda: client.recv(65536), b""))


class ConcurrencyTest(StreamCase):
    """R5P9"""

    def test_a_third_response_is_429_until_a_slot_frees(self):
        token = self.token()
        first, _, stall = self.start_stream(token)
        self.start_stream(token)
        calls = len(self.net.resolved)
        status, _, body = self.media(token)
        self.assertEqual((status, json.loads(body)["error"]["code"]), (429, "rate_limited"))
        self.assertEqual(len(self.net.resolved), calls)
        stall.released.set()
        self.assertEqual(self.rest(first), b"b" * CHUNK)
        self.net.sockets.append(video())
        self.assertEqual(self.media(token)[0], 200)

    def test_failures_free_their_slot(self):
        token = self.token()
        for _ in range(3):
            self.net.sockets.append(FakeSocket(head(500)))
            with self.assertLogs("holyarrs-tv-proxy"):
                self.assertEqual(self.media(token)[0], 502)


class ExpiryTest(StreamCase):
    """R5P9"""

    def test_an_expired_token_is_404_without_upstream(self):
        token = self.token()
        self.age = 1200
        self.assertEqual(self.media(token)[0], 404)
        self.assertEqual(self.net.resolved, [])

    def stops(self, end):
        token = self.token()
        client, upstream, stall = self.start_stream(token)
        end()
        stall.released.set()
        self.assertEqual(self.rest(client), b"")
        self.assertTrue(upstream.closed.wait(5))

    def test_expiry_stops_a_stream_before_the_next_chunk(self):
        self.stops(lambda: setattr(self, "age", 1200))

    def test_revocation_stops_a_stream_before_the_next_chunk(self):
        self.fake.routes["/api/v1/trailer/show/1399"] = trailer()
        self.stops(lambda: self.token(SHOW))

    def test_a_token_revoked_while_connecting_is_404(self):
        token = self.token()
        upstream = video()
        self.net.sockets.append(upstream)

        def resolve(host):
            self.age = 1200
            return [PUBLIC]

        self.server.relay.resolve = resolve
        status, _, body = self.media(token)
        self.assertEqual((status, json.loads(body)["error"]["code"]), (404, "not_found"))
        self.assertTrue(upstream.closed.wait(5))


class DisconnectTest(StreamCase):
    """R5P10: every wait ends as soon as the TV hangs up."""

    def slot_is_free(self):
        """Within a second, while one other stream still holds the other slot."""
        self.assertTrue(self.server.relay.slots.acquire(timeout=1))
        self.server.relay.slots.release()

    def setUp(self):
        super().setUp()
        self.held = self.token()
        self.start_stream(self.held)

    def test_while_upstream_is_quiet_mid_body(self):
        client, upstream, _ = self.start_stream(self.held)
        client.close()
        self.assertTrue(upstream.down.wait(1))
        self.assertTrue(upstream.closed.wait(1))
        self.slot_is_free()

    def test_while_awaiting_the_first_byte(self):
        stall = Stall()
        upstream = FakeSocket(stall, head(length=0))
        self.net.sockets.append(upstream)
        client = self.open(self.held)
        self.assertTrue(stall.reached.wait(5))
        with self.assertLogs("holyarrs-tv-proxy", "INFO") as logs:
            client.close()
            self.assertTrue(upstream.closed.wait(1))
            self.slot_is_free()
        self.assertTrue(upstream.down.is_set())
        self.assertNotIn("WARNING", "".join(logs.output))

    def blocked(self, hook):
        """Hang up while hook is stuck: the slot frees at once, without waiting for the hook."""
        reached, release = threading.Event(), threading.Event()
        self.addCleanup(release.set)
        real = getattr(self.server.relay, hook)

        def stuck(*args):
            reached.set()
            release.wait(5)
            return real(*args)

        setattr(self.server.relay, hook, stuck)
        client = self.open(self.held)
        self.assertTrue(reached.wait(5))
        client.close()
        self.slot_is_free()
        self.assertFalse(release.is_set())
        return release

    def test_during_dns(self):
        calls = len(self.net.connected)
        self.blocked("resolve").set()
        self.assertEqual(len(self.net.connected), calls)

    def test_during_connect_and_the_late_socket_is_closed(self):
        upstream = video()
        upstream.close = upstream.closed.set
        self.net.sockets.append(upstream)
        self.blocked("connect").set()
        self.assertTrue(upstream.closed.wait(1))
        self.assertEqual(upstream.sent, b"")

    def test_while_the_body_is_flowing(self):
        upstream = sized(64)
        self.net.sockets.append(upstream)
        client = self.open(self.held)
        self.assertTrue(client.recv(1024))
        client.close()
        self.assertTrue(upstream.closed.wait(1))
        self.slot_is_free()

    def test_extra_bytes_from_the_tv_are_not_a_hang_up(self):
        client, _, stall = self.start_stream(self.held)
        client.sendall(b"extra")
        stall.released.set()
        self.assertEqual(self.rest(client), b"b" * CHUNK)


class TimeoutTest(StreamCase):
    """R5P10"""

    def test_idle_limits_are_20_seconds_both_ways(self):
        accepted = []
        setup = proxy.Handler.setup

        def watched(handler):
            setup(handler)
            accepted.append(handler.connection)

        token = self.token()
        with mock.patch.object(proxy.Handler, "setup", watched):
            _, upstream, _ = self.start_stream(token)
        self.assertEqual((accepted[-1].gettimeout(), upstream.timeouts[-1]), (20, 20))
        self.assertTrue(0 < upstream.timeouts[0] <= 5)

    def test_an_idle_upstream_is_closed_and_frees_its_slot(self):
        token = self.token()
        for _ in range(3):
            upstream = FakeSocket(head(length=2 * CHUNK), b"a" * CHUNK, TimeoutError("SENTINELIDLE"))
            self.net.sockets.append(upstream)
            self.assertEqual(self.media(token)[::2], (200, b"a" * CHUNK))
            self.assertTrue(upstream.closed.wait(1))

    def test_a_socket_timeout_before_the_first_byte_is_502(self):
        self.net.sockets.append(FakeSocket(TimeoutError("SENTINELSLOW")))
        with self.assertLogs("holyarrs-tv-proxy"):
            self.assertEqual(self.media()[0], 502)

    def test_the_default_setup_limit_is_5_seconds(self):
        self.assertEqual(self.server.relay.setup_timeout, 5)

    def late(self):
        with self.assertLogs("holyarrs-tv-proxy") as logs:
            self.assertEqual(self.media(self.slow)[0], 502)
        self.assertEqual(logs.output, ["WARNING:holyarrs-tv-proxy:upstream media: timeout"])

    def test_one_deadline_covers_dns_connect_and_the_first_byte(self):
        self.slow = self.token()
        self.server.relay.setup_timeout = 0.05
        release = threading.Event()
        self.addCleanup(release.set)
        resolve, connect = self.server.relay.resolve, self.server.relay.connect
        self.server.relay.resolve = lambda host: release.wait(5) and []
        self.late()
        self.server.relay.resolve = resolve
        self.server.relay.connect = lambda *args: release.wait(5) and video()
        self.late()
        self.server.relay.connect = connect
        upstream = FakeSocket(Stall())  # headers that never finish, whatever the socket timeout says
        self.net.sockets.append(upstream)
        self.late()
        self.assertTrue(upstream.down.is_set())

    def test_the_deadline_does_not_limit_a_started_stream(self):
        token = self.token()
        self.server.relay.setup_timeout = 0.2
        client, upstream, stall = self.start_stream(token)
        self.assertFalse(upstream.down.wait(0.3))
        stall.released.set()
        self.assertEqual(self.rest(client), b"b" * CHUNK)


class TokenTest(StreamCase):
    """R5P11"""

    def test_every_bad_token_gets_the_same_404_without_cors_or_upstream_calls(self):
        old = self.token()
        self.fake.routes["/api/v1/trailer/show/1399"] = trailer()
        live = self.token(SHOW)
        answers = []
        for rest in (old, "A" * 32, "short", "A" * 33, live[:-1], live + "A", "!" * 32, live + "/x",
                     live + "?", live + "?x", "%41" * 32, ""):
            for extra in ([], [("Range", "garbage")]):
                client = self.open(rest or "/", [("Origin", "null"), *extra])
                with contextlib.closing(client):
                    answers.append(self.rest(client))
        self.assertEqual(set(answers), {answers[0]})
        self.assertTrue(answers[0].startswith(b"HTTP/1.0 404 "))
        self.assertNotIn(b"Access-Control", answers[0])
        self.assertIn(b"Cache-Control: no-store", answers[0])
        self.assertEqual(self.net.resolved, [])

    def test_the_host_and_origin_guards_still_apply(self):
        token = self.token()
        for headers in ([("Origin", "http://evil.test")], [("Host", "evil.test")]):
            status, answer, _ = self.media(token, headers)
            self.assertEqual(status, 403, headers)
            self.assertNotIn("Access-Control-Allow-Origin", answer)
        self.assertEqual(self.net.resolved, [])

    def test_the_api_key_is_never_sent_to_the_video_host(self):
        upstream = video()
        self.net.sockets.append(upstream)
        self.media()
        self.assertNotIn(KEY.encode(), upstream.sent)
        self.assertNotIn(b"api-key", upstream.sent.lower())

    def test_no_log_or_error_output_holds_a_token_url_address_or_key(self):
        token = self.token()
        secret = "SENTINEL " + VIDEO + KEY + token
        errors = io.StringIO()
        with contextlib.redirect_stderr(errors), self.assertLogs("holyarrs-tv-proxy", "DEBUG") as logs:
            self.net.sockets += [redirect("https://b.googlevideo.com/SENTINELHOP"), video()]
            self.media(token)
            for upstream in (redirect("https://evil.test/SENTINELEVIL"), FakeSocket(OSError(secret)),
                             FakeSocket(secret.encode() + b"\r\n"), FakeSocket(head(403, [("X", "SENTINEL")], 0)),
                             FakeSocket(head(length=99), b"x", OSError(secret))):
                self.net.sockets.append(upstream)
                self.media(token)
            client, _, _ = self.start_stream(token)
            client.close()
            self.assertTrue(self.server.relay.slots.acquire(timeout=1))
            self.assertTrue(self.server.relay.slots.acquire(timeout=1))
            self.server.relay.slots.release(2)
            for error in (RuntimeError(secret), ssl.SSLCertVerificationError(secret)):
                def broken(*args, error=error):
                    raise error

                self.server.relay.connect = broken
                self.assertIn(self.media(token)[0], (500, 502))
        output = "\n".join(logs.output) + errors.getvalue()
        self.assertIn("upstream media", output)
        for hidden in (token, "googlevideo", "SENTINEL", "hak_", "evil", PUBLIC):
            self.assertNotIn(hidden, output)


class DefaultHookTest(unittest.TestCase):
    """The real DNS and TLS hooks, with the socket layer replaced."""

    def test_the_server_uses_them(self):
        server = proxy.make_server(("127.0.0.1", 0), "http://127.0.0.1:9")
        self.addCleanup(server.server_close)
        self.assertEqual((server.relay.resolve, server.relay.connect), (media.system_resolve, media.tls_connect))

    def test_every_address_of_both_families_is_returned(self):
        found = [(socket.AF_INET, 1, 6, "", (PUBLIC, 443)),
                 (socket.AF_INET6, 1, 6, "", ("2607:f8b0::1", 443, 0, 0))]
        with mock.patch("media.socket.getaddrinfo", return_value=found) as lookup:
            self.assertEqual(media.system_resolve(HOST), [PUBLIC, "2607:f8b0::1"])
        lookup.assert_called_once_with(HOST, 443, type=socket.SOCK_STREAM)

    def test_connects_to_the_address_and_verifies_the_host_name(self):
        for address, wanted in ((PUBLIC, socket.AF_INET), ("2607:f8b0::1", socket.AF_INET6)):
            raw, context = mock.Mock(), mock.Mock()
            factory = mock.Mock(return_value=raw)
            result = media.tls_connect(address, HOST, 3, new_socket=factory, context=context)
            factory.assert_called_once_with(wanted, socket.SOCK_STREAM)
            self.assertEqual(raw.mock_calls, [mock.call.settimeout(3), mock.call.connect((address, 443))])
            context.wrap_socket.assert_called_once_with(raw, server_hostname=HOST)
            self.assertIs(result, context.wrap_socket.return_value)

    def test_the_default_context_requires_a_verified_certificate(self):
        made = []

        def wrap(context, sock, **options):
            made.append((context.verify_mode, context.check_hostname, options))

        with mock.patch.object(ssl.SSLContext, "wrap_socket", wrap):
            media.tls_connect(PUBLIC, HOST, 3, new_socket=mock.Mock())
        self.assertEqual(made, [(ssl.CERT_REQUIRED, True, {"server_hostname": HOST})])

    def test_a_failed_connection_or_handshake_closes_the_socket(self):
        for broken in ("connect", "wrap"):
            raw, context = mock.Mock(), mock.Mock()
            (raw.connect if broken == "connect" else context.wrap_socket).side_effect = OSError()
            with self.assertRaises(OSError):
                media.tls_connect(PUBLIC, HOST, 3, new_socket=lambda *args: raw, context=context)
            raw.close.assert_called_once_with()


if __name__ == "__main__":
    unittest.main()
