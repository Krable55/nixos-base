"""Drives the UNCHANGED protected media.py (check, HlsRelay.check, segment_type through HlsRelay.answer,
Relay.answer/send/head/copy) with seeded, hostile response heads and read schedules, and records the exact
results as a corpus for the Go differential test.
Run: python3 -I -B oracle.py ROOT OUT.json.gz     (-I drops the script dir; the read-only source is added explicitly)"""
import base64
import gzip
import http.client
import io
import json
import logging
import random
import sys

ROOT, OUT = sys.argv[1], sys.argv[2]
sys.path.insert(0, ROOT + "/packages/holyarrs-tv-proxy")
import media  # noqa: E402

LOG_RECORDS = []


class Capture(logging.Handler):
    def emit(self, record):
        LOG_RECORDS.append(record.getMessage())


media.LOG.handlers[:] = [Capture()]
media.LOG.setLevel(logging.DEBUG)
media.LOG.propagate = False
STATS = {}
CHUNK = media.CHUNK
NAMES = ["Content-Type", "Content-Encoding", "Transfer-Encoding", "Content-Length", "Content-Range", "Accept-Ranges"]


def bump(key):
    STATS[key] = STATS.get(key, 0) + 1


def b64(raw):
    return base64.b64encode(raw).decode()


class Sock:
    """An upstream connection that plays back parts: bytes, ("err",) to raise, ("cancel",) to run a hook."""

    def __init__(self, parts, on_cancel=lambda: None):
        self.parts, self.on_cancel = list(parts), on_cancel

    def settimeout(self, value):
        pass

    def makefile(self, mode):
        sock = self

        class Reader(io.RawIOBase):
            pending = b""
            failed = False

            def readable(self):
                return True

            def readinto(self, buffer):
                while not self.pending:
                    if self.failed:
                        raise ConnectionResetError("SENTINEL")
                    if not sock.parts:
                        return 0
                    part = sock.parts.pop(0)
                    if part == ("err",):
                        self.failed = True
                        raise ConnectionResetError("SENTINEL")
                    if part == ("cancel",):
                        sock.on_cancel()
                        continue
                    self.pending = part
                count = min(len(buffer), len(self.pending))
                buffer[:count] = self.pending[:count]
                self.pending = self.pending[count:]
                return count

        return io.BufferedReader(Reader())


def parse(head, parts=(), on_cancel=lambda: None):
    response = http.client.HTTPResponse(Sock([head] + list(parts), on_cancel))
    response.begin()
    return response


def reason_of(error):
    return error.args[0].split(" ")[0]


# ---------------------------------------------------------------- heads
def rand_case(rng, name):
    return "".join(c.upper() if rng.random() < 0.3 else c.lower() if rng.random() < 0.3 else c for c in name)


ALPHA = list("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 ;/=,-.+_\t") + ["\x85", "\xa0", "\xe9", "\x7f", "\x1f"]
VALUES = {
    "Content-Type": ["video/mp4", "Video/WebM; x=1", "video", "text/html", "application/octet-stream", "audio/mp4",
                     "video/mp2t", "video/iso.segment", "audio/aac", "AUDIO/AAC;codecs=mp4a", "video/", "/mp4", "video/mp4/x",
                     " video/mp4", "video/mp4 ", "\xa0video/mp4\xa0", "video/mp4;", ";video/mp4", "application/vnd.apple.mpegurl",
                     "application/OCTET-STREAM", "application/octet-stream; x", "audio/mpeg", "", "\x85audio/aac"],
    "Content-Encoding": ["identity", "Identity", "IDENTITY ", "gzip", "br", "identity, gzip", "", "\xa0identity", "identityx"],
    "Transfer-Encoding": ["chunked", "Chunked", "chunked ", " chunked", "gzip", "gzip, chunked", "identity", "", "chunked\x85"],
    "Content-Length": ["0", "7", "007", "12", "100", "-1", "abc", "1_0", "+1", "", " 12", "12 ", "999999999999", "9999999999999",
                       str(64 * 1024 * 1024), str(64 * 1024 * 1024 + 1), str(16 * 1024 * 1024), str(16 * 1024 * 1024 + 1), "1e3", "0x10"],
    "Content-Range": ["bytes 0-99/404", "bytes 100-199/404", "bytes 0-", "x" * 100, "x" * 101, "", "a\tb", "\xe9", "bytes */404"],
    "Accept-Ranges": ["bytes", "none", "", "x" * 100, "x" * 101, "\x7f", "by tes"],
    "X-Other": ["SENTINEL", "1"],
    "Location": ["https://SECRETURL.googlevideo.com/x"],
}


