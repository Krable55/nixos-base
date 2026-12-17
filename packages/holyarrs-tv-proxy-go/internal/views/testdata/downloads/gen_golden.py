"""downloads.v2 golden corpus: the unchanged Python downloads.py is the oracle for the Go port.

Never writes bytecode. Run:  python3 -I -B gen_golden.py   (writes golden.json.gz next to this file)

Each case gives the upstream bodies (or an upstream error) of the three parts, their fetch times and
stale flags, and the type asked for. The oracle runs Downloads.answer through fake live and slow
loaders that record every call. Recorded: the answer (or None for 503, or the Python exception),
its exact encoded size, and the calls. Also recorded: route, primitive, id and partition metadata.
"""
import copy
import gzip
import hashlib
import json
import logging
import os
import random
import re
import sys

sys.dont_write_bytecode = True
HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.abspath(os.path.join(HERE, "..", "..", "..", "..", "..", ".."))
PKG = os.path.join(ROOT, "packages", "holyarrs-tv-proxy")
sys.path.insert(0, PKG)
sys.path.insert(0, os.path.join(ROOT, "tests", "holyarrs-tv-proxy"))
import downloads  # noqa: E402
import explore  # noqa: E402
import newpop  # noqa: E402
import proxy  # noqa: E402
import downloads_support as support  # noqa: E402

logging.disable(logging.CRITICAL)
KEY = b"0123456789abcdef0123456789abcdef"
BASE = 1_796_328_000  # 2026-12-03T20:00:00Z
EX = explore.Explore(None, proxy.plain_text, proxy.artwork)
PAGE = newpop.NewPopular(EX)
VIEW, TITLES, CLIENTS = downloads.VIEW, downloads.TITLES, downloads.CLIENTS
rng = random.Random(20261204)

BODIES = {}  # sha -> JSON text of an upstream body


def body(value):
    text = json.dumps(value, ensure_ascii=True, sort_keys=True, separators=(",", ":"), allow_nan=False)
    sha = hashlib.sha256(text.encode()).hexdigest()[:20]
    BODIES[sha] = text
    return sha


class Fake:
    """live(wanted, deadline) or slow(wanted, deadline) of one partition, answering from the case."""

    def __init__(self, case):
        self.case, self.calls = case, []

    def __call__(self, wanted, deadline=None):
        self.calls.append([name + " " + path for name, path, _ in wanted])
        out = {}
        for name, path, parse in wanted:
            part = self.case["parts"].get(name)
            if part is None or "status" in part or "body" not in part:
                continue  # an upstream error, or no body: the part is absent
            value = parse(copy.deepcopy(json.loads(BODIES[part["body"]])))
            if value is None:
                continue  # unusable: the catalog raises and the part is absent
            out[name] = (part.get("fetched", BASE), value, part.get("stale", False))
        return out


def oracle(case):
    live, slow = Fake(case), Fake(case)
    d = downloads.Downloads(live, slow, PAGE.plain, proxy.artwork, 5.0, secret=KEY)
    try:
        answer = d.answer(case["kind"])
        body_bytes = explore.encode(answer) if answer is not None else None
    except Exception as error:  # noqa: BLE001  the oracle's own failure is a result too
        return {"error": type(error).__name__, "live_calls": live.calls, "slow_calls": slow.calls}
    out = {"live_calls": live.calls, "slow_calls": slow.calls}
    if answer is None:
        out["status"] = 503
    else:
        out["answer"] = answer
        out["size"] = len(body_bytes)
    return out


CASES = []


def without_bad_phase(view):
    """The view with rows Python cannot read (an unhashable phase on an otherwise usable row) left out."""
    if not isinstance(view, dict) or not isinstance(view.get("downloads"), list):
        return view
    kept = []
    for row in view["downloads"]:
        if isinstance(row, dict) and isinstance(row.get("phase"), (list, dict)):
            continue
        kept.append(row)
    return dict(view, downloads=kept)


