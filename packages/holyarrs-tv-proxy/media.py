"""Trailer previews: resolve a saved HolyArrs trailer into a short-lived local token, and relay it
as MP4 from googlevideo.com or as HLS from HolyArrs."""
import http.client
import ipaddress
import itertools
import json
import logging
import math
import queue
import re
import secrets
import select as polling
import socket
import ssl
import threading
import time
from collections import namedtuple
from datetime import datetime, timedelta, timezone
from urllib.parse import parse_qs, urljoin, urlsplit

import hls

# The separator may arrive as encodeURIComponent writes it. Nothing else is decoded.
PREVIEW_PATH = re.compile(r"/tv/v1/preview/(movie|show)(?::|%3[Aa])([1-9][0-9]{0,9})")
MEDIA_PATH = re.compile(r"/tv/v1/media/([A-Za-z0-9_-]{32})")
PREVIEW2_PATH = re.compile(r"/tv/v2/preview/(movie|show)(?::|%3[Aa])([1-9][0-9]{0,9})")
# The only upstream manifest that is ever followed; its group is HolyArrs' stream token.
PROXY_URL = re.compile(r"/api/v1/trailer/stream/([A-Za-z0-9_-]{1,128})/manifest\.m3u8")
RANGE = re.compile(r"bytes=([0-9]{1,12})-([0-9]{1,12})?")
CHUNK = 64 * 1024
RESPONSE_CAP = 64 * 1024 * 1024
TOKEN_CAP = 256 * 1024 * 1024
STREAMS = 2  # media responses at once
HLS_PATH = re.compile(r"/tv/v1/hls/([A-Za-z0-9_-]{32})/(m\.m3u8|v\.m3u8|a\.m3u8|[va]/(?:i|0|[1-9][0-9]{0,3}))")
PLAYLIST_TYPE = "application/vnd.apple.mpegurl"
SEGMENTS = 4  # HLS segment responses at once
MANIFESTS = 2  # HLS media playlist requests at once
SEGMENT_CAP = 16 * 1024 * 1024
# (track, upstream type) -> the type sent. The upstream's own string is never sent.
SEGMENT_TYPES = {("v", "video/mp2t"): "video/mp2t", ("v", "video/mp4"): "video/mp4",
                 ("v", "video/iso.segment"): "video/mp4", ("a", "video/mp2t"): "audio/mp2t",
                 ("a", "video/mp4"): "audio/mp4", ("a", "audio/mp4"): "audio/mp4",
                 ("a", "video/iso.segment"): "audio/mp4", ("a", "audio/aac"): "audio/aac"}
UNTYPED = "application/octet-stream"  # what HolyArrs sends: the first bytes decide
PASSED = ("Content-Range", "Accept-Ranges")
SETUP_TIMEOUT = 5.0  # to the first byte of the answer
IDLE_TIMEOUT = 20.0  # between reads, and for each write to the TV
REDIRECTS = (301, 302, 303, 307, 308)
MOST_REDIRECTS = 3
SHARED = ipaddress.ip_network("100.64.0.0/10")  # carrier-grade NAT
LOG = logging.getLogger("holyarrs-tv-proxy")
BODY_CAP = 64 * 1024
LIFETIME = 20 * 60
MARGIN = 10 * 60  # a token dies this long before the upstream URL does
SHORTEST = 11 * 60  # refuse an upstream URL that expires sooner than this
REUSABLE = 30  # the contract's smallest expires_in
USER_AGENT = "holyarrs-tv-proxy/1"

# The whole authority: no userinfo, no other port, no IP literal, no trailing dot.
VIDEO_HOST = re.compile(r"(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+googlevideo\.com(?::443)?")
# RFC 3339 as Go writes it. Fractions of a second are dropped, which only shortens a token.
STAMP = re.compile(r"(\d{4})-(\d\d)-(\d\d)T(\d\d):(\d\d):(\d\d)(?:\.\d{1,12})?"
                   r"(?:Z|([+-])([01]\d|2[0-3]):([0-5]\d))", re.ASCII)