def fuzz_value(rng):
    return "".join(rng.choice(ALPHA) for _ in range(rng.randint(0, 12)))


PRESENT = {"Content-Type": 0.95, "Content-Encoding": 0.2, "Transfer-Encoding": 0.2, "Content-Length": 0.5,
           "Content-Range": 0.25, "Accept-Ranges": 0.25, "X-Other": 0.3, "Location": 0.1}
GOOD = {"Content-Type": ["video/mp4", "video/mp2t", "application/octet-stream", "audio/aac", "Video/WebM; x=1"],
        "Content-Encoding": ["identity", "Identity"], "Transfer-Encoding": ["chunked"],
        "Content-Length": ["0", "7", "12", "100", str(16 * 1024 * 1024)], "Content-Range": ["bytes 0-99/404"],
        "Accept-Ranges": ["bytes"], "X-Other": ["SENTINEL"], "Location": ["https://SECRETURL.googlevideo.com/x"]}


def gen_head(rng):
    status = rng.choice([200, 206]) if rng.random() < 0.9 else rng.choice([201, 204, 304, 403, 500, 302, 199, 299])
    pairs = []
    for name in NAMES + ["X-Other", "Location"]:
        count = 0
        if rng.random() < PRESENT[name]:
            count = 2 if rng.random() < 0.05 else 1
        for _ in range(count):
            roll = rng.random()
            value = rng.choice(GOOD[name]) if roll < 0.5 else rng.choice(VALUES[name]) if roll < 0.9 else fuzz_value(rng)
            if rng.random() < 0.03:
                value = value + "\r\n " + fuzz_value(rng)  # obs-fold
            pairs.append((rand_case(rng, name) if rng.random() < 0.2 else name, value))
    rng.shuffle(pairs)
    lines = ["HTTP/1.1 %d X" % status] + ["%s: %s" % pair for pair in pairs]
    return ("\r\n".join(lines) + "\r\n\r\n").encode("latin-1")


class Handler:
    def __init__(self):
        self.events, self.writes = [], []
        self.connection = self
        self.wfile = self

    def settimeout(self, value):
        pass

    def reply_error(self, status):
        self.events.append(["error", status])

    def send_response_only(self, status):
        self.events.append(["status", status])

    def send_header(self, name, value):
        self.events.append(["header", name, value])

    def end_headers(self):
        self.events.append(["end"])

    def write(self, data):
        if data:
            self.writes.append(bytes(data))


def head_of(response, content_type, length):
    handler = Handler()
    relay = media.Relay.__new__(media.Relay)
    relay.head(handler, response, content_type, length)
    return [e[1:] for e in handler.events if e[0] == "header"]


def check_case(rng):
    raw = gen_head(rng)
    case = {"raw": b64(raw)}
    try:
        response = parse(raw)
    except Exception as error:  # http.client refused the head itself
        case["begin"] = type(error).__name__
        bump("check-begin-error")
        return case
    case["values"] = {name: [b64(v.encode("latin-1")) for v in response.headers.get_all(name, [])] for name in NAMES}
    case["length"] = -1 if response.length is None else response.length
    case["chunked"] = bool(response.chunked)
    case["status"] = response.status
    for kind, checker in (("mp4", media.check),
                          ("seg", lambda r: media.HlsRelay.check(media.HlsRelay.__new__(media.HlsRelay), r))):
        try:
            checker(response)
            case[kind] = "ok"
        except media.Refused as error:
            case[kind] = reason_of(error)
        bump("check-%s-%s" % (kind, case[kind]))
    if case["mp4"] == "ok":
        case["head"] = head_of(response, "video/mp4", response.length)
    return case


