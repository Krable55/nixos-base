"""The Downloads answer (downloads.v2): HolyArrs' Downloads screen, read only, normalized and bounded for the TV.

Upstream (HolyArrs @7e27952, all GET, all read with the key):
- downloads/view?limit=100&outside_limit=1: the newest 100 downloads, as the web's Downloads page reads them.
  Rows sent from a client's own list (client_item or outside) are dropped: they carry release names and no title.
- titles?brief=1: the Library's posters by title id, as the web's row-art.ts poster() takes them (artwork[0]).
- downloads/clients: the smallest positive status.free_space, as the web's Downloads status line shows it.

Groups are the web's status tabs: In progress (downloading, stalled, checking, importing), Waiting (queued,
paused), Problems (failed, decide) and Done (done, seeding), with stageOf() and statusWord() ported from
frontend/src/lib/downloads/status-tabs.ts. active_count is the web's sidebar badge: rows whose phase is on the
"Now" list (nowPhases in downloaders.ts). Music (kind artist) is dropped before anything is counted.

Never sent: release names, paths, hashes, trackers, Downloader names, kinds or ids, sources, requesters,
categories, live keys, refusal reasons, import folders, HolyArrs ids (download, title, slot) and any free text
from a Downloader. A row's id is a keyed digest of its download id, stable while the proxy runs.
"""
import calendar
import concurrent.futures
import hashlib
import hmac
import os
import re
import time

import explore

PATH = "/tv/v2/downloads"
ROUTE = re.compile(r"/tv/v2/downloads\?type=(all|movies|shows)")
KINDS = {"all": ("movie", "show"), "movies": ("movie",), "shows": ("show",)}
VIEW = ("downloads view", "/api/v1/downloads/view?limit=100&outside_limit=1")
TITLES = ("downloads titles", "/api/v1/titles?brief=1")
CLIENTS = ("downloads clients", "/api/v1/downloads/clients")
ANSWER_BYTES = 30 * 1024  # below the TV's 32 KiB read cap
# (id, heading, stages, item cap), in the order the TV shows them.
GROUPS = (
    ("downloading", "Downloading now", ("downloading", "stalled", "checking", "importing"), 20),
    ("queued", "Queued", ("queued", "paused"), 20),
    ("attention", "Needs attention", ("failed", "decide"), 20),
    ("finished", "Recently finished", ("done", "seeding"), 10),
)
PHASES = frozenset(("waiting", "downloading", "stalled", "paused", "failed", "vanished", "removed",
                    "waiting_to_import", "importing", "needs_a_decision", "import_refused", "done"))
NOW_PHASES = frozenset(("waiting", "downloading", "stalled", "paused", "waiting_to_import", "importing"))
# statusWord(): the web's status column words (en).
WORDS = {"checking": "Checking", "queued": "Queued", "paused": "Paused", "downloading": "Downloading",
         "stalled": "Stalled", "importing": "Importing", "seeding": "Seeding", "decide": "Review", "failed": "Failed"}
# statusHint(): the quiet sentence after the word.
HINTS = {"idle_seed": "Nobody is asking for it right now", "moving": "To a new folder"}
STALLED_HINT = "No data coming in; still trying"
# HolyArrs' own fixed row sentences (routes_downloads.go, DownloadViewOf). Only these, and the show line below,
# are passed on: any other text (a stall or failure reason, a cleanup reason) may come from a Downloader.
SENTENCES = frozenset((
    "Sent to the Downloader; waiting for it to start.",
    "The Downloader has it and will start it when there is room.",
    "Someone paused it in the Downloader. HolyArrs waits.",
    "Done; HolyArrs puts it in the library.",
    "The Downloader is done; HolyArrs will import it next.",
    "HolyArrs is putting the files in the library.",
    "The import could not finish on its own; see Needs a decision.",
    "The files were not what the name said; HolyArrs looks for another copy.",
    "The files were not what the name said; the copy already in the library stays.",
    "In the library.",
    "Another app took the files before HolyArrs could import them.",
    "Waiting for the files to arrive; HolyArrs will check again automatically.",
))
LABELS = r"S\d{2}E\d{2,4}(?:, S\d{2}E\d{2,4}){0,9}"
SHOW_LINE = re.compile(r"\d{1,4} of \d{1,4} episodes in the library(?:; %s needs? a decision)?"
                       r"(?:; %s looks? for another copy)?\." % (LABELS, LABELS))
PERCENT_LINE = re.compile(r"(?:100|[1-9]?[0-9])% done\.")
NOTE_CAP = 200
STAMP = re.compile(r"(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.\d{1,9})?(Z|[+-]\d{2}:\d{2})")
ETA_CAP = 30 * 24 * 3600
BYTES_CAP = 1 << 53  # exact in a JavaScript number