SURROGATE = re.compile("[\ud800-\udfff]")


def no_surrogates(value):
    """value with every lone surrogate in a string (key or value) as U+FFFD, as Go's Decode reads it."""
    if isinstance(value, str):
        return SURROGATE.sub("\ufffd", value)
    if isinstance(value, list):
        return [no_surrogates(v) for v in value]
    if isinstance(value, dict):
        return {no_surrogates(k): no_surrogates(v) for k, v in value.items()}
    return value


def add(family, kind, view=None, titles=None, clients=None, view_part=None, titles_part=None,
        clients_part=None, fallback=None):
    """One case. view/titles/clients are bodies; *_part override the part (status, stale, fetched)."""
    parts = {}
    for (name, _), value, extra in ((VIEW, view, view_part), (TITLES, titles, titles_part),
                                       (CLIENTS, clients, clients_part)):
        part = {}
        if value is not None:
            part["body"] = body(value)
        if extra:
            part.update(extra)
        if part:
            parts[name] = part
    case = {"family": family, "kind": kind, "parts": parts}
    case["want"] = oracle(case)
    # Two known differences, each compared through a fallback: Python's answer for the input as Go
    # reads it. (1) Go's shared Decode reads a lone surrogate escape as U+FFFD; Python keeps the
    # surrogate (and drops it as text). (2) Python fails the whole answer on a row whose phase is an
    # unhashable value; Go leaves that row out.
    reasons, alt_parts = [], {}
    for name, part in parts.items():
        if "body" not in part:
            alt_parts[name] = part
            continue
        value = json.loads(BODIES[part["body"]])
        fixed = no_surrogates(value)
        if fixed != value:
            reasons.append("surrogate")
        if name == VIEW[0] and "error" in case["want"]:
            fixed = without_bad_phase(fixed)
            reasons.append("bad_phase")
        alt_parts[name] = dict(part, body=body(fixed))
    if reasons:
        case["fallback"] = oracle({"kind": kind, "parts": alt_parts})
        case["fallback_why"] = sorted(set(reasons))
    CASES.append(case)


KINDS = ("all", "movies", "shows")
SCENARIOS = ("mixed", "active", "queued", "completed", "failed", "empty")

# --- 1. live-shape fixtures, every part subset, stale and old parts --------------------------------
for name in SCENARIOS:
    rows = support.scenario(name)
    view, titles = support.view(rows), support.titles(rows)
    for kind in KINDS:
        for t_state in ("ok", "absent", "500", "bad"):
            for c_state in ("ok", "absent", "500", "bad", "zero"):
                tb = {"ok": titles, "bad": {"titles": {}}}.get(t_state)
                cb = {"ok": support.clients(), "bad": {"clients": 5}, "zero": support.clients(free=(0,))}.get(c_state)
                tp = {"status": 500} if t_state == "500" else None
                cp = {"status": 500} if c_state == "500" else None
                add("fixture", kind, view, tb, cb, None, tp, cp)
        for vs, ts, cs in ((True, False, False), (False, True, False), (False, False, True), (True, True, True)):
            add("stale", kind, view, titles, support.clients(),
                {"stale": vs, "fetched": BASE - 90}, {"stale": ts, "fetched": BASE - 4000},
                {"stale": cs, "fetched": BASE - 301})
        add("noview", kind, None, titles, support.clients())
        add("noview", kind, None, titles, support.clients(), {"status": 401})
        add("noview", kind, {"downloads": {"id": 1}}, titles, support.clients())