# url is None for a title with HLS only; hls is None until a v2 resolve finds a usable master.
Entry = namedtuple("Entry", "token title url audio deadline ticket allowance hls")


class Hls:
    """One title's chosen renditions: upstream paths and the playlists read so far."""

    def __init__(self, token, choice, video, audio):
        self.token, self.choice = token, choice
        self.paths = {"v": video} if audio is None else {"v": video, "a": audio}
        self.playlists = {}  # track -> hls.Playlist
        # One per track: video and audio are read side by side, each only once.
        self.locks = {track: threading.Lock() for track in self.paths}


def offer_hls(path, body):
    """The Hls for the master playlist read from path (a PROXY_URL), or None."""
    token = PROXY_URL.fullmatch(path)[1]
    choice = hls.select(body)
    if choice is None:
        LOG.warning("hls: no usable variant")
        return None
    try:
        video, audio = (None if uri is None else hls.resolve(path, uri, token)
                        for uri in (choice.video, choice.audio_uri))
    except hls.Refused as error:
        LOG.warning("hls: master refused: %s", error.args[0])
        return None
    LOG.info("hls: master 200 %dx%d avc %s", choice.width, choice.height, "audio" if choice.audio else "silent")
    return Hls(token, choice, video, audio)


class Allowance:
    """The bytes one token may still receive from upstream, shared by its responses."""

    def __init__(self):
        self.lock = threading.Lock()
        self.left = TOKEN_CAP

    def take(self, wanted):
        with self.lock:
            granted = min(wanted, self.left)
            self.left -= granted
            return granted

    def refund(self, unused):
        with self.lock:
            self.left += unused


class PreviewError(Exception):
    """status: 404 (no preview) or 503 (cannot resolve). Carries nothing from upstream."""

    def __init__(self, status):
        super().__init__(status)
        self.status = status


def video_url(value):
    """True for an https URL on a googlevideo.com subdomain."""
    if not isinstance(value, str) or not all("!" <= c <= "~" for c in value) or "\\" in value:
        return False
    try:
        parts = urlsplit(value)
    except ValueError:
        return False
    return parts.scheme == "https" and VIDEO_HOST.fullmatch(parts.netloc.lower()) is not None


class Refused(Exception):
    """The upstream may not be used. Its one argument is a fixed reason, safe to log."""


def public(address):
    """True only for an ordinary global unicast address."""
    if (not address.is_global or address.is_private or address.is_loopback or address.is_link_local
            or address.is_multicast or address.is_reserved or address.is_unspecified):
        return False
    if address.version == 4:
        return address not in SHARED
    # Forms that carry an IPv4 address inside, and the retired site-local range.
    return not (address.ipv4_mapped or address.sixtofour or address.teredo or address.is_site_local)


def family(url):
    """4 or 6 as the URL's ip= value says (googlevideo binds a URL to that address), else None."""
    try:
        return ipaddress.ip_address(parse_qs(urlsplit(url).query)["ip"][0]).version
    except (KeyError, ValueError):
        return None


def select(answers, version):
    """The address to connect to. Every answer must be public, whichever one is used."""
    try:
        addresses = [ipaddress.ip_address(answer) for answer in answers]
    except ValueError:
        raise Refused("address") from None
    if not all(map(public, addresses)):
        raise Refused("address")
    for address in addresses:
        if version in (None, address.version):
            return str(address)
    raise Refused("no address")


def hang_up(sock):
    """Wake whatever is blocked on sock."""
    try:
        sock.shutdown(socket.SHUT_RDWR)
    except OSError:
        pass


def system_resolve(host):
    """Every A and AAAA address of host."""
    return [found[4][0] for found in socket.getaddrinfo(host, 443, type=socket.SOCK_STREAM)]


def tls_connect(address, host, timeout, *, new_socket=socket.socket, context=None):
    """TLS to address:443, with the certificate verified for host. No proxy is ever consulted."""
    context = context or ssl.create_default_context()
    sock = new_socket(socket.AF_INET6 if ":" in address else socket.AF_INET, socket.SOCK_STREAM)
    try:
        sock.settimeout(timeout)
        sock.connect((address, 443))
        return context.wrap_socket(sock, server_hostname=host)
    except BaseException:
        sock.close()
        raise