# ---------------------------------------------------------------- copies
PREFIXES = {"ts": b"G@\x00\x10", "box": b"\x00\x00\x00\x18ftypiso5", "styp": b"\x00\x00\x00\x18styp", "aac": b"\xff\xf1\x50\x80",
            "id3": b"ID3\x04\x00", "html": b"<html>nothing", "none": b""}


def payload(prefix, n, seed):
    out = bytearray((i * 7 + seed) & 0xFF for i in range(n))
    out[:min(n, len(prefix))] = prefix[:n]
    return bytes(out)


def wire_of(spec):
    body = payload(PREFIXES[spec["prefix"]], spec["n"], spec["seed"])
    if spec["framing"] != "chunked":
        return body
    out, at = bytearray(), 0
    for size in spec["chunks"]:
        out += b"%x\r\n" % size + body[at:at + size] + b"\r\n"
        at += size
    if spec["terminated"]:
        out += b"0\r\n\r\n"
    return bytes(out)


def gen_copy(rng):
    kind = rng.choice(["mp4", "v", "a"])
    framing = rng.choice(["length", "length", "chunked", "close"])
    n = rng.choice([0, 1, 7, 100, CHUNK - 1, CHUNK, CHUNK + 1, 2 * CHUNK, 2 * CHUNK + 5, 3 * CHUNK - 1, rng.randint(0, 4 * CHUNK)])
    if kind == "mp4":
        ctype = rng.choice(["video/mp4", "video/mp4", "Video/WebM; x=1"])
        prefix = rng.choice(["none", "box"])
    else:
        ctype = rng.choice(["application/octet-stream", "application/octet-stream", "video/mp2t", "video/mp4",
                            "audio/mp4", "audio/aac", "video/iso.segment"])
        prefix = rng.choice(list(PREFIXES))
    status = 206 if rng.random() < 0.2 else 200
    headers = [["Content-Type", ctype]]
    if status == 206 or rng.random() < 0.1:
        headers.append(["Content-Range", rng.choice(["bytes 0-99/404", "bytes 100-199/404"])])
    if rng.random() < 0.2:
        headers.append(["Accept-Ranges", "bytes"])
    spec = {"kind": kind, "status": status, "framing": framing, "prefix": prefix, "n": n, "seed": rng.randint(0, 255)}
    if framing == "length":
        claim = n if rng.random() < 0.75 else rng.choice([n + 1, n + CHUNK, max(0, n - 1), n * 2 + 3])
        headers.append(["Content-Length", str(claim)])
        spec["claim"] = claim
    elif framing == "chunked":
        headers.append(["Transfer-Encoding", "chunked"])
        sizes, left = [], n
        while left > 0:
            size = min(left, rng.choice([1, 5, 1000, CHUNK - 3, CHUNK, CHUNK + 7, 3 * CHUNK]))
            sizes.append(size)
            left -= size
        spec["chunks"], spec["terminated"] = sizes, rng.random() < 0.85
    spec["headers"] = headers
    wire = wire_of(spec)
    cuts = sorted(set(rng.randint(0, len(wire)) for _ in range(rng.choice([0, 1, 3, 8]))))
    events = []
    if rng.random() < 0.2:
        events.append([rng.randint(0, len(wire)), "err"])
    if rng.random() < 0.15:
        events.append([rng.randint(0, len(wire)), "cancel"])
    spec["cuts"], spec["events"] = cuts, sorted(events)
    spec["left"] = rng.choice([media.TOKEN_CAP, media.TOKEN_CAP, n, max(0, n - 1), n + 10, CHUNK, CHUNK + 1, 1, 5, 0, rng.randint(0, 3 * CHUNK)])
    lives = []
    if rng.random() < 0.3:
        lives = [rng.random() < 0.8 for _ in range(rng.randint(1, 12))]
    spec["lives"] = lives
    return spec


