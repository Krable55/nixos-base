"""Drives the UNCHANGED protected media.py/hls.py (sources, stream, offer_hls, HlsRelay.route) with
seeded, hostile inputs and records the exact results as a corpus for the Go differential test.
Run: python3 -I -B oracle.py ROOT OUT.json.gz     (-I drops the script dir; the read-only source is added explicitly)"""
import base64
import gzip
import json
import logging
import random
import sys
import types

ROOT, OUT = sys.argv[1], sys.argv[2]
sys.path.insert(0, ROOT + "/packages/holyarrs-tv-proxy")
import hls  # noqa: E402
import media  # noqa: E402

logging.disable(logging.CRITICAL)
FIX = ROOT + "/tests/holyarrs-tv-proxy/hls/"
MAX_BODY = 64 * 1024
STATS = {}


def bump(key):
    STATS[key] = STATS.get(key, 0) + 1


def fixture(name):
    with open(FIX + name + ".m3u8", "rb") as handle:
        return handle.read()


def b64(raw):
    return None if raw is None else base64.b64encode(raw).decode()


# ---------------------------------------------------------------- sources
STAMPS = ["2027-01-15T08:00:00Z", "2027-01-15T08:00:00.123456789012Z", "2027-01-15T10:30:00+02:30",
          "2027-01-15T05:30:00-02:30", "2027-01-15T08:00:00-00:00", "2028-02-29T00:00:00Z",
          "2027-02-29T00:00:00Z", "1900-02-29T00:00:00Z", "2000-02-29T00:00:00Z", "0001-01-01T00:00:00Z",
          "0001-01-01T00:00:00+05:00", "9999-12-31T23:59:59Z", "9999-12-31T23:59:59-23:59", "0000-01-01T00:00:00Z",
          "2027-01-15T24:00:00Z", "2027-01-15T08:60:00Z", "2027-01-15T08:00:60Z", "2027-01-15T08:00:00+24:00",
          "2027-01-15T08:00:00+00:60", "2027-01-15T08:00:00+0200", "2027-01-15T08:00:00", "2027-01-15",
          "2027-01-15t08:00:00Z", "2027-01-15T08:00:00z", "2027-01-15T08:00:00Z\n", " 2027-01-15T08:00:00Z",
          "2027-13-01T00:00:00Z", "2027-01-15T08:00:00.Z", "2027-01-15T08:00:00.1234567890123Z",
          "２０２７-01-15T08:00:00Z", "2027-01-15T08:00:00+０２:00", "soon", "", None, 5, 5.5, True, [], {}, "2027-01-15 08:00:00Z"]
HOST = "rr3---sn-ab5l6n7s.googlevideo.com"
URLS = ["https://%s/videoplayback?sig=A" % HOST, "HTTPS://%s/x" % HOST, "Https://%s" % HOST.upper(),
        "https://a.googlevideo.com:443/x", "https://a.googlevideo.com:0443/x", "https://a.googlevideo.com:8443/x",
        "https://googlevideo.com/x", "https://.googlevideo.com/x", "https://a..googlevideo.com/x",
        "https://a.googlevideo.com./x", "https://a.googlevideo.com@evil.test/x", "https://u@a.googlevideo.com/x",
        "https://evil.test#.googlevideo.com/", "https://evil.test\\.googlevideo.com/", "https://evil.test/.googlevideo.com",
        "https://a.googlevideo.com", "https://a.googlevideo.com?x=1", "https://a.googlevideo.com#f", "https://a.googlevideo.com/a b",
        "https://a.googlevideo.com/é", "https://a.googlevideo.com/\x7f", "https://[::1]/x", "https://[::1.googlevideo.com/x",
        "https://127.0.0.1/x", "https://a.googlevideo.com:/x", "https://a.googlevideo.com:443:443/x", "http://a.googlevideo.com/x",
        "ftp://a.googlevideo.com/x", "//a.googlevideo.com/x", "https:a.googlevideo.com/x", "https:///a.googlevideo.com/x",
        "https://" + "a" * 63 + ".googlevideo.com/x", "https://" + "a" * 64 + ".googlevideo.com/x", "https://-a.googlevideo.com/x",
        "https://a-.googlevideo.com/x", "https://a_b.googlevideo.com/x", "https://xgooglevideo.com/x", "https://a.googlevideo.com.evil.test/x",
        "https://a.googlevideo.comm/x", "https://A.GoogleVideo.COM/x", "", " ", "x", 5, None, [], True,
        "https://" + ".".join(["a"] * 120) + ".googlevideo.com/x", "https://a.googlevideo.com/" + "a" * 3000,
        "https://a.googlevideo.com/%2e%2e/x", "https://a.googlevideo.com/x\n", "https://a.googlevideo.com/x\t"]