class Watch:
    """Ends a relay's waits when the TV hangs up, or when no answer has started in time.

    reason is None, "disconnected" or "timeout". A thread watches the TV's socket throughout.
    """

    def __init__(self, client, timeout):
        self.client, self.deadline = client, time.monotonic() + timeout
        self.lock = threading.Lock()
        self.reason, self.abort = None, lambda: None

    def __enter__(self):
        self.woken, self.waker = socket.socketpair()
        try:
            self.thread = threading.Thread(target=self.run, daemon=True)
            self.thread.start()
        except BaseException:  # __exit__ will not run
            self.woken.close()
            self.waker.close()
            raise
        return self

    def __exit__(self, *error):
        self.waker.send(b"q")
        self.thread.join()
        self.woken.close()
        self.waker.close()

    def run(self):
        while True:
            deadline = self.deadline
            wait = None if deadline is None else max(0.0, deadline - time.monotonic())
            ready = polling.select([self.client, self.woken], [], [], wait)[0]
            if self.woken in ready:
                if self.woken.recv(1) == b"q":
                    return
            elif ready:
                try:
                    sent = self.client.recv(4096)  # the request is complete: discard anything more
                except OSError:
                    sent = b""
                if not sent:
                    hang_up(self.client)  # also ends a blocked write
                    return self.cancel("disconnected")
            elif self.cancel("timeout"):
                return

    def cancel(self, reason):
        with self.lock:
            if reason == "timeout" and self.deadline is None:
                return False  # the answer started just in time
            self.reason = reason
            abort = self.abort
        abort()
        return True

    def started(self):
        """The answer has arrived: only a hang-up can end the relay now."""
        with self.lock:
            self.raise_if_cancelled()
            self.deadline = None
        self.waker.send(b"w")

    def remaining(self):
        return max(0.001, self.deadline - time.monotonic())

    def raise_if_cancelled(self):
        if self.reason:
            raise Refused(self.reason)

    def guard(self, abort):
        """abort() is how to end the wait that comes next."""
        with self.lock:
            self.raise_if_cancelled()
            self.abort = abort

    def call(self, function, discard=lambda value: None):
        """function(), abandoned on cancellation; discard() receives a result that comes too late."""
        done = queue.SimpleQueue()

        def work():
            try:
                value, error = function(), None
            except Exception as raised:  # re-raised by the waiting thread
                value, error = None, raised
            with self.lock:
                if not self.reason:
                    return done.put((value, error))
            if error is None:
                discard(value)

        self.guard(lambda: done.put(None))
        threading.Thread(target=work, daemon=True).start()
        outcome = done.get()
        if outcome is None:
            raise Refused(self.reason)
        if outcome[1] is not None:
            raise outcome[1]
        return outcome[0]


def check(response, typed=lambda headers: headers.get_content_maintype() == "video", cap=RESPONSE_CAP):
    """Refuse a final answer that is not plain, bounded and of an accepted type."""
    headers = response.headers
    if response.status not in (200, 206):
        raise Refused("status %d" % response.status)
    types = headers.get_all("Content-Type", [])
    if len(types) != 1 or "/" not in types[0] or not typed(headers):
        raise Refused("type")
    if any(coding.strip().lower() != "identity" for coding in headers.get_all("Content-Encoding", [])):
        raise Refused("encoding")
    codings = [coding.strip().lower() for coding in headers.get_all("Transfer-Encoding", [])]
    lengths = headers.get_all("Content-Length", [])
    if codings not in ([], ["chunked"]) or len(lengths) + len(codings) > 1:
        raise Refused("framing")
    if lengths and not (re.fullmatch(r"[0-9]{1,12}", lengths[0]) and int(lengths[0]) <= cap):
        raise Refused("length")
    for name in PASSED:
        values = headers.get_all(name, [])
        if len(values) > 1 or not all(re.fullmatch(r"[ -~]{1,100}", value) for value in values):
            raise Refused("header")