def parts_of(spec, wire):
    """The body wire split at the cuts, with events inserted at their offsets (events before cuts at one offset)."""
    marks = sorted(set(spec["cuts"]) | {at for at, _ in spec["events"]} | {0, len(wire)})
    parts = []
    for i, at in enumerate(marks):
        for where, kind in spec["events"]:
            if where == at:
                parts.append((kind,))
        if i + 1 < len(marks) and marks[i + 1] > at:
            parts.append(wire[at:marks[i + 1]])
    return parts


class Tokens:
    def __init__(self, entry, lives):
        self.entry, self.lives, self.calls = entry, list(lives), 0

    def get(self, token):
        self.calls += 1
        return self.entry if not self.lives or self.lives.pop(0) else None


class Watch:
    reason = None

    def raise_if_cancelled(self):
        if self.reason:
            raise media.Refused(self.reason)


def run_copy(spec):
    head = "HTTP/1.1 %d X\r\n" % spec["status"] + "".join("%s: %s\r\n" % tuple(h) for h in spec["headers"]) + "\r\n"
    wire = wire_of(spec)
    watch = Watch()
    response = parse(head.encode("latin-1"), parts_of(spec, wire), lambda: setattr(watch, "reason", "disconnected"))
    allowance = media.Allowance()
    allowance.left = spec["left"]
    entry = media.Entry("t" * 32, "movie:603", "https://SECRETURL.googlevideo.com/", False, 0, 0, allowance, None)
    tokens = Tokens(entry, spec["lives"])
    relay = (media.Relay if spec["kind"] == "mp4" else media.HlsRelay).__new__(
        media.Relay if spec["kind"] == "mp4" else media.HlsRelay)
    relay.tokens = tokens
    handler = Handler()
    del LOG_RECORDS[:]
    source = "https://SECRETURL.googlevideo.com/" if spec["kind"] == "mp4" else (spec["kind"], "/seg/1")
    # relay() without its Watch thread, sockets and connection: check, started, answer, the same except.
    try:
        relay.check(response)
        watch.raise_if_cancelled()
        relay.answer(handler, entry, watch, Sock([]), response, source)
    except (media.Refused, OSError, http.client.HTTPException, ValueError) as error:
        reason = watch.reason or (error.args[0] if isinstance(error, media.Refused)
                                  else "timeout" if isinstance(error, TimeoutError) else type(error).__name__)
        if reason != "disconnected":
            handler.reply_error(502)
        spec["refused"] = reason.split(" ")[0]
    errors = [e[1] for e in handler.events if e[0] == "error"]
    spec["error"] = errors[0] if errors else 0
    spec["status_sent"] = next((e[1] for e in handler.events if e[0] == "status"), 0)
    spec["head"] = [e[1:] for e in handler.events if e[0] == "header"]
    spec["writes"] = [len(w) for w in handler.writes]
    body = b"".join(handler.writes)
    spec["body"] = b64(body) if len(body) <= 4096 else None
    spec["body_ok"] = body == payload(PREFIXES[spec["prefix"]], spec["n"], spec["seed"])[:len(body)]
    spec["ended"] = any("stream ended" in m for m in LOG_RECORDS)  # an exception after the head
    spec["lives_called"] = tokens.calls
    spec["left_after"] = allowance.left
    spec["canceled"] = watch.reason == "disconnected"
    bump("copy-%s-%s" % ("error%d" % spec["error"] if spec["error"] else "sent" if spec["status_sent"] else "none",
                         "ended" if spec["ended"] else "clean"))
    return spec


def main():
    rng = random.Random(5202)
    checks = [check_case(rng) for _ in range(8000)]
    copies = [run_copy(gen_copy(rng)) for _ in range(4000)]
    with gzip.open(OUT, "wt") as handle:
        json.dump({"checks": checks, "copies": copies, "chunk": CHUNK}, handle)
    json.dump(dict(sorted(STATS.items())), sys.stdout, indent=1)
    print()


main()