MASTERS = ["/api/v1/trailer/stream/SENTINELSTREAMTOKEN/manifest.m3u8", "/api/v1/trailer/stream/a-b_C9/manifest.m3u8",
           "/api/v1/trailer/stream/" + "a" * 128 + "/manifest.m3u8", "/api/v1/trailer/stream/" + "a" * 129 + "/manifest.m3u8",
           "/api/v1/trailer/stream//manifest.m3u8", "/api/v1/trailer/stream/a.b/manifest.m3u8", "/api/v1/trailer/stream/a/manifest.m3u8?x=1",
           "/api/v1/trailer/stream/a/manifest.m3u8\n", "/api/v1/trailer/stream/a/other.m3u8", "/api/v1/trailer/stream/a/b/manifest.m3u8",
           "https://h/api/v1/trailer/stream/a/manifest.m3u8", "api/v1/trailer/stream/a/manifest.m3u8", "/api/v1/trailer/relay?k=1", "",
           5, None, [], True, "/api/v1/trailer/stream/é/manifest.m3u8", "/API/v1/trailer/stream/a/manifest.m3u8"]
AUDIOS = [True, False, None, 0, 1, "yes", "true", [], {}, 1.0]
SIDES = [1280, 720, 1080, 1920, 5, 3, 1, 0, -1, -1080, 1079, 1080.0, 1080.5, "1080", True, False, None, [], {},
         10 ** 20, 10 ** 22 * 3 // 2 - 1, 10 ** 22 * 3 // 2, 2 ** 63, 2 ** 64 + 1, -(2 ** 70)]
KINDS = ["mp4", "hls", "MP4", "webm", "", None, 1, [], ["mp4"], True, "mp4 ", " hls"]
EXTRA = [None, 1, "x", [1, 2], {"a": {"b": [1]}}, True, 1.5, "NaN"]


def base(kind, rng):
    value = {"type": kind, "expires_at": "2027-01-15T08:00:00Z"}
    if kind == "mp4":
        value.update({"url": URLS[0], "audio": True, "key": "k", "proxy_url": MASTERS[0]})
    else:
        value.update({"proxy_url": MASTERS[0], "mp4_url": URLS[0], "mp4_audio": True, "width": 1280, "height": 720})
    return value


def mutate_fields(rng):
    kind = rng.choice(["mp4", "hls"])
    value = base(kind, rng)
    for _ in range(rng.randint(0, 4)):
        field = rng.choice(["type", "expires_at", "url", "audio", "proxy_url", "mp4_url", "mp4_audio", "width", "height", "junk"])
        pool = {"type": KINDS, "expires_at": STAMPS, "url": URLS, "mp4_url": URLS, "audio": AUDIOS, "mp4_audio": AUDIOS,
                "proxy_url": MASTERS, "width": SIDES, "height": SIDES, "junk": EXTRA}[field]
        choice = rng.choice(pool)
        if rng.random() < 0.08:
            value.pop(field, None)
        else:
            value[field] = choice
    return value


def encode(value, rng):
    text = json.dumps(value, ensure_ascii=rng.random() < 0.5)
    style = rng.random()
    if style < 0.1:
        text = " \t\r\n" + text + "\n "
    return text


RAW = [b"", b"{", b"}", b"[]", b"null", b'"x"', b"5", b"true", b"\xff", b"\xef\xbb\xbf{}", b"{}", b'{"type":"mp4"}',
       b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z"}', b'{"type":"hls","expires_at":"2027-01-15T08:00:00Z"}',
       b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","x":NaN}', b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","x":[Infinity,-Infinity,NaN]}',
       b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","audio":NaN}', b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","width":NaN,"height":-Infinity}',
       b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","x":NaNx}', b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","x":-NaN}',
       b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","x":Infinit}', b'{NaN:1}', b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","x":"\\ud800"}',
       b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","x":"\\u00e9\\n"}', b'{"type":"hls","type":"mp4","expires_at":"2027-01-15T08:00:00Z"}',
       b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","expires_at":"soon"}', b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z",}',
       b'{"type":"mp4" "expires_at":"2027-01-15T08:00:00Z"}', b"{'type':'mp4'}", b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z"} x',
       b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","x":01}', b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","x":1.}',
       b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","x":.5}', b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","x":1e999}',
       b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","width":1e3,"height":99999}', b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","width":-0,"height":1}',
       b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","width":1,"height":2}', b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","width":1E2,"height":9}',
       b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","x":"a\tb"}', b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","x":"\x01"}',
       b'{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","\xc3\xa9":1}', b'\t{"type":"mp4","expires_at":"2027-01-15T08:00:00Z"}\r\n',
       b'\x0b{"type":"mp4","expires_at":"2027-01-15T08:00:00Z"}', b'\x0c{"type":"mp4","expires_at":"2027-01-15T08:00:00Z"}']