def segment_type(track, response, first):
    """The Content-Type to send for a segment that starts with first, or None."""
    upstream = response.headers.get_content_type()
    if upstream != UNTYPED:
        return SEGMENT_TYPES.get((track, upstream))
    if response.status == 206 and not response.headers.get("Content-Range", "").startswith("bytes 0-"):
        return None  # a later part says nothing about the whole
    kind = "video" if track == "v" else "audio"
    if first[:1] == b"G":  # the MPEG-TS sync byte
        return kind + "/mp2t"
    if first[4:8] in (b"ftyp", b"styp", b"moof"):
        return kind + "/mp4"
    # Packed audio: an ID3 tag, or an ADTS header.
    if track == "a" and (first[:3] == b"ID3" or (first[:1] == b"\xff" and first[1:2] and first[1] & 0xf6 == 0xf0)):
        return "audio/aac"
    return None


def narrow(value):
    """True if a TrailerStream declares both dimensions and they are narrower than landscape."""
    width, height = value.get("width"), value.get("height")
    declared = all(type(side) is int and side > 0 for side in (width, height))
    return declared and not hls.landscape(width, height)


def utc_seconds(value):
    """Epoch seconds of an RFC 3339 time that states its offset, or None. Never local time."""
    found = STAMP.fullmatch(value) if isinstance(value, str) else None
    if not found:
        return None
    sign, hours, minutes = found.group(7, 8, 9)
    offset = timedelta(hours=int(hours or 0), minutes=int(minutes or 0))
    try:
        zone = timezone(-offset if sign == "-" else offset)
        return datetime(*map(int, found.group(1, 2, 3, 4, 5, 6)), tzinfo=zone).timestamp()
    except (ValueError, OverflowError):  # no such date or time
        return None


def sources(body):
    """(MP4 URL or None, expiry in epoch seconds, MP4 has sound, HLS master path or None, narrow)."""
    try:
        value = json.loads(body.decode("utf-8"))
        kind = value["type"]
        expires = utc_seconds(value["expires_at"])
    except (ValueError, KeyError, TypeError, RecursionError):
        raise PreviewError(503) from None
    if expires is None or kind not in ("mp4", "hls"):
        raise PreviewError(503)
    url_field, audio_field = ("url", "audio") if kind == "mp4" else ("mp4_url", "mp4_audio")
    audio = value.get(audio_field, False)  # HolyArrs omits a false mp4_audio
    if type(audio) is not bool:
        raise PreviewError(503)
    url = value.get(url_field)
    master = value.get("proxy_url") if kind == "hls" else None
    if not (isinstance(master, str) and PROXY_URL.fullmatch(master)):
        master = None
    return url if video_url(url) else None, expires, audio, master, narrow(value)


def stream(body):
    """(MP4 URL, expiry in epoch seconds, has sound) from an upstream TrailerStream body."""
    url, expires, audio, _, _ = sources(body)  # v1 serves any shape
    if url is None:
        raise PreviewError(404)
    return url, expires, audio