# --- hostile values ----------------------------------------------------------------------------------
TEXTS = [
    "", " ", "Heat", "  <i>Heat</i>  ", "<b>http://tracker.sentinel.example/x</b>", "&lt;b&gt;Heat&lt;/b&gt;",
    "&amp;lt;script&amp;gt;", "Heat\u2028Two", "Heat\u0085x", "Heat\x00\x01\x1f", "Heat\u200e\u202e",
    "see 192.168.1.5", "10.0.0.9:8080", "hak_SENTINELZz9_-Zz9_-Zz9_-Zz9_-Zz9_-Zz9_-Zz9_-", "/data/torrents/x",
    "magnet:?xt=urn:btih:5e471e1e0c0ffee0", "5e471e1e0c0ffee0000000000000000000000000", "x" * 300, "語" * 250,
    "😀" * 120, "e\u0301" * 50, "Ｈｅａｔ", "\ud800", "a\udfffb", "Fate/stay night [UBW]", "S01E04 Mirror Rain",
    "2160p", "WEB-DL 1080p", "token=abcdef0123456789abcdef", "user:pass@host", "C:\\Users\\x", "&#0;&#x110000;",
    "&nGt;", "<<b>>x<</b>>", "&#60;i&#62;Heat&#60;/i&#62;", "Mr. Robot", "https://example.com/a", "a" * 33,
]
SENTENCES = sorted(downloads.SENTENCES)
NOTES = SENTENCES + [
    "62% done.", "0% done.", "100% done.", "101% done.", "05% done.", "٦٢% done.", "62% done", "62 % done.",
    "2 of 3 episodes in the library.", "2 of 3 episodes in the library; S01E03 looks for another copy.",
    "1 of 3 episodes in the library; S01E02, S01E03 need a decision.",
    "1 of 3 episodes in the library; S01E02 needs a decision; S01E03 look for another copy.",
    "١ of ٣ episodes in the library.", "12345 of 3 episodes in the library.", "1 of 3 episodes in the library",
    "In the library.\n", "No peers since 14:02 on tracker.sentinel.example.", "Torrent error at /data/x.",
    "In the library. See http://x", "1 of 3 episodes in the library; S01E0001 needs a decision.",
    "1 of 3 episodes in the library; S1E1 needs a decision.", "",
    "1 of 3 episodes in the library; " + "S01E01, " * 9 + "S01E01 need a decision.",
    "1 of 3 episodes in the library; " + "S01E01, " * 10 + "S01E01 need a decision.",
    "1 of 3 episodes in the library; " + "S01E0001, " * 9 + "S01E0001 need a decision; " + "S01E01, " * 9
    + "S01E01 look for another copy.",
    "1 of 3 episodes in the library; S٠١E٠٢ needs a decision.",
]
STAMPS = [
    "2026-12-03T21:30:00+01:30", "2026-12-03T20:00:00.5Z", "2026-12-03T20:00:00.123456789Z", "1970-01-01T00:30:00+01:00",
    "2026-02-31T00:00:00Z", "2026-12-31T23:59:60Z", "2100-12-31T23:00:00-99:99", "٢٠٢٦-١٢-٠٣T٢٠:٠٠:٠٠Z",
    "2026-12-03T20:00:00.１２Z", "2026-12-03T20:00:00+０１:００", "yesterday", "2026-13-03T20:00:00Z",
    "2026-12-00T20:00:00Z", "2026-12-32T20:00:00Z", "2026-12-03T24:00:00Z", "2026-12-03T20:60:00Z",
    "2026-12-03T20:00:61Z", "1969-12-31T23:59:59Z", "2101-01-01T00:00:00Z", "2026-12-03T20:00:00",
    "2026-12-03T20:00:00.Z", "2026-12-03T20:00:00.1234567890Z", "2026-12-03T20:00:00z", "2026-12-03 20:00:00Z",
    "2026-12-03T20:00:00Z\n", "2026-12-03T20:00:00+0100", "2026-12-02T18:00:00Z", "2026-12-02T18:00:00.999Z",
    "2026-12-02T19:00:00+01:00", "1970-01-01T00:00:00Z", "2100-12-31T23:59:59Z", "𝟚𝟘𝟚𝟞-𝟙𝟚-𝟘𝟛T𝟚𝟘:𝟘𝟘:𝟘𝟘Z",
    "\U00011f52026-12-03T20:00:00Z", "２０２６-１２-０３T２０:００:００Z",
]
NUMBERS = [0, 1, -1, 7, 2017, 1869, 1870, 2100, 2101, 0.5, 1.0, 1.5, 0.29, 0.62, 0.999, -0.0, 2.0, 1e308, -1e308,
           2 ** 53, 2 ** 53 + 1, 2 ** 63, 10 ** 30, -(10 ** 30), 2592000, 2592001, 100000, 100001, True, False,
           None, "1", "", [], {}, [1], {"a": 1}]