def deep(n):
    return '{"type":"mp4","expires_at":"2027-01-15T08:00:00Z","x":' + "[" * n + "]" * n + "}"


def sources_cases(rng, count):
    cases = []
    bodies = [r for r in RAW]
    for n in list(range(0, 33)) + [2500, 60000]:
        bodies.append(deep(n).encode() if n < 60000 else b"[" * 60000)
    for _ in range(count):
        value = mutate_fields(rng)
        raw = encode(value, rng).encode()
        r = rng.random()
        if r < 0.15 and raw:  # byte-level hostility
            raw = bytearray(raw)
            for _ in range(rng.randint(1, 3)):
                op = rng.choice(["flip", "drop", "dup", "ins"])
                at = rng.randrange(len(raw))
                if op == "flip":
                    raw[at] = rng.randrange(256)
                elif op == "drop":
                    del raw[at]
                elif op == "dup":
                    raw[at:at] = raw[at:at + rng.randint(1, 5)]
                else:
                    raw[at:at] = rng.choice([b"NaN", b"Infinity", b"-Infinity", b'"', b"\\", b",", b":", b"\x00", b"\xc3", b" "])
            raw = bytes(raw)
        elif r < 0.2 and raw:
            raw = raw[:rng.randrange(len(raw))]
        bodies.append(raw)
    for raw in bodies:
        if isinstance(raw, str):
            raw = raw.encode()
        if len(raw) > MAX_BODY:
            continue
        entry = {"body": b64(raw)}
        try:
            url, expires, audio, master, narrow = media.sources(raw)
            entry["sources"] = ["ok", url, expires, audio, master, bool(narrow)]
            bump("sources.ok")
        except media.PreviewError as error:
            entry["sources"] = ["err", error.status]
            bump("sources.err")
        try:
            url, expires, audio = media.stream(raw)
            entry["v1"] = ["ok", url, expires, audio]
        except media.PreviewError as error:
            entry["v1"] = ["err", error.status]
        cases.append(entry)
    return cases