class Tokens:
    """Media tokens, held in memory only.

    A new title revokes every older title's token and a title has one token at a time, so a single
    slot holds all that may be live (the contract allows up to four).
    """

    def __init__(self, now, clock):
        self.now, self.clock = now, clock  # wall time for upstream expiry, monotonic for lifetimes
        self.lock = threading.Lock()
        self.tickets = itertools.count()  # the order in which requests arrived
        self.entry = None

    def get(self, token):
        """The live Entry for token, or None."""
        with self.lock:
            entry = self.entry
            if (entry and secrets.compare_digest(entry.token.encode(), token.encode())
                    and self.clock() < entry.deadline):
                return entry
            return None

    def resolve(self, title, load):
        """The v1 contract's preview object for title; load() returns the upstream body."""
        ticket = next(self.tickets)
        entry, left = self.hold(ticket, title, *stream(load()))
        return {"url": "/tv/v1/media/" + entry.token, "expires_in": left, "audio": entry.audio}

    def offer(self, title, load, find):
        """The v2 preview object for title; find(master path) returns an Hls or None."""
        ticket = next(self.tickets)
        url, expires, audio, master, unwanted = sources(load())
        self.check(expires)
        if unwanted:  # neither source, not even one held from v1
            raise PreviewError(404)
        with self.lock:
            held = self.reusable(title, self.clock())
        found = find(master) if master and not (held and held.hls) else None
        if not (url or found or held):
            raise PreviewError(404)
        entry, left = self.hold(ticket, title, url, expires, audio, found)
        offered = []
        if entry.hls:
            choice = entry.hls.choice
            offered.append({"type": "hls", "url": "/tv/v1/hls/%s/m.m3u8" % entry.token, "audio": choice.audio,
                            "width": choice.width, "height": choice.height})
        if entry.url:
            offered.append({"type": "mp4", "url": "/tv/v1/media/" + entry.token, "audio": entry.audio})
        if not offered:
            raise PreviewError(404)
        return {"expires_in": left, "sources": offered}

    def check(self, expires):
        if expires < self.now() + SHORTEST:
            raise PreviewError(404)

    def reusable(self, title, now):
        """The held Entry if it can answer for title. The lock is held."""
        held = self.entry
        return held if held and held.title == title and held.deadline - now >= REUSABLE else None

    def hold(self, ticket, title, url, expires, audio, found=None):
        """(the live Entry for title, its seconds left), keeping a token that can still answer."""
        self.check(expires)
        with self.lock:
            now, wall = self.clock(), self.now()
            lifetime = math.floor(min(expires - MARGIN - wall, LIFETIME))
            entry = self.reusable(title, now)
            if entry:
                entry = entry._replace(ticket=max(ticket, entry.ticket), hls=entry.hls or found)
                if url and not entry.url:
                    entry = entry._replace(url=url, audio=audio, deadline=min(entry.deadline, now + lifetime))
            elif self.entry and ticket < self.entry.ticket:
                raise PreviewError(503)  # overtaken: the TV has moved on to a newer request
            else:
                entry = Entry(secrets.token_urlsafe(24), title, url, audio, now + lifetime, ticket,
                              Allowance(), found)
            self.entry = entry
        return entry, math.floor(entry.deadline - now)


