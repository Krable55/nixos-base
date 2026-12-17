"""The title.v2 answers: one movie or show page, and one season of a show, for the TV's Title screen.

Read only, by TMDB id. Upstream (HolyArrs @7e27952): metadata/{kind}/{id} (required), and, each optional,
extras, more-from, reviews, the lead actor's people page and the Library title. Only the fields named here
are copied. Never sent: file and folder paths, release names, who asked, tags, ids of the Library, YouTube keys,
follows. Title history is not read: HolyArrs gives it only to people who manage the Library.
"""
import functools
import hashlib
import hmac
import re
import threading
import time

import explore
import search

ROUTES = (("title", re.compile(r"/tv/v2/title/(movie|show):([1-9][0-9]{0,17})")),
          ("season", re.compile(r"/tv/v2/title/show:([1-9][0-9]{0,17})/season/(0|[1-9][0-9]{0,2})")))
PREFIX = "/tv/v2/title/"
DEADLINE = 5.0  # a whole request; the TV gives up after 6 s
BYTES = 120 * 1024  # row items are dropped here: below the contract's hard 128 KiB
SEASON_BYTES = 120 * 1024  # trailing episodes are dropped here
# A title page costs up to 6 upstream calls: two pages at once, then about one a second.
BUCKET_CAPACITY, BUCKET_RATE = 24, 6
FETCHES = 12

ROW_CAP = 18
CAST_CAP, CREW_CAP, TRAILER_CAP, BACKDROP_CAP = 20, 2, 12, 4
REVIEW_CAP, AUTHOR_CAP = 3, 40
SEASON_CAP, EPISODE_CAP = 100, 200
STUDIO_CAP = 3
SCORES = {"imdb": 10, "rt_critics": 100, "rt_audience": 100, "metacritic": 100}  # source -> its scale
DAY = re.compile(r"[0-9]{4}-[0-9]{2}-[0-9]{2}")
PERSON = re.compile(r"(?:tmdb:)?([1-9][0-9]{0,17})")
COUNTRY = re.compile(r"[A-Z]{2}")
LANGUAGE = re.compile(r"[a-z]{2,3}")
STATES = {"in_library": "available", "better_wanted": "available", "chosen": "downloading",
          "downloading": "downloading", "stalled": "downloading", "importing": "downloading", "wanted": "missing",
          "searching": "missing", "held": "missing", "rejected": "missing", "failed": "attention",
          "needs_a_decision": "attention", "not_out_yet": "upcoming"}


def target(path):
    """(view name, its arguments) if path is exactly a title.v2 request target, else None."""
    for name, pattern in ROUTES:
        match = pattern.fullmatch(path)
        if match:
            return name, match.groups()
    return None


def label(stage, kind, ident):
    """The part name, for the cache and the log: keyed, so the log does not tell which titles were opened."""
    digest = hmac.new(search.SALT, ("%s:%s" % (kind, ident)).encode(), hashlib.sha256).hexdigest()[:16]
    return "title %s %s" % (stage, digest)


def whole(value, low, high):
    """value if it is an integer from low to high, else None."""
    return value if type(value) is int and low <= value <= high else None


def number(value, high):
    """value with one decimal if it is a number above 0 and at most high, else None."""
    return round(value, 1) if type(value) in (int, float) and 0 < value <= high else None


def day(value):
    return value[:10] if isinstance(value, str) and DAY.fullmatch(value[:10]) else None


def given(**fields):
    """The fields that have a value."""
    return {name: value for name, value in fields.items() if value not in (None, "", [], {})}