# ---------------------------------------------------------------- hls
REFS = ["seg/1", "seg/2", "../x", "../../../etc/passwd", "../../OTHER/seg/2", "/api/v1/trailer/stream/TOK/seg/2",
        "/api/v1/trailer/stream/OTHER/seg/2", "/api/v1/trailer/stream/TOK/../OTHER/seg/2", "/api/v1/trailer/stream/TOK/",
        "https://evil.test/x", "//evil/x", "seg/1?x=1", "seg/1#f", "seg%2f1", "seg/a b", "", "#c", "seg//1", "seg/", ".", "..",
        "./seg/1", "seg/../seg/2", "seg/./2", "~x", "A_b-c.d", "a" * 600, "a" * 512, "a" * 513, "é", "seg/1\\2", "/", "/seg", "/a/b/../../..",
        "../" * 6 + "seg/1", "../TOK/seg/1", "../seg/1", "..//seg", "/api/v1/trailer/stream/TOK/seg/../../x"]
STREAM_ATTRS = {"BANDWIDTH": ["517842", "1169762", "4000000", "4000001", "0", "-1", "1e6", "01", "9" * 9, "9" * 10, ""],
                "CODECS": ['"avc1.4D401F,mp4a.40.2"', '"avc1.4D401F,mp4a.40.5"', '"avc1.4D401F,mp4a.40.29"', '"mp4a.40.2,avc1.4D401F"',
                           '"avc1.4D401F"', '"avc1.4D401F,mp4a.40.2,ac-3"', '"hvc1.1.6.L93.B0,mp4a.40.2"', '"avc1.4D401,mp4a.40.2"',
                           '"avc1.4D401F, mp4a.40.2"', '"avc1.4d401f,mp4a.40.2"', "avc1.4D401F", '""'],
                "RESOLUTION": ["1280x720", "640x360", "854x480", "1920x1080", "1080x1920", "1080x720", "1079x720", "4096x720",
                               "4097x720", "1280x359", "1280x721", "0x720", "01280x720", "1280X720", "1280x720x1", "", "99999x720"],
                "FRAME-RATE": ["24", "24.000", "60", "60.000001", "61", "0", "-1", "1e1", "24.", ".5", "1234", ""],
                "AUDIO": ['"233"', '"234"', '"nope"', '""', "233"]}
MEDIA_ATTRS = {"GROUP-ID": ['"233"', '"234"', '"a"'], "LANGUAGE": ['"en"', '"en-US"', '"EN"', '"de-DE"', '"enx"', '""'],
               "NAME": ['"original"', '"American English - original"', '"non-original"', '"German - dubbed-auto"', '"İ original"', '"ORIGINAL"', '"original_x"', '""'],
               "DEFAULT": ["YES", "NO", "yes"], "AUTOSELECT": ["YES", "NO"], "TYPE": ["AUDIO", "VIDEO", "SUBTITLES", "audio"]}
JUNK = ["#EXT-X-SESSION-DATA:X=1", "# comment", "", "  ", "#EXT-X-STREAM-INF:", "#EXT-X-STREAM-INF:BANDWIDTH=1", "#EXT-X-MEDIA:",
        "#EXT-X-MEDIA:TYPE=AUDIO", '#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="233",URI="seg/9"', "garbage", "\x00", "#EXTM3U"]
SMALL_MASTER = ('#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=900000,CODECS="avc1.4D401F,mp4a.40.2",RESOLUTION=1280x720\nseg/9\n')


def rewrite_attrs(line, pools, rng):
    head, _, rest = line.partition(":")
    parts = rest.split(",")
    # quoted commas do not occur in the fixtures except CODECS, so split on the attribute names instead
    out = []
    import re
    for found in re.finditer(r'([A-Z0-9-]+)=("[^"]*"|[^,]*)', rest):
        name, value = found.group(1), found.group(2)
        if name in pools and rng.random() < 0.3:
            value = rng.choice(pools[name])
        out.append("%s=%s" % (name, value))
    if rng.random() < 0.05 and out:
        out.append(rng.choice(out))  # a repeated attribute
    return head + ":" + ",".join(out)