class Relay:
    """Streams a token's video. resolve(host) lists addresses; connect(address, host, timeout)
    returns a socket whose TLS peer has been verified as host."""

    label = "media"

    def __init__(self, tokens, resolve, connect):
        self.tokens, self.resolve, self.connect = tokens, resolve, connect
        self.setup_timeout = SETUP_TIMEOUT
        self.slots = threading.BoundedSemaphore(STREAMS)

    def live(self, entry):
        return self.tokens.get(entry.token) is not None

    def serve(self, handler, entry, source=None):
        """Relay source, by default the entry's MP4."""
        ranges = handler.headers.get_all("Range", [])
        if ranges:
            match = RANGE.fullmatch(ranges[0]) if len(ranges) == 1 else None
            if not match or (match[2] and int(match[2]) < int(match[1])):
                return handler.reply_error(416)
        if not entry.allowance.left or not self.slots.acquire(blocking=False):
            return handler.reply_error(429)
        try:
            self.relay(handler, entry, source or entry.url, ranges)
        finally:
            self.slots.release()

    def relay(self, handler, entry, source, ranges):
        with Watch(handler.connection, self.setup_timeout) as watch:
            connection = None
            try:
                sock, connection, response = self.open(watch, source, ranges)
                with response:
                    self.check(response)
                    watch.started()
                    self.answer(handler, entry, watch, sock, response, source)
            except (Refused, OSError, http.client.HTTPException, ValueError) as error:
                reason = watch.reason or (error.args[0] if isinstance(error, Refused)
                                          else "timeout" if isinstance(error, TimeoutError)
                                          else type(error).__name__)
                if reason == "disconnected":
                    LOG.info("%s: client left", self.label)
                else:
                    LOG.warning("upstream %s: %s", self.label, reason)
                    handler.reply_error(502)
            finally:
                if connection:
                    connection.close()

    def check(self, response):
        check(response)

    def answer(self, handler, entry, watch, sock, response, source):
        if not self.live(entry):
            return handler.reply_error(404)
        if response.length and response.length > entry.allowance.left:
            return handler.reply_error(429)
        sock.settimeout(IDLE_TIMEOUT)
        handler.connection.settimeout(IDLE_TIMEOUT)
        left = RESPONSE_CAP if response.length is None else response.length
        self.send(handler, entry, watch, response, "video/mp4", response.length, left)

    def send(self, handler, entry, watch, response, content_type, length, left, first=b""):
        """The headers, first (already read and paid for), then up to left more bytes."""
        try:
            self.head(handler, response, content_type, length)
            handler.wfile.write(first)
            self.copy(handler, entry, watch, response, left)
        except (OSError, http.client.HTTPException, ValueError) as error:
            # The headers may be gone: closing short of Content-Length is the only signal left.
            LOG.info("%s stream ended: %s", self.label, watch.reason or type(error).__name__)

    def head(self, handler, response, content_type, length):
        LOG.info("%s: %d", self.label, response.status)
        handler.send_response_only(response.status)
        handler.send_header("Content-Type", content_type)
        if length is not None:
            handler.send_header("Content-Length", str(length))
        for name in PASSED:
            if name in response.headers:
                handler.send_header(name, response.headers[name])
        handler.send_header("Cache-Control", "no-store")
        handler.send_header("X-Content-Type-Options", "nosniff")
        handler.end_headers()

    def copy(self, handler, entry, watch, response, left):
        while left and self.live(entry):
            granted = entry.allowance.take(min(CHUNK, left))
            chunk = b""
            try:
                chunk = response.read(granted)
            finally:
                entry.allowance.refund(granted - len(chunk))
            # A read ended by a hang-up may hold anything. No chunk also means the allowance is spent.
            if not chunk or watch.reason or not self.live(entry):
                return
            handler.wfile.write(chunk)
            left -= len(chunk)

    def open(self, watch, url, ranges):
        """(socket, connection, response) of the final answer, following checked redirects."""
        version = None
        for hop in range(MOST_REDIRECTS + 1):
            if not video_url(url):
                raise Refused("destination")
            parts = urlsplit(url)
            host = parts.hostname
            version = family(url) or version
            address = select(watch.call(lambda: self.resolve(host)), version)
            sock = watch.call(lambda: self.connect(address, host, watch.remaining()),
                              discard=lambda late: late.close())
            connection = http.client.HTTPConnection(host)
            connection.sock = sock
            try:
                watch.guard(lambda: hang_up(sock))
                sock.settimeout(watch.remaining())
                target = (parts.path or "/") + ("?" + parts.query if parts.query else "")
                connection.putrequest("GET", target, skip_host=True, skip_accept_encoding=True)
                connection.putheader("Host", host)
                if ranges:
                    connection.putheader("Range", ranges[0])
                connection.putheader("Accept-Encoding", "identity")
                connection.putheader("User-Agent", USER_AGENT)
                connection.endheaders()
                response = connection.getresponse()
            except BaseException:
                connection.close()
                raise
            if response.status not in REDIRECTS:
                return sock, connection, response
            location = response.headers.get("Location", "")
            response.close()
            connection.close()
            # Checked as sent: joining could tidy away what video_url() must see.
            if not location or not all("!" <= c <= "~" for c in location) or "\\" in location:
                raise Refused("destination")
            url = urljoin(url, location)
        raise Refused("redirects")