PHASES = sorted(downloads.PHASES) + ["unknown", "", "DOWNLOADING", None, 1]
HINTS = ["checking", "moving", "idle_seed", "other", "", None, 1, ["moving"]]


def hostile_value():
    pick = rng.random()
    if pick < 0.35:
        return rng.choice(TEXTS)
    if pick < 0.75:
        return rng.choice(NUMBERS)
    if pick < 0.85:
        return rng.choice(STAMPS)
    return rng.choice(NOTES)


def random_row(number):
    phase = rng.choice(PHASES)
    row = {"id": number, "kind": rng.choice(["movie", "show", "movie", "show", "artist", None]), "phase": phase,
           "title": rng.choice(TEXTS[2:] + ["Blade Runner", "Heat", "Blade"] * 6), "title_id": rng.randrange(1, 60)}
    for field, values in (("state", ["seeding", "finished", "downloading", "queued", None]),
                          ("client_hint", HINTS), ("replaced", [True, False, 1, None]),
                          ("seeding", [True, False, 1]), ("progress", NUMBERS),
                          ("year", [1999, 2017, 1869, 2101, 2026.0, "2017"]), ("covers", TEXTS),
                          ("version", TEXTS), ("text", NOTES + TEXTS[:8]), ("size", NUMBERS),
                          ("speed", NUMBERS), ("eta", NUMBERS), ("finished_at", STAMPS), ("updated_at", STAMPS),
                          ("client_item", [True, False, 1, "true"]), ("outside", [True, False, 1])):
        if rng.random() < 0.55:
            row[field] = rng.choice(values)
    if rng.random() < 0.2:
        row["pack"] = rng.choice([{"taken": 2, "total": 8}, {"taken": 8, "total": 8}, {"taken": 2.0, "total": 8},
                                  {"taken": -1, "total": 8}, {"taken": 1, "total": 100001}, [2, 8], None])
    for private in ("name", "path", "hash", "tracker", "downloader", "category", "requested_by", "live_key"):
        if rng.random() < 0.3:
            row[private] = "SENTINEL " + private + " /data/x 192.168.1.5"
    return row


def titles_for(rows):
    out = []
    for n in range(1, 60):
        if rng.random() < 0.7:
            art = rng.choice([["/api/v1/artwork/m%07d.jpg" % n], ["/api/v1/artwork/tmdb/w500/p%d.jpg" % n],
                              ["https://image.tmdb.org/t/p/w342/q%d.png" % n], ["http://evil/x.jpg"], [], "x",
                              ["/api/v1/artwork/../etc.jpg"], [None, "/api/v1/artwork/b.jpg"]])
            out.append({"id": rng.choice([n, n, n, str(n), float(n)]), "kind": rng.choice(["movie", "show", "artist"]),
                        "artwork": art})
    out.append(rng.choice([5, "x", None]))
    return {"titles": out}


def clients_for():
    out = []
    for _ in range(rng.randrange(0, 5)):
        out.append(rng.choice([{"status": {"free_space": rng.choice(NUMBERS)}}, {"status": "x"}, {}, 5,
                               {"status": {"free_space": rng.randrange(1, 10 ** 15)}}]))
    return {"clients": out}