def mutate_master(raw, rng):
    lines = raw.decode().split("\n")
    for _ in range(rng.randint(0, 5)):
        op = rng.choice(["attr", "attr", "uri", "uri", "del", "dup", "swap", "junk", "crlf", "trunc", "drop-header"])
        at = rng.randrange(len(lines))
        line = lines[at]
        if op == "attr" and line.startswith("#EXT-X-STREAM-INF"):
            lines[at] = rewrite_attrs(line, STREAM_ATTRS, rng)
        elif op == "attr" and line.startswith("#EXT-X-MEDIA"):
            lines[at] = rewrite_attrs(line, MEDIA_ATTRS, rng)
        elif op == "uri":
            if line.startswith("#EXT-X-MEDIA") and 'URI="' in line:
                import re
                ref = 'URI="%s"' % rng.choice(REFS).replace('"', "")
                lines[at] = re.sub(r'URI="[^"]*"', lambda _: ref, line)
            elif line and not line.startswith("#"):
                lines[at] = rng.choice(REFS)
        elif op == "del":
            del lines[at]
        elif op == "dup":
            lines.insert(at, line)
        elif op == "swap" and len(lines) > 1:
            other = rng.randrange(len(lines))
            lines[at], lines[other] = lines[other], lines[at]
        elif op == "junk":
            lines.insert(at, rng.choice(JUNK))
        elif op == "crlf":
            lines = [l + "\r" if rng.random() < 0.5 else l for l in lines]
        elif op == "trunc":
            lines = lines[:max(1, at)]
        elif op == "drop-header" and lines and lines[0] == "#EXTM3U":
            lines[0] = rng.choice(["", "#EXTM3U ", "EXTM3U", "﻿#EXTM3U"])
        if not lines:
            lines = [""]
    return "\n".join(lines).encode()


TAGS = ["#EXT-X-VERSION:3", "#EXT-X-VERSION:0", "#EXT-X-VERSION:100", "#EXT-X-TARGETDURATION:8", "#EXT-X-TARGETDURATION:31",
        "#EXT-X-TARGETDURATION:0", "#EXT-X-TARGETDURATION:30", "#EXT-X-MEDIA-SEQUENCE:0", "#EXT-X-MEDIA-SEQUENCE:12345678901",
        "#EXT-X-PLAYLIST-TYPE:VOD", "#EXT-X-PLAYLIST-TYPE:EVENT", "#EXT-X-INDEPENDENT-SEGMENTS", "#EXT-X-DISCONTINUITY",
        "#EXT-X-DISCONTINUITY ", "#EXT-X-ENDLIST", "#EXT-X-ENDLIST ", '#EXT-X-KEY:METHOD=NONE', '#EXT-X-KEY:METHOD=AES-128,URI="k"',
        '#EXT-X-KEY:METHOD=NONE,URI="k"', "#EXT-X-KEY:", '#EXT-X-KEY:METHOD="NONE"', "#EXT-X-BYTERANGE:5@0", '#EXT-X-MAP:URI="init.mp4"',
        '#EXT-X-MAP:URI="other.mp4"', '#EXT-X-MAP:URI="../../x"', '#EXT-X-MAP:URI="init.mp4",BYTERANGE="5@0"', "#EXT-X-MAP:", '#EXT-X-MAP:BYTERANGE="5@0"',
        '#EXT-X-MAP:URI="/api/v1/trailer/stream/TOK/seg/init"', '#EXT-X-PROGRAM-DATE-TIME:2027-01-01T00:00:00Z', "#EXT-X-SENTINEL:1", "# comment",
        "#EXTINF:5.0,", "#EXTINF:5,title", "#EXTINF:30,", "#EXTINF:30.0,", "#EXTINF:30.000000001,", "#EXTINF:31,", "#EXTINF:00.5,", "#EXTINF:100,",
        "#EXTINF:.5,", "#EXTINF:5.,", "#EXTINF:1e1,", "#EXTINF:-1,", "#EXTINF:5.0000000000,", "#EXTINF:5.123456789,", "#EXTINF:5.0", "#EXTINF:5.0 tvg=1,x",
        "#EXTINF:", "", " ", "garbage", "\x00"]
