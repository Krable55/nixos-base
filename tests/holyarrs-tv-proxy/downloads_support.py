"""A fake HolyArrs Downloads screen (upstream shapes of @7e27952) with private values marked SENTINEL.

Rows are DownloadRow objects as GET /api/v1/downloads/view answers them to a Library manager: every field a
row can carry is filled, so a test can prove which ones reach the TV. Titles are those whose posters the
design artifact already holds.
"""
import copy

from support import FakeUpstream, ProxyCase

VIEW = "/api/v1/downloads/view?limit=100&outside_limit=1"
TITLES = "/api/v1/titles?brief=1"
CLIENTS = "/api/v1/downloads/clients"
NOW = 1_796_328_000  # 2026-12-03T20:00:00Z
TB = 1024 ** 4

# Values that must never reach the TV, whatever the row.
SENTINELS = ("SENTINEL", "sentinel", "/data/", "5e471e1e0c0ffee0", "qbittorrent", "sabnzbd", "tracker.",
             "magnet:", "hak_")
PRIVATE_KEYS = ("name", "path", "hash", "tracker", "downloader", "downloader_kind", "downloader_id", "source_name",
                "source_id", "requested_by", "category", "live_key", "refused_why", "import_folder", "title_id",
                "episodes", "slot_state", "client_item", "outside", "clear_waiting", "text", "state", "phase")


def stamp(offset):
    import time
    return time.strftime("%Y-%m-%dT%H:%M:%S.123456789Z", time.gmtime(NOW + offset))


def row(number, title, kind="movie", phase="downloading", state="downloading", **extra):
    """One DownloadRow with every private field set."""
    value = {
        "id": number, "state": state, "label": "SENTINEL label", "text": "", "progress": 0.0, "speed": 0,
        "up_speed": 0, "seeds": 3, "peers": 9, "active": phase in ("waiting", "downloading", "stalled", "paused"),
        "phase": phase, "name": "%s.1080p.WEB.h264-SENTINELGRP" % title.replace(" ", "."),
        "title_id": 4000 + number, "title": title, "year": 2017, "version": "1080p", "downloader": "SENTINEL qBit",
        "path": "/data/torrents/SENTINELPATH/%d" % number, "downloader_kind": "qbittorrent", "protocol": "torrent",
        "size": 4_100_000_000, "started_at": stamp(-7200), "updated_at": stamp(-60), "slot_state": "downloading",
        "can_act": True, "kind": kind, "downloader_id": 7, "hash": "5e471e1e0c0ffee0%024d" % number,
        "category": "sentinel-movies", "requested_by": "SENTINEL person", "source_name": "SENTINEL source",
        "source_id": 3, "tracker": "tracker.sentinel.example", "live_key": "7:SENTINELLIVE%d" % number,
        "ratio": 0.4, "limits": {"ratio": -2, "minutes": -2},
    }
    value.update(extra)
    return value


def show(number, title, covers, episodes, **extra):
    lines = [{"slot_id": 900 + i, "season": 1, "episode": n, "label": "S01E%02d" % n, "name": "SENTINEL ep",
              "state": "downloading"} for i, n in enumerate(episodes)]
    return row(number, title, "show", covers=covers, episodes=lines, **extra)


def mixed():
    """Every group, the stalled and failed cases, and rows that must be left out (music, outside, untitled)."""
    rows = [
        show(31, "Blade Runner 2099", "S01E04 Mirror Rain", [4], progress=0.62, speed=2_400_000, eta=720,
             size=2_300_000_000, year=2026, text="62% done."),
        row(30, "Blade Runner 2049", progress=0.91, speed=5_100_000, eta=110, size=5_500_000_000, version="2160p",
            text="91% done."),
        show(29, "Fate/stay night [Unlimited Blade Works]", "S01E01-E12, 12 episodes", list(range(1, 13)),
             phase="stalled", state="stalled", progress=0.18, size=11_800_000_000, year=2014,
             text="No peers since 14:02 on tracker.sentinel.example."),
        row(28, "Blade II", phase="waiting_to_import", state="finished", progress=1.0, size=6_200_000_000,
            year=2002, slot_state="chosen", finished_at=stamp(-300),
            text="The Downloader is done; HolyArrs will import it next."),
        row(27, "Blade: Trinity", phase="waiting", state="queued", size=4_100_000_000, year=2004,
            text="The Downloader has it and will start it when there is room."),
        show(26, "Blade", "S01E05 Sacrifice", [5], phase="paused", state="paused", size=1_400_000_000,
             year=2011, text="Someone paused it in the Downloader. HolyArrs waits."),
        row(25, "Sling Blade", phase="failed", state="failed", progress=0.07, size=3_900_000_000, year=1996,
            slot_state="failed", text="Torrent error at /data/SENTINELPATH: tracker.sentinel.example said no."),
        row(24, "Dragon Blade", phase="needs_a_decision", state="finished", progress=1.0, year=2015,
            slot_state="needs_a_decision", finished_at=stamp(-5400),
            text="The import could not finish on its own; see Needs a decision."),
        row(23, "The Blade", phase="import_refused", state="finished", progress=1.0, year=1995,
            slot_state="rejected", refused_why="SENTINEL why: /data/SENTINELPATH/x.mkv",
            import_folder="/data/SENTINELFOLDER", finished_at=stamp(-9000),
            text="The files were not what the name said; HolyArrs looks for another copy."),
        row(22, "Blade Runner", phase="done", state="finished", progress=1.0, size=7_200_000_000, year=1982,
            slot_state="in_library", finished_at=stamp(-3 * 3600), text="In the library."),
        row(21, "Blade", phase="done", state="seeding", seeding=True, progress=1.0, size=5_800_000_000,
            year=1998, slot_state="in_library", finished_at=stamp(-26 * 3600), text="In the library."),
        row(20, "Drunken Blade", phase="failed", state="failed", replaced=True, progress=0.3, year=2025,
            slot_state="searching", updated_at=stamp(-30 * 3600), text="SENTINEL reason."),
        # Left out: music, a torrent from the client's own list, a row with no usable title.
        row(19, "SENTINEL Album", "artist", progress=0.5, album="SENTINEL album"),
        row(0, "Blade Runner 2049", client_item=True, outside=True, linked=True, progress=0.4),
        row(18, "<b>http://tracker.sentinel.example/x</b>", progress=0.2),
    ]
    return rows