def target(path):
    """("downloads", (type,)) if path is exactly the downloads target, else None."""
    match = ROUTE.fullmatch(path)
    return ("downloads", match.groups()) if match else None


def whole(value, low, high):
    """value if it is an int (not a bool) within [low, high], else None."""
    return value if type(value) is int and low <= value <= high else None


def stamp(value):
    """An RFC 3339 time as UTC "YYYY-MM-DDTHH:MM:SSZ", or None."""
    match = STAMP.fullmatch(value) if isinstance(value, str) else None
    if not match:
        return None
    year, month, day, hour, minute, second = (int(part) for part in match.groups()[:6])
    if not (1970 <= year <= 2100 and 1 <= month <= 12 and 1 <= day <= 31 and hour < 24 and minute < 60
            and second < 61):
        return None
    zone = match[7]
    offset = 0 if zone == "Z" else (1 if zone[0] == "+" else -1) * (int(zone[1:3]) * 3600 + int(zone[4:]) * 60)
    try:
        seconds = calendar.timegm((year, month, day, hour, minute, second, 0, 0, 0)) - offset
    except (OverflowError, ValueError):
        return None
    return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(seconds))


def stage_of(raw):
    """stageOf() of status-tabs.ts."""
    if raw.get("client_hint") in ("checking", "moving"):
        return "checking"
    phase = raw.get("phase")
    if phase == "waiting":
        return "queued"
    if phase in ("paused", "stalled"):
        return phase
    if phase == "downloading":
        progress = raw.get("progress")
        return "importing" if isinstance(progress, (int, float)) and not isinstance(progress, bool) \
            and progress >= 1 else "downloading"
    if phase in ("waiting_to_import", "importing"):
        return "importing"
    if phase == "needs_a_decision":
        return "decide"
    if phase in ("failed", "vanished"):
        return "done" if raw.get("replaced") is True else "failed"
    if phase == "import_refused":
        return "failed"
    if phase == "done" and raw.get("state") == "seeding":
        return "seeding"
    return "done"


def partial_pack(raw):
    pack = raw.get("pack")
    if not isinstance(pack, dict):
        return False
    taken, total = whole(pack.get("taken"), 0, 100000), whole(pack.get("total"), 0, 100000)
    return taken is not None and total is not None and taken < total


def status_word(raw, stage):
    """statusWord() of status-tabs.ts."""
    if raw.get("phase") in ("failed", "vanished"):
        return "Failed"
    if stage in ("done", "seeding") and partial_pack(raw):
        return "Waiting for next episodes"
    if stage == "checking":
        return "Moving" if raw.get("client_hint") == "moving" else "Checking"
    if stage in WORDS:
        return WORDS[stage]
    return "Done · seeding" if raw.get("seeding") is True else "Done"


def note_of(raw):
    """statusHint() if it has one, else HolyArrs' own sentence for the row, else None."""
    hint = HINTS.get(raw.get("client_hint")) if isinstance(raw.get("client_hint"), str) else None
    if hint:
        return hint
    if raw.get("phase") == "stalled":
        return STALLED_HINT
    text = raw.get("text")
    if not isinstance(text, str) or len(text) > NOTE_CAP:
        return None
    if text in SENTENCES or SHOW_LINE.fullmatch(text) or PERCENT_LINE.fullmatch(text):
        return text
    return None


def progress_of(raw):
    value = raw.get("progress")
    if not isinstance(value, (int, float)) or isinstance(value, bool) or value != value:
        return 0
    return int(min(max(value, 0.0), 1.0) * 100)