MEDIA_BASE = ["video", "audio"]
TOKENS = ["TOK", "a-b_C9", "x" * 128]
INIT_PL = ("#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:6\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXT-X-MAP:URI=\"init.mp4\"\n"
           "#EXTINF:5.0,\nfrag0.m4s\n#EXTINF:5.0,\n../frag1.m4s\n#EXT-X-ENDLIST\n")


def synth_playlist(n, each, extra=""):
    return ("#EXTM3U\n#EXT-X-TARGETDURATION:30\n" + extra + "".join("#EXTINF:%s,\nseg/%d\n" % (each, i) for i in range(n)) + "#EXT-X-ENDLIST\n").encode()


def mutate_media(raw, rng):
    lines = raw.decode().split("\n")
    for _ in range(rng.randint(0, 5)):
        op = rng.choice(["tag", "tag", "del", "dup", "ref", "ref", "swap", "crlf", "trunc", "dropend", "dropextinf"])
        at = rng.randrange(len(lines))
        line = lines[at]
        if op == "tag":
            lines.insert(at, rng.choice(TAGS))
        elif op == "del":
            del lines[at]
        elif op == "dup":
            lines.insert(at, line)
        elif op == "ref" and line and not line.startswith("#"):
            lines[at] = rng.choice(REFS)
        elif op == "swap" and len(lines) > 1:
            other = rng.randrange(len(lines))
            lines[at], lines[other] = lines[other], lines[at]
        elif op == "crlf":
            lines = [l + "\r" if rng.random() < 0.7 else l for l in lines]
        elif op == "trunc":
            lines = lines[:max(1, at)]
        elif op == "dropend":
            lines = [l for l in lines if l != "#EXT-X-ENDLIST"]
        elif op == "dropextinf":
            lines = [l for l in lines if not l.startswith("#EXTINF")][:]
            lines += [] if rng.random() < 0.5 else []
        if not lines:
            lines = [""]
    return "\n".join(lines).encode()


MEDIA_SEEDS = None
NAMES = ["m.m3u8", "v.m3u8", "a.m3u8", "v/i", "a/i"] + ["v/%d" % i for i in (0, 1, 2, 5, 23, 24, 999, 1000, 9999)] + \
         ["a/%d" % i for i in (0, 1, 2, 3, 5, 9, 1000)] + \
         ["", "x", "v", "a", "v/00", "v/01", "v/10000", "v/-1", "V/0", "v//0", "v/0/", "m.m3u8/", "vv.m3u8", "b/0", "b.m3u8", "v/1.0", "v/ 1",
          "v/i/", "v/I", "../v/0", "v.m3u8?x", "a.m3u8 ", "v/１", "v/1\n", "M.m3u8", "m.m3u8.m3u8"]


class Handler:
    def __init__(self):
        self.out = None

    def reply(self, status, ctype, body):
        self.out = ["reply", status, ctype, b64(body)]

    def reply_error(self, status):
        self.out = ["error", status]


class FakeTokens:
    def get(self, token):
        return True


def run_route(state, relay, loads, name):
    """Python's own HlsRelay.route for one local name; the match is the proxy's own gate."""
    match = media.HLS_PATH.fullmatch("/tv/v1/hls/%s/%s" % ("A" * 32, name))
    handler = Handler()
    if not match:
        return ["nomatch"]
    captured = []
    relay.serve = lambda h, entry, source=None: captured.append(source)
    entry = types.SimpleNamespace(hls=state, token="A" * 32)
    relay.route(handler, entry, match[2])
    if captured:
        track, path = captured[0]
        return ["segment", track, path]
    return handler.out