class HlsRelay(Relay):
    """Serves a token's local HLS paths. Upstream paths come only from the server-side playlists, and
    only the configured HolyArrs origin is asked. key() returns the API key or None; load(path) returns
    a playlist's bytes or None."""

    label = "hls seg"

    def __init__(self, tokens, upstream, key, load):
        self.tokens, self.upstream, self.key, self.load = tokens, upstream, key, load
        self.setup_timeout = SETUP_TIMEOUT
        self.slots = threading.BoundedSemaphore(SEGMENTS)
        self.manifests = threading.BoundedSemaphore(MANIFESTS)

    def route(self, handler, entry, name):
        """name is HLS_PATH's second group."""
        found = entry.hls
        if found is None:
            return handler.reply_error(404)
        if name == "m.m3u8":
            return handler.reply(200, PLAYLIST_TYPE, hls.master(found.choice).encode())
        track = name[0]
        if track not in found.paths:
            return handler.reply_error(404)
        if name.endswith(".m3u8"):
            return self.playlist(handler, entry, track)
        playlist, index = found.playlists.get(track), name[2:]
        source = None
        if playlist and index == "i":
            source = playlist.init
        elif playlist and int(index) < len(playlist.segments):
            source = playlist.segments[int(index)]
        if source is None:
            return handler.reply_error(404)
        # The track travels with the path: it decides the type sent.
        self.serve(handler, entry, (track, source))

    def playlist(self, handler, entry, track):
        """Answer with a media playlist, reading it from upstream the first time."""
        found = entry.hls
        if not self.manifests.acquire(blocking=False):
            return handler.reply_error(429)
        try:
            with found.locks[track]:
                playlist = found.playlists.get(track)
                if playlist is None:
                    path = found.paths[track]
                    body = self.load(path)
                    if body is None:
                        return handler.reply_error(502)
                    try:
                        playlist = hls.media(body, path, found.token, track)
                    except hls.Refused as error:
                        LOG.warning("upstream hls playlist: %s", error.args[0])
                        return handler.reply_error(502)
                    found.playlists[track] = playlist
            if not self.live(entry):
                return handler.reply_error(404)
            handler.reply(200, PLAYLIST_TYPE, playlist.text.encode())
        finally:
            self.manifests.release()

    def check(self, response):
        check(response, lambda headers: headers.get_content_type() == UNTYPED
              or any(headers.get_content_type() == kind for _, kind in SEGMENT_TYPES), SEGMENT_CAP)

    def answer(self, handler, entry, watch, sock, response, source):
        if not self.live(entry):
            return handler.reply_error(404)
        if response.length and response.length > entry.allowance.left:
            return handler.reply_error(429)
        sock.settimeout(IDLE_TIMEOUT)
        handler.connection.settimeout(IDLE_TIMEOUT)
        length = response.length  # what is still to come: reading lowers it
        left = SEGMENT_CAP if length is None else length
        granted = entry.allowance.take(min(CHUNK, left))
        first = b""
        try:
            first = response.read(granted)
        finally:
            entry.allowance.refund(granted - len(first))
        watch.raise_if_cancelled()
        if not self.live(entry):
            return handler.reply_error(404)
        content_type = segment_type(source[0], response, first)
        if content_type is None:
            raise Refused("type")
        self.send(handler, entry, watch, response, content_type, length, left - len(first), first)

    def open(self, watch, source, ranges):
        """(socket, connection, response) from HolyArrs. A redirect is an answer, never followed."""
        key = self.key()
        if not key:
            raise Refused("no key")
        parts = urlsplit(self.upstream)
        kind = http.client.HTTPSConnection if parts.scheme == "https" else http.client.HTTPConnection
        connection = kind(parts.hostname, parts.port, timeout=watch.remaining())
        watch.call(connection.connect, discard=lambda late: connection.close())
        sock = connection.sock
        try:
            watch.guard(lambda: hang_up(sock))
            sock.settimeout(watch.remaining())
            connection.putrequest("GET", parts.path.rstrip("/") + source[1], skip_accept_encoding=True)
            connection.putheader("X-Api-Key", key)
            if ranges:
                connection.putheader("Range", ranges[0])
            connection.putheader("Accept-Encoding", "identity")
            connection.putheader("User-Agent", USER_AGENT)
            connection.endheaders()
            return sock, connection, connection.getresponse()
        except BaseException:
            connection.close()
            raise