# --- 2. fixture rows with one field mutated -----------------------------------------------------------
FIELDS = ["id", "kind", "phase", "title", "title_id", "state", "client_hint", "replaced", "seeding", "progress",
          "year", "covers", "version", "text", "size", "speed", "eta", "finished_at", "updated_at", "client_item",
          "outside", "pack"]
base_rows = support.scenario("mixed")
for i in range(1500):
    rows = copy.deepcopy(base_rows)
    for _ in range(rng.randrange(1, 4)):
        row = rng.choice(rows)
        field = rng.choice(FIELDS)
        if field == "phase" and rng.random() < 0.03:
            row[field] = rng.choice([["downloading"], {"a": 1}])
        elif rng.random() < 0.1:
            row.pop(field, None)
        else:
            row[field] = hostile_value()
    view = support.view(rows)
    add("mutated", KINDS[i % 3], view, support.titles(base_rows), support.clients(), fallback=without_bad_phase(view))

# --- 3. synthetic random views -------------------------------------------------------------------------
for i in range(2200):
    count = rng.choice([0, 1, 3, 8, 15, 25, 40, 70, 100])
    rows = [random_row(rng.choice([rng.randrange(1, 120), rng.randrange(1, 10)])) for _ in range(count)]
    if rng.random() < 0.05:
        rows.append(rng.choice([5, "x", None, [], {"id": 3}]))
    view = {"downloads": rows, "totals": {"speed": 1}}
    tb = titles_for(rows) if rng.random() < 0.9 else None
    cb = clients_for() if rng.random() < 0.9 else None
    vp = {"stale": True, "fetched": BASE - rng.randrange(6, 120)} if rng.random() < 0.15 else None
    tp = {"fetched": BASE - rng.randrange(0, 300)} if rng.random() < 0.3 else None
    add("synthetic", KINDS[i % 3], view, tb, cb, vp, tp, fallback=without_bad_phase(view))

# --- 4. malformed bodies ---------------------------------------------------------------------------------
MALFORMED = [None, 5, "x", [], {}, {"downloads": None}, {"downloads": "x"}, {"downloads": {}}, {"downloads": [5]},
             {"downloads": [[]]}, {"downloads": [None, {"id": 1}]}, {"titles": []}, {"clients": []}]
for view in MALFORMED + [{"downloads": []}]:
    for titles in [{"titles": None}, {"titles": [5]}, [], {"titles": [{"id": 1, "kind": "movie", "artwork": []}]}]:
        for clients in [{"clients": None}, {"clients": [{"status": None}]}, "x", {"clients": []}]:
            add("malformed", "all", view if view is not None else None, titles, clients,
                {"status": 500} if view is None else None)

# --- 5. caps and the size gate ----------------------------------------------------------------------------
GROUP_PHASE = {"downloading": "downloading", "queued": "waiting", "attention": "failed", "finished": "done"}
for group, phase in GROUP_PHASE.items():
    cap = 10 if group == "finished" else 20
    for count in (cap - 1, cap, cap + 1, 2 * cap + 3):
        rows = [dict(support.row(n, "Title %d" % n, phase=phase), title_id=5000 + n) for n in range(1, count + 1)]
        for kind in KINDS:
            add("caps", kind, support.view(rows), support.titles(rows), support.clients())

# Long titles crossing the 30 KiB gate: sweep the title length so the full answer lands on, just
# under and just over the limit, and the trimmed answer meets the live->partial flip.
for count in (60, 75, 99):
    for width in range(150, 201, 1):
        rows = []
        for n in range(1, count + 1):
            phase = ["downloading", "waiting", "failed", "done"][n % 4]
            rows.append(dict(support.scenario("active")[1], id=n, title=("T%d " % n) + "語" * (width - 4) + "x" * (n % 3),
                             phase=phase, title_id=5000 + n))
        add("size", "all", support.view(rows), support.titles(rows), support.clients())
        add("size", "movies", support.view(rows), None, support.clients(), None, {"status": 500})