def hls_cases(rng, count):
    cases = []
    seeds = {"master": fixture("master"), "dubbed": fixture("master-dubbed"), "small": SMALL_MASTER.encode()}
    medias = {"video": fixture("video"), "audio": fixture("audio"), "init": INIT_PL.encode(), "n1000": synth_playlist(1000, "0.9"),
              "n1001": synth_playlist(1001, "0.5"), "d900": synth_playlist(30, "30"), "d901": synth_playlist(31, "29.1")[:0] or synth_playlist(30, "30.04"),
              "n1": synth_playlist(1, "5.0")}
    for index in range(count):
        token = rng.choice(TOKENS) if rng.random() < 0.5 else "TOK"
        path = "/api/v1/trailer/stream/%s/manifest.m3u8" % token
        if rng.random() < 0.05:
            path = rng.choice(MASTERS)
        master = seeds[rng.choice(list(seeds))]
        if rng.random() < 0.75:
            master = mutate_master(master, rng)
        if rng.random() < 0.002:
            master = master + b"#c\n" * 25000
        try:
            found = media.offer_hls(path, master)
        except (TypeError, AttributeError):
            continue  # a path that is not even a string cannot reach offer_hls
        case = {"path": path, "master": b64(master), "offer": None, "ops": []}
        if found is None:
            bump("hls.no-offer")
            cases.append(case)
            continue
        bump("hls.offer")
        choice = found.choice
        case["offer"] = {"width": choice.width, "height": choice.height, "audio": bool(choice.audio),
                         "paths": found.paths, "token": found.token, "master": b64(hls.master(choice).encode())}
        loads = {}
        for track, mpath in found.paths.items():
            if rng.random() < 0.04:
                loads[mpath] = None  # the load failed
            else:
                raw = medias[rng.choice(["video", "audio", "video", "audio", "init", "init", "n1", "n1000", "n1001", "d900", "d901"])]
                if rng.random() < 0.3:
                    raw = mutate_media(raw, rng)
                loads[mpath] = raw
        case["loads"] = {p: b64(raw) for p, raw in loads.items()}
        relay = media.HlsRelay(FakeTokens(), "http://upstream", lambda: "k", lambda p: loads.get(p))
        relay.manifests = media.threading.BoundedSemaphore(2)
        valid = ["m.m3u8", "v.m3u8", "a.m3u8", "v/i", "a/i"] + ["v/%d" % i for i in (0, 1, 2, 5, 23, 24, 999, 1000)] + ["a/%d" % i for i in (0, 1, 2, 3, 9)]
        names = [rng.choice(valid) if rng.random() < 0.75 else rng.choice(NAMES) for _ in range(rng.randint(3, 10))]
        if rng.random() < 0.5:  # the usual order: both playlists before any segment
            names = ["v.m3u8", "a.m3u8"] + names
        for name in names:
            result = run_route(found, relay, loads, name)
            case["ops"].append([name, result])
            bump("route." + result[0] + (("." + str(result[1])) if result[0] in ("error",) else ""))
        cases.append(case)
    return cases


def main():
    rng = random.Random(20261204)
    corpus = {"sources": sources_cases(rng, 6000), "hls": hls_cases(rng, 3500)}
    # a plain 64 KiB boundary pair is checked in Go itself; the oracle has no cap to compare
    with gzip.GzipFile(OUT, "wb", mtime=0) as handle:
        handle.write(json.dumps(corpus, separators=(",", ":")).encode())
    json.dump({"sources": len(corpus["sources"]), "hls": len(corpus["hls"]), "stats": STATS}, open(ROOT + "/.swarm/evidence/T5c1/oracle-stats.json", "w"), indent=1, sort_keys=True)
    print(json.dumps({"sources": len(corpus["sources"]), "hls": len(corpus["hls"]), "stats": STATS}, indent=1, sort_keys=True))


main()