def scenario(name):
    """The upstream rows of one named scenario."""
    every = {r["id"]: r for r in mixed()}
    picks = {
        "mixed": [r["id"] for r in mixed()],
        "active": [31, 30, 28, 19],
        "queued": [27, 26],
        "completed": [22, 21, 20],
        "failed": [29, 25, 24, 23],
        "empty": [],
    }[name]
    return [copy.deepcopy(every[n]) for n in picks]


def view(rows):
    """A view answer as HolyArrs sends it, with the client data a manager also gets."""
    return {"downloads": rows, "totals": {"speed": 7_500_000, "up_speed": 12},
            "clients": [{"id": 7, "name": "SENTINEL qBit", "error": "http://192.168.1.5:8080 SENTINEL"}],
            "outside_total": 1, "next_cursor": "", "outside_rest": {}, "revs": {"7": 42}, "boot": "SENTINELBOOT"}


POSTERS = {  # title name and kind -> HolyArrs artwork link (the artifact's poster files carry these TMDB ids)
    ("Blade Runner 2099", "show"): "171802", ("Blade Runner 2049", "movie"): "335984",
    ("Fate/stay night [Unlimited Blade Works]", "show"): "61415", ("Blade II", "movie"): "36586",
    ("Blade: Trinity", "movie"): "36648", ("Blade", "show"): "62798", ("Sling Blade", "movie"): "12498",
    ("Dragon Blade", "movie"): "300168", ("The Blade", "movie"): "42845", ("Blade Runner", "movie"): "78",
    ("Blade", "movie"): "36647", ("Drunken Blade", "movie"): "1553949",
}


def poster_name(kind, tmdb):
    return "%s%s0000000000000000000000000.jpg" % ("m" if kind == "movie" else "s", tmdb.rjust(7, "0"))


def titles(rows):
    """The brief Library list for the rows' titles (a cached poster each) plus a title nobody downloads."""
    out = [{"id": 1, "kind": "movie", "name": "Unrelated", "artwork": ["/api/v1/artwork/unrelated.jpg"],
            "slots": []}]
    for r in rows:
        tmdb = POSTERS.get((r["title"], r["kind"]))
        if tmdb:
            out.append({"id": r["title_id"], "kind": r["kind"], "name": r["title"],
                        "artwork": ["/api/v1/artwork/" + poster_name(r["kind"], tmdb)], "slots": []})
    return {"titles": out}


def clients(free=(29 * TB, 41 * TB)):
    return {"clients": [{"id": 7 + i, "name": "SENTINEL client %d" % i, "kind": "qbittorrent",
                         "protocol": "torrent", "controls": True, "torrent_controls": True,
                         "status": {"paused": False, "speed": 1, "free_space": size, "connection": "connected"}}
                        for i, size in enumerate(free)] +
            [{"id": 99, "name": "SENTINEL broken", "kind": "sabnzbd", "protocol": "usenet",
              "error": "dial tcp 10.0.0.9:8080: SENTINEL"}]}


class DownloadsCase(ProxyCase):
    """A fake HolyArrs serving one scenario, and the proxy under test with a settable clock."""

    def setUp(self):
        self.fake = FakeUpstream(self)
        self.ticks = [1000.0]

    def serve(self, rows, poster_list=True, free=True):
        self.fake.routes[VIEW] = {"json": view(rows)}
        if poster_list:
            self.fake.routes[TITLES] = {"json": titles(rows)}
        if free:
            self.fake.routes[CLIENTS] = {"json": clients()}

    def boot(self, **options):
        options.setdefault("now", lambda: NOW)
        options.setdefault("clock", lambda: self.ticks[0])
        return self.start(self.fake.url, **options)

    def get(self, path="/tv/v2/downloads?type=all", headers=None):
        import json
        status, head, body = self.request(path, headers=headers)
        return status, head, (json.loads(body) if body else None), body

    def calls(self, path):
        return sum(1 for seen, _ in self.fake.requests if seen == path)