for count in range(40, 100):
    rows = [dict(support.scenario("active")[1], id=n, title="Long title %d " % n + "語" * 120 + "a" * (count % 7),
                 phase=["downloading", "waiting", "failed", "done"][n % 4], title_id=5000 + n) for n in range(1, count + 1)]
    add("size", "all", support.view(rows), support.titles(rows), support.clients(),
        {"stale": count % 5 == 0, "fetched": BASE - count})
# The exact gate: pad titles one ASCII character at a time so the answer lands on the limit, one byte
# either side, and where one dropped item leaves the live answer within three bytes of the limit (Python
# then writes "partial" and ends over it). Every case near the limit is kept, and every 25th otherwise.
def gate_rows(extra):
    """99 rows whose answer encodes to 27357 bytes, plus extra bytes: each "y" of the shown rows 1-39 made
    "語" adds two bytes, made "é" one."""
    twos, one = divmod(extra, 2)
    rows = []
    for n in range(1, 100):
        chars = ["y"] * 195
        if n <= 39:
            take = min(195, twos)
            chars[:take] = ["語"] * take
            twos -= take
            if one and take < 195:
                chars[take], one = "é", 0
        phase = ["downloading", "waiting", "failed", "done"][n % 4]
        rows.append(dict(support.scenario("active")[1], id=n, title=("G%03d " % n) + "".join(chars),
                         phase=phase, title_id=5000 + n, finished_at=support.stamp(-n * 60)))
    return rows


near = {"on": 0, "under": 0, "over": 0, "flip": 0}
limit = downloads.ANSWER_BYTES
for target in range(limit - 40, limit + 520):
    rows = gate_rows(target - 27357)
    view, titles = support.view(rows), support.titles(rows)
    probe = {"family": "gate", "kind": "all", "parts": {VIEW[0]: {"body": body(view)}, TITLES[0]: {"body": body(titles)},
                                                   CLIENTS[0]: {"body": body(support.clients())}}}
    want = oracle(probe)
    size = want["size"]
    if abs(size - limit) <= 3:
        key = "on" if size == limit else "under" if size < limit else (
            "flip" if want["answer"]["source"] == "partial" else "over")
        near[key] += 1
    probe["want"] = want
    CASES.append(probe)
print("gate", near)

# ids at the edges, and duplicates
for ids in ([1, 1, 2], [2 ** 53, 2 ** 53 + 1, 0, -1], [7, 7, 7, 8, 8], [10 ** 20, 3]):
    rows = [dict(support.row(i if isinstance(i, int) else 1, "Dup %s" % i), id=i) for i in ids]
    add("ids", "all", support.view(rows), support.titles([]), support.clients())

# --- golden side tables -------------------------------------------------------------------------------------
ROUTES = ["/tv/v2/downloads?type=all", "/tv/v2/downloads?type=movies", "/tv/v2/downloads?type=shows"]
for path in list(ROUTES):
    for i in range(len(path) + 1):
        for ch in ("", "x", "/", "?", "&", "%", "#", "\n", " ", "A", "é", "\u2028"):
            ROUTES.append(path[:i] + ch + path[i + 1:])
            ROUTES.append(path[:i] + ch + path[i:])
ROUTES += ["/tv/v2/downloads?type=ALL", "/tv/v2/downloads?type=%61ll", "", "/", "/tv/v2/downloads"]
routes = [[p, list(downloads.target(p)[1]) if downloads.target(p) else None] for p in sorted(set(ROUTES))]

prims = {"stamp": [], "note": [], "progress": [], "stage": [], "word": [], "whole": []}
for s in STAMPS + [rng.choice(STAMPS)[: rng.randrange(0, 30)] for _ in range(300)]:
    prims["stamp"].append([s, downloads.stamp(s)])