class Downloads:
    """live(wanted, deadline) and slow(wanted, deadline) are Catalog.parts of two caches: the view changes by
    the second, posters and free space rarely. plain(value, limit) is NewPopular.plain; art is proxy.artwork."""

    def __init__(self, live, slow, plain, art, timeout, secret=None):
        self.live, self.slow, self.plain, self.art, self.timeout = live, slow, plain, art, timeout
        self.secret = secret or os.urandom(32)

    def opaque(self, number):
        digest = hmac.new(self.secret, b"download:%d" % number, hashlib.sha256).hexdigest()
        return "dl-" + digest[:16]

    def answer(self, kind):
        """The answer for one type, or None if the view cannot be read (no fresh or stale copy)."""
        deadline = time.monotonic() + self.timeout
        with concurrent.futures.ThreadPoolExecutor(1) as pool:
            slow = pool.submit(self.slow, [TITLES + (self.posters,), CLIENTS + (self.free,)], deadline)
            parts = self.live([VIEW + (self.rows,)], deadline)
            parts.update(slow.result())
        if VIEW[0] not in parts:
            return None
        return self.build(kind, parts)

    def build(self, kind, parts):
        _, rows, _ = parts[VIEW[0]]
        posters = parts[TITLES[0]][1] if TITLES[0] in parts else {}
        free = parts[CLIENTS[0]][1] if CLIENTS[0] in parts else None
        partial = TITLES[0] not in parts or CLIENTS[0] not in parts
        head = explore.envelope(kind, parts, partial)
        wanted = KINDS[kind]
        answer = dict(head, active_count=sum(1 for row in rows if row["now"]))
        if free:
            answer["free_bytes"] = free
        groups = []
        for ident, heading, stages, cap in GROUPS:
            found = [row for row in rows if row["item"]["stage"] in stages and row["item"]["kind"] in wanted]
            if ident == "finished":  # newest first; a row with no time goes last
                found.sort(key=lambda row: row["item"].get("finished_at", ""), reverse=True)
            items = []
            for row in found[:cap]:
                item = dict(row["item"])
                poster = posters.get(row["title"])
                if poster:
                    item["poster"] = poster
                items.append(item)
            groups.append({"id": ident, "heading": heading, "count": len(found), "items": items})
        answer["groups"] = groups
        return self.fit(answer)

    @staticmethod
    def fit(answer):
        """Drop items from the end, finished first, until the answer encodes within ANSWER_BYTES. Counts stay."""
        trimmed = False
        order = [group for group in reversed(answer["groups"])]
        while len(explore.encode(answer)) > ANSWER_BYTES:
            group = next((group for group in order if group["items"]), None)
            if group is None:
                break
            group["items"].pop()
            trimmed = True
        if trimmed and answer["source"] == "live":
            answer["source"] = "partial"
        return answer

    def rows(self, raw):
        """The view -> the cached rows (public items plus the title id and badge flag kept inside), or None."""
        if not isinstance(raw, dict) or not isinstance(raw.get("downloads"), list):
            return None
        out, seen = [], set()
        for row in explore.objects(raw["downloads"]):
            entry = self.row(row)
            if entry and entry["item"]["id"] not in seen:
                seen.add(entry["item"]["id"])
                out.append(entry)
        return out

    def row(self, raw):
        if raw.get("client_item") is True or raw.get("outside") is True:
            return None
        number = whole(raw.get("id"), 1, BYTES_CAP)
        kind, phase = raw.get("kind"), raw.get("phase")
        if number is None or kind not in ("movie", "show") or phase not in PHASES or phase == "removed":
            return None
        name = self.plain(raw.get("title"), 200)
        if not name:
            return None  # never fall back to the release name
        stage = stage_of(raw)
        item = {"id": self.opaque(number), "kind": kind, "title": name, "stage": stage,
                "label": status_word(raw, stage), "progress": progress_of(raw)}
        year = whole(raw.get("year"), 1870, 2100)
        if year:
            item["year"] = year
        if kind == "show":
            covers = self.plain(raw.get("covers"), 80)
            if covers:
                item["covers"] = covers
        version = self.plain(raw.get("version"), 32)
        if version:
            item["version"] = version
        note = note_of(raw)
        if note:
            item["note"] = note
        size = whole(raw.get("size"), 1, BYTES_CAP)
        if size:
            item["size"] = size
        if stage == "downloading":
            speed = whole(raw.get("speed"), 1, BYTES_CAP)
            if speed:
                item["speed"] = speed
            eta = whole(raw.get("eta"), 0, ETA_CAP)
            if eta is not None:
                item["eta"] = eta
        if stage in ("done", "seeding"):
            finished = stamp(raw.get("finished_at")) or stamp(raw.get("updated_at"))
            if finished:
                item["finished_at"] = finished
        title = whole(raw.get("title_id"), 1, BYTES_CAP)
        return {"item": item, "title": title, "now": phase in NOW_PHASES}

    def posters(self, raw):
        """The brief Library list -> {title id: local poster path}, or None if unusable."""
        if not isinstance(raw, dict) or not isinstance(raw.get("titles"), list):
            return None
        out = {}
        for title in explore.objects(raw["titles"]):
            number, artwork = whole(title.get("id"), 1, BYTES_CAP), title.get("artwork")
            if number is None or title.get("kind") not in ("movie", "show") or not isinstance(artwork, list):
                continue
            poster = self.art(artwork[0]) if artwork else None
            if poster:
                out[number] = poster
        return out

    def free(self, raw):
        """The Downloaders -> the smallest positive free space in bytes, 0 if none reports one, or None."""
        if not isinstance(raw, dict) or not isinstance(raw.get("clients"), list):
            return None
        sizes = []
        for client in explore.objects(raw["clients"]):
            status = client.get("status")
            size = whole(status.get("free_space"), 1, BYTES_CAP) if isinstance(status, dict) else None
            if size:
                sizes.append(size)
        return min(sizes) if sizes else 0