class Titles(search.Search):
    """Answers title requests from a Catalog of its own, with the limits of Search but its own bucket and slots.

    source is the Explore object; page is NewPopular, whose title() and plain() clean free text.
    """

    def __init__(self, catalog, source, page, clock, error, deadline=DEADLINE):
        super().__init__(catalog, None, source, clock, error, deadline)
        self.page = page
        self.bucket = search.Bucket(BUCKET_CAPACITY, BUCKET_RATE, clock)
        self.slots = threading.BoundedSemaphore(FETCHES)

    # Requests.

    def title(self, kind, ident):
        """The page of one title. Raises search.Rejected (429, 503) and explore.Missing."""
        until = time.monotonic() + self.deadline
        base = "/api/v1/metadata/%s/%s" % (kind, ident)
        main = self.main(kind, ident)
        names = {stage: label(stage, kind, ident) for stage in
                 ("extras", "more_from", "reviews", "people", "library")}
        parts = self.gather([
            main,
            (names["extras"], "/api/v1/extras/%s/%s" % (kind, ident), self.extras),
            (names["more_from"], base + "/more-from", functools.partial(self.more_from, kind, ident)),
            (names["reviews"], base + "/reviews", self.reviews)], until)
        found = parts[main[0]][1]
        second = []
        if found["lead"]:
            second.append((names["people"], "/api/v1/people/%s?role=actor&sort=popular&page_size=24&page=1"
                           % found["lead"]["number"], functools.partial(self.known_for, kind, ident)))
        if found["title_id"]:
            second.append((names["library"], "/api/v1/titles/%d" % found["title_id"],
                           functools.partial(self.library, kind)))
        if second:
            parts.update(self.optional(second, until))
        held = {stage: parts[name][1] for stage, name in names.items() if name in parts}
        partial = len(parts) < 4 + len(second)
        rows = self.rows(found, held)
        titles = {}
        listed = explore.assemble(rows, titles)
        answer = {**explore.envelope(kind, parts, partial), "id": "%s:%s" % (kind, ident), **found["answer"]}
        scores = held.get("extras")
        if scores:
            answer["scores"] = scores
        library = dict(held.get("library") or {})
        if found["quality"]:
            library["quality"] = found["quality"]
        if found["title_id"]:
            answer["library"] = library
        if held.get("reviews"):
            answer["reviews"] = held["reviews"]
        return explore.fit({**answer, "titles": titles, "rows": listed}, BYTES)

    def season(self, ident, wanted):
        """One season of a show. Raises search.Rejected (429, 503) and explore.Missing."""
        until = time.monotonic() + self.deadline
        wanted = int(wanted)
        main = self.main("show", ident)
        parts = self.gather([main], until)
        title_id = parts[main[0]][1]["title_id"]
        name = label("season %d" % wanted, "show", ident)
        calls = [(name, "/api/v1/metadata/show/%s/seasons/%d" % (ident, wanted),
                  functools.partial(self.episodes, wanted), True)]
        owned = label("files %d" % wanted, "show", ident)
        if title_id:
            calls.append((owned, "/api/v1/titles/%d/episodes?season=%d&files=1" % (title_id, wanted),
                          functools.partial(self.files, wanted)))
        parts.update(self.gather(calls, until))
        files = parts[owned][1] if owned in parts else {}
        listed = [dict(episode, **files.get(episode["number"], {})) for episode in parts[name][1]]
        partial = bool(title_id) and owned not in parts
        answer = {**explore.envelope("show", parts, partial), "id": "show:" + ident, "season": wanted,
                  "count": len(listed), "episodes": listed}
        if title_id and owned in parts:
            answer["available"] = sum(episode.get("state") == "available" for episode in listed)
        while len(explore.encode(answer)) > SEASON_BYTES:
            answer["episodes"] = answer["episodes"][:len(answer["episodes"]) * 3 // 4]
            if answer["source"] == "live":
                answer["source"] = "partial"
        return answer

    # Upstream calls.

    def main(self, kind, ident):
        return (label("page", kind, ident), "/api/v1/metadata/%s/%s?region=%s" % (kind, ident, explore.REGION),
                functools.partial(self.details, kind, ident), True)

    def gather(self, calls, until):
        """The parts of calls, of which the first is required. Raises Rejected or explore.Missing."""
        name = calls[0][0]
        with self.lock:
            before = self.refusals[name]
        parts = self.optional(calls, until)
        if name not in parts:
            with self.lock:
                refused = self.refusals[name] > before
            raise search.Rejected(429 if refused else 503)
        return parts

    def optional(self, calls, until):
        """Whatever parts can be had by then. A call is (name, upstream path, parse) and True if a 404 is final."""
        return self.catalog.cached([(call[0], functools.partial(self.fetch, *call)) for call in calls], until)

    def fetch(self, name, path, parse, final=False):
        """One upstream call, if the limits allow it."""
        try:
            return super().fetch(name, path, parse)
        except self.error as error:
            if final and error.status in (400, 404):
                raise explore.Missing from None
            raise

    # Parsers: one upstream answer -> the normalized value that is cached, or None if unusable.

    def picture(self, value, size):
        path = self.source.art(value)
        return explore.TMDB_SIZE.sub("/img/t/%s/" % size, path) if path else None

    def details(self, kind, ident, raw):
        if not isinstance(raw, dict) or raw.get("kind") != kind or raw.get("tmdb_id") != ident:
            return None
        if raw.get("hidden") is True:  # the key's owner hid it: home and search drop it too
            raise explore.Missing
        entry = self.page.title(raw)
        if not entry:
            return None
        plain, dates = self.page.plain, raw.get("dates") if isinstance(raw.get("dates"), dict) else {}
        answer = {"title": entry[1], **given(
            logo=self.picture(raw.get("logo"), "w500"), tagline=plain(raw.get("tagline"), 160),
            certification=plain(raw.get("rating"), 12),
            runtime=whole(raw.get("runtime_minutes"), 1, 2000) or whole(raw.get("episode_runtime"), 1, 2000),
            status=plain(raw.get("status"), 32),
            released=day(dates.get("theaters")) or day(dates.get("first_air")) or day(dates.get("digital")),
            ended=day(dates.get("last_air")) if kind == "show" else None,
            backdrops=[p for p in (self.picture(b, "w780") for b in self.listed(raw, "backdrops")) if p][:BACKDROP_CAP],
            studios=[s for s in (plain(s, 60) for s in self.listed(raw, "studios")) if s][:STUDIO_CAP],
            countries=[c for c in self.listed(raw, "origin_country") if self.code(c, COUNTRY)][:4],
            language=self.code(raw.get("original_language"), LANGUAGE),
            trailers=self.trailers(raw), cast=self.credits(raw, "actor", CAST_CAP),
            crew=self.credits(raw, "director", CREW_CAP) + self.credits(raw, "creator", CREW_CAP))}
        if kind == "movie":
            answer.update(given(budget=whole(raw.get("budget"), 1, 10 ** 12),
                                revenue=whole(raw.get("revenue"), 1, 10 ** 13)))
        else:
            answer["seasons"] = self.seasons(raw)
        score, votes = number(raw.get("score"), 10), whole(raw.get("votes"), 1, 10 ** 9)
        if score and votes:
            answer["members"] = {"value": score, "votes": votes}
        similar = [e for e in self.page.entries(raw.get("similar")) if e[0] != "%s:%s" % (kind, ident)]
        title_id = whole(raw.get("title_id"), 1, 10 ** 15)
        return {"answer": answer, "similar": similar[:ROW_CAP], "title_id": title_id,
                "quality": raw.get("quality") if raw.get("quality") in ("HD", "4K") else None,
                "lead": self.lead(raw)}

    @staticmethod
    def listed(raw, field):
        return raw[field] if isinstance(raw.get(field), list) else []

    @staticmethod
    def code(value, pattern):
        return value if isinstance(value, str) and pattern.fullmatch(value) else None

    def trailers(self, raw):
        """Names and kinds only: the YouTube key never leaves the proxy. The preview route plays the main one."""
        out = []
        for video in explore.objects(raw.get("videos")):
            name, kind = self.page.plain(video.get("name"), 80), self.page.plain(video.get("type"), 24)
            if name and kind and len(out) < TRAILER_CAP:
                out.append({"name": name, "type": kind, "official": video.get("official") is True})
        return out

    def credits(self, raw, role, cap):
        out = []
        for person in explore.objects(raw.get("people")):
            name = self.page.plain(person.get("name"), search.PERSON_NAME_CAP)
            if person.get("role") != role or not name or len(out) == cap:
                continue
            match = PERSON.fullmatch(person["id"]) if isinstance(person.get("id"), str) else None
            out.append({"name": name, "role": role, **given(
                id="person:" + match[1] if match else None, character=self.page.plain(person.get("character"), 80),
                portrait=self.picture(person.get("profile"), "h632"))})
        return out

    def lead(self, raw):
        """The first actor with a TMDB id: the web's "More with" row."""
        for person in self.credits(raw, "actor", CAST_CAP):
            if "id" in person:
                return {"number": person["id"][len("person:"):], "name": person["name"],
                        "character": person.get("character")}
        return None

    def seasons(self, raw):
        out = []
        for season in explore.objects(raw.get("seasons")):
            wanted, count = whole(season.get("number"), 0, 999), whole(season.get("episode_count"), 0, 9999)
            if wanted is not None and count is not None and len(out) < SEASON_CAP:
                out.append({"number": wanted, "episodes": count, **given(year=whole(season.get("year"), 1870, 2100))})
        return out

    def extras(self, raw):
        """The outside scores, known sources only, on their own scale."""
        if not isinstance(raw, dict):
            return None
        out = {}
        for score in explore.objects(raw.get("scores")):
            source = score.get("source")
            top = SCORES.get(source) if isinstance(source, str) else None
            value = number(score.get("value"), top) if top and score.get("max") == top else None
            if value:
                out.setdefault(source, {"source": source, "value": value, "max": top})
        return [out[source] for source in SCORES if source in out]

    def more_from(self, kind, ident, raw):
        if not isinstance(raw, dict) or not isinstance(raw.get("items"), list):
            return None
        entries = [e for e in self.page.entries(raw["items"]) if e[0] != "%s:%s" % (kind, ident)]
        role = raw.get("role") if raw.get("role") in ("director", "creator") else None
        return {"person": self.page.plain(raw.get("person"), search.PERSON_NAME_CAP), "role": role,
                "entries": entries[:ROW_CAP]}

    def known_for(self, kind, ident, raw):
        """The lead's best known movies, else their movies. Their biography and dates are never read."""
        if not isinstance(raw, dict):
            return None
        listed = raw.get("known_for") or raw.get("movies")
        found = {}
        for movie in explore.objects(listed):
            entry = self.item("movie", movie)
            if entry and entry[0] != "%s:%s" % (kind, ident):
                found.setdefault(entry[0], entry)
        return list(found.values())[:ROW_CAP]

    def reviews(self, raw):
        """At most REVIEW_CAP reviews without spoilers, each cut between words."""
        if not isinstance(raw, dict) or not isinstance(raw.get("reviews"), (list, type(None))):
            return None
        out = []
        for review in explore.objects(raw.get("reviews")):
            author = self.page.plain(review.get("author"), AUTHOR_CAP)
            text = self.source.summary(self.page.plain(review.get("text"), explore.JSON_UNITS))
            if review.get("spoiler") is True or not author or not text or len(out) == REVIEW_CAP:
                continue
            out.append({"author": author, "text": text, **given(
                rating=number(review.get("rating"), 10), date=day(review.get("date")))})
        return out

    def library(self, kind, raw):
        """What the Library holds and how it is kept, in words and counts: no path, file, tag or person."""
        if not isinstance(raw, dict) or raw.get("kind") != kind:
            return None
        out = given(size_bytes=whole(raw.get("size_bytes"), 1, 10 ** 16), rules=self.page.plain(
            raw.get("pick_rules_name"), 40))
        out["keep_up_to_date"] = raw.get("keep_up_to_date") is True
        show = raw.get("show")
        if kind == "show" and isinstance(show, dict):
            out.update(given(network=self.page.plain(show.get("network"), 40),
                             status=self.page.plain(show.get("status"), 32),
                             season_choice=explore.token(show.get("season_choice")),
                             new_seasons=explore.token(show.get("new_seasons")),
                             episode_order=explore.token(show.get("episode_order"))))
            for field in ("episodes", "in_library", "missing", "downloading"):
                count = whole(show.get(field), 0, 99999)
                if count is not None:
                    out[field] = count
            counts = []
            for season in explore.objects(show.get("seasons")):
                wanted, held = whole(season.get("number"), 0, 999), whole(season.get("in_library"), 0, 9999)
                total = whole(season.get("episodes"), 0, 9999)
                if None not in (wanted, held, total) and len(counts) < SEASON_CAP:
                    counts.append({"number": wanted, "episodes": total, "in_library": held})
            out["seasons"] = counts
        return out

    def episodes(self, wanted, raw):
        if not isinstance(raw, dict) or raw.get("season") != wanted or not isinstance(
                raw.get("episodes"), (list, type(None))):
            return None
        out = {}
        for episode in explore.objects(raw.get("episodes")):
            count = whole(episode.get("number"), 0, 9999)
            if count is None or len(out) == EPISODE_CAP:
                continue
            out.setdefault(count, {"number": count, **given(
                title=self.page.plain(episode.get("name"), 120), runtime=whole(episode.get("runtime"), 1, 2000),
                aired=day(episode.get("air_day")), still=self.picture(episode.get("still"), "w780"),
                summary=self.source.summary(self.page.plain(episode.get("overview"), explore.JSON_UNITS)))})
        return list(out.values())

    def files(self, wanted, raw):
        """TMDB episode number -> its state and, if it has a file, that file's size and quality."""
        if not isinstance(raw, dict) or not isinstance(raw.get("episodes"), (list, type(None))):
            return None
        out = {}
        for episode in explore.objects(raw.get("episodes")):
            # A show with its own episode order keeps TMDB's numbers apart.
            season = episode.get("tmdb_season", episode.get("season"))
            count = whole(episode.get("tmdb_episode", episode.get("episode")), 0, 9999)
            slots = explore.objects(episode.get("slots"))
            if season != wanted or count is None or not slots:
                continue
            slot = next((s for s in slots if isinstance(s.get("file"), dict)), slots[0])
            state = slot.get("state")
            fields = given(state=STATES.get(state) if isinstance(state, str) else None)
            held = slot.get("file")
            if isinstance(held, dict):
                # The upstream File has no JSON names: its Go field names are the keys.
                quality = held.get("Quality") if isinstance(held.get("Quality"), dict) else {}
                fields.update(given(size_bytes=whole(held.get("Size"), 1, 10 ** 15),
                                    resolution=whole(quality.get("resolution"), 100, 9999),
                                    origin=self.page.plain(quality.get("source"), 16)))
            out.setdefault(count, fields)
        return out

    @staticmethod
    def rows(found, held):
        rows = [("similar", {"type": "similar", "layout": "wide", "heading": "More like this"}, found["similar"])]
        made = held.get("more_from")
        if made and made["person"] and made["role"]:
            rows.append(("more_from", {"type": "more_from", "layout": "wide", "heading": "More from " + made["person"],
                                       "subtitle": made["role"].capitalize()}, made["entries"]))
        lead = found["lead"]
        if lead and held.get("people"):
            words = "Lead actor" + (" · plays " + lead["character"] if lead["character"] else "")
            rows.append(("more_with", {"type": "more_with", "layout": "wide", "heading": "More with " + lead["name"],
                                       "subtitle": words}, held["people"]))
        return [row for row in rows if row[2]]