for t in NOTES + TEXTS:
    for raw in ({"text": t}, {"text": t, "phase": "stalled"}, {"text": t, "client_hint": "moving"}):
        prims["note"].append([body(raw), downloads.note_of(raw)])
for v in NUMBERS:
    prims["progress"].append([body({"progress": v}), downloads.progress_of({"progress": v})])
    for lo, hi in ((0, 9), (1, 2 ** 53), (1870, 2100)):
        prims["whole"].append([body({"v": v}), lo, hi, downloads.whole(v, lo, hi)])
for _ in range(1500):
    raw = random_row(1)
    if isinstance(raw.get("phase"), (list, dict)):
        continue
    stage = downloads.stage_of(raw)
    prims["stage"].append([body(raw), stage])
    prims["word"].append([body(raw), stage, downloads.status_word(raw, stage)])

d = downloads.Downloads(None, None, PAGE.plain, proxy.artwork, 5.0, secret=KEY)
ids = [[n, d.opaque(n)] for n in list(range(0, 300)) + [2 ** 53, 2 ** 53 - 1, 10 ** 12 + 7]]

# Partition metadata, read from the unchanged proxy source and module.
source = open(os.path.join(PKG, "proxy.py"), encoding="utf-8").read()
live_m = re.search(r"downloads_live = Catalog\([^)]*?DOWNLOADS_FRESH_SECONDS,\s*DOWNLOADS_STALE_SECONDS, (\d+)\)", source)
slow_m = re.search(r"downloads_slow = Catalog\([^)]*?DOWNLOADS_SLOW_FRESH_SECONDS,\s*STALE_SECONDS, (\d+)\)", source)
meta = {
    "path": downloads.PATH, "answer_bytes": downloads.ANSWER_BYTES,
    "live": [proxy.DOWNLOADS_FRESH_SECONDS, proxy.DOWNLOADS_STALE_SECONDS, int(live_m[1])],
    "slow": [proxy.DOWNLOADS_SLOW_FRESH_SECONDS, proxy.STALE_SECONDS, int(slow_m[1])],
    "no_store": "target == downloads.PATH" in source,
    "cors": "downloads.PATH) + explore.PATHS" in source,
    "live_specs": [[VIEW[0], VIEW[1]]], "slow_specs": [[TITLES[0], TITLES[1]], [CLIENTS[0], CLIENTS[1]]],
    "groups": [[g[0], g[1], list(g[2]), g[3]] for g in downloads.GROUPS],
}

golden = {"bodies": BODIES, "cases": CASES, "routes": routes, "prims": prims, "ids": ids, "meta": meta,
          "base": BASE}
with gzip.open(os.path.join(HERE, "golden.json.gz"), "wt", encoding="utf-8", compresslevel=9) as out:
    json.dump(golden, out, ensure_ascii=True, sort_keys=True, separators=(",", ":"), allow_nan=False)

families = {}
for c in CASES:
    w = c["want"]
    key = (c["family"], "error" if "error" in w else "503" if "status" in w else w["answer"]["source"])
    families[key] = families.get(key, 0) + 1
print("cases", len(CASES), "bodies", len(BODIES), "routes", len(routes),
      "prims", {k: len(v) for k, v in prims.items()}, "ids", len(ids))
for k in sorted(families):
    print("  %-10s %-8s %d" % (k[0], k[1], families[k]))
sizes = [c["want"]["size"] for c in CASES if "size" in c["want"]]
print("at limit", sum(1 for s in sizes if s == downloads.ANSWER_BYTES),
      "over limit", sum(1 for s in sizes if s > downloads.ANSWER_BYTES),
      "within 64 of limit", sum(1 for s in sizes if abs(s - downloads.ANSWER_BYTES) <= 64))
print("errors", sorted({c["want"]["error"] for c in CASES if "error" in c["want"]}))
print("meta", json.dumps(meta)[:300])
