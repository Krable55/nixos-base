"""The New & Popular answers (new.v2): HolyArrs Explore "new", normalized and bounded for the TV.

Upstream shape of GET /api/v1/explore/new?type=T&page=N (one ExploreNew page):
{"building": bool, "more": bool, "hero": [ItemView...] (page 0), "rail", "services_set": bool, "rows": [{"id": "np_*"
(np_watching, np_acclaimed, np_services, np_episodes, np_picks, np_series, np_cinema, np_genre, np_world),
"title", "subtitle"?, "items": [ItemView...]}...]}. An ItemView is home.v2's, and may carry "following": bool,
"fresh" and a chart "rank". Anything else (rail, services_set, following ...) is never sent.

A hero badge is not an upstream field. It is derived as HolyArrs @7e27952 heroWhy does, one badge only:
"New season" (a show whose fresh strip is new_season), else "#<rank> on <service>" for a streaming rank of 1 to 10
(at most 24 characters, the service name cut to fit), else "New this week" for any fresh strip that is not
"coming", else none. The six real fresh kinds are new_episode, new_season, recently_added, coming, season_coming
and new_release.
"""
import functools
import html
import re
import time

import explore

VIEWS = ("new", "newpage")
PATHS = ("/tv/v2/new", "/tv/v2/new/rows")
FIRST_BYTES = 256 * 1024  # the contract's hard limits
PAGE_BYTES = 128 * 1024
FIRST_ROWS = 5
PAGE_ROWS = 4
HERO_CAP = 6
RANKED = {"np_top_shows": "show", "np_top_movies": "movie"}
ROW_ID = re.compile(r"np_[a-z0-9_]{1,40}")
KINDS = {"all": ("movie", "show"), "movies": ("movie",), "shows": ("show",)}
MARKUP = re.compile(r"<[^<>]*>")


class Pending(Exception):
    """A page that must not be kept (building, or rows without a hero). Carries the parsed value.

    Raised inside a cache call, so nothing is stored and no older copy is dropped or served for it.
    """

    def __init__(self, value):
        super().__init__("pending")
        self.value = value


BADGE_CAP = 24


def hero_badge(raw, title, extra, plain=None):
    """HolyArrs heroWhy: the one reason shown under a hero title, or None. raw is the upstream ItemView.

    plain(value, limit) sanitizes the service name; without it the name is only trimmed.
    """
    fresh = extra.get("fresh")
    kind = fresh["kind"] if fresh else ""
    if title["kind"] == "show" and kind == "new_season":
        return "New season"
    streaming = raw.get("streaming")
    if isinstance(streaming, dict):
        rank, name = streaming.get("rank"), streaming.get("name")
        if type(rank) is int and 1 <= rank <= explore.RANKED_CAP:
            lead = "#%d on " % rank
            name = plain(name, BADGE_CAP - len(lead)) if plain else " ".join(str(name or "").split())
            name = name[:BADGE_CAP - len(lead)].strip()
            if name:
                return lead + name
    if fresh and kind != "coming":
        return "New this week"
    return None


def spec(parse, kind, number):
    return ("explore new %s %d" % (kind, number), "/api/v1/explore/new?type=%s&page=%d" % (kind, number), parse)


def encode(answer):
    return explore.encode(answer)


def referenced(answer):
    entries = list(answer.get("hero", [])) + [entry for row in answer["rows"] for entry in row["items"]]
    return {entry["id"] for entry in entries}


def fit(answer, limit):
    """Drop rows from the end, then titles that no reference needs, until the answer encodes within limit."""
    def pruned(rows):
        out = dict(answer, rows=rows)
        used = referenced(out)
        out["titles"] = {ident: held for ident, held in answer["titles"].items() if ident in used}
        return out

    rows = list(answer["rows"])
    out = pruned(rows)
    if len(encode(out)) <= limit:
        return out
    while rows and len(encode(out)) > limit:
        rows.pop()
        out = pruned(rows)
    if len(rows) < len(answer["rows"]) and out["source"] == "live":
        out["source"] = "partial"
    return out


class NewPopular:
    """Uses the Explore object's title parsing, text and art normalizers, caches and loader."""

    def __init__(self, source, now=time.time, load=None):
        """load is Catalog.load: a 400 or 404 from HolyArrs is then an outage (stale copy, else 503), not a 404."""
        self.explore, self.now = source, now
        self.load = load or source.load

    def plain(self, value, limit):
        """Plain text of value: markup and control characters removed, and "" if any of it may be a private
        address or a credential (such text is omitted whole)."""
        text = self.explore.text(value, explore.JSON_UNITS)
        for _ in range(3):  # an entity may spell a tag, and a tag may hide in another
            text = MARKUP.sub(" ", html.unescape(text))
        text = " ".join(text.replace("<", " ").replace(">", " ").split())
        return "" if explore.PRIVATE.search(text) else self.explore.text(text, limit)

    def title(self, raw):
        """explore.title() of an ItemView whose text fields are plain and public; None without a usable name."""
        item = dict(raw, name=self.plain(raw.get("name"), 200), overview=self.plain(raw.get("overview"), explore.JSON_UNITS))
        genres = raw.get("genres")
        item["genres"] = [self.plain(g, 24) for g in genres] if isinstance(genres, list) else []
        fresh = raw.get("fresh")
        if isinstance(fresh, dict):
            item["fresh"] = dict(fresh, text=self.plain(fresh.get("text"), 24))
        return self.explore.title(item)

    def entries(self, value):
        return [entry for entry in map(self.title, explore.objects(value)) if entry]

    def new(self, kind):
        """The page-0 answer, or None if HolyArrs cannot answer. Raises explore.Missing."""
        deadline = time.monotonic() + self.explore.timeout
        parts, pending = self.read(kind, 0, deadline)
        if pending is None and spec(None, kind, 0)[0] not in parts:
            return None
        return self.build(kind, 0, parts, pending)

    def newpage(self, kind, number):
        """A later page, read after page 0 so that HolyArrs removes its duplicates. Same returns as new()."""
        number = int(number)
        deadline = time.monotonic() + self.explore.timeout
        parts, pending = self.read(kind, 0, deadline)
        if pending is None and spec(None, kind, 0)[0] not in parts:
            return None  # without page 0 the later page could repeat it
        if pending is not None and pending.building:  # nothing to place a later page after yet
            empty = Value({"building": True, "more": False, "hero": [], "rows": []}, "")
            return self.build(kind, number, {}, empty)
        parts_n, pending_n = self.read(kind, number, deadline)
        if pending_n is None and spec(None, kind, number)[0] not in parts_n:
            return None
        return self.build(kind, number, {**parts, **parts_n}, pending_n)

    def read(self, kind, number, deadline):
        """(cache parts, the unkept page if upstream gave one). Raises explore.Missing."""
        wanted = spec(functools.partial(self.parse, kind, number), kind, number)
        try:
            return self.explore.browsed([wanted], deadline, self.load), None
        except Pending as pending:
            return {}, Value(pending.value, wanted[0])

    def build(self, kind, number, parts, pending):
        name = spec(None, kind, number)[0]
        if pending is not None:
            page, partial = pending.page, True
            stamp = {name: (self.now(), page, False)}
        else:
            page, partial = parts[name][1], False
            stamp = {name: parts[name]}
        if number > 0:
            zero = spec(None, kind, 0)[0]
            if zero in parts:
                stamp[zero] = parts[zero]
        head = explore.envelope(kind, stamp, partial or page["building"] or
                                (number == 0 and not page["hero"] and bool(page["rows"])))
        titles = {}
        rows = explore.assemble(page["rows"][:FIRST_ROWS if number == 0 else PAGE_ROWS], titles)
        answer = dict(head, building=page["building"])
        if number == 0:
            hero = [dict(explore.reference(titles, ident, title), **extra) for ident, title, extra in page["hero"]]
            answer.update(titles=titles, hero=hero, rows=rows, more=page["more"])
        else:
            answer.update(page=number, titles=titles, rows=rows, more=page["more"] and number < explore.LAST_PAGE)
        if page["building"]:
            answer["source"] = "partial"
        return fit(answer, FIRST_BYTES if number == 0 else PAGE_BYTES)

    @staticmethod
    def kept(answer):
        """Whether the answer may be cached by a client or proxy: not building, not rows with an empty hero."""
        if answer["building"]:
            return False
        return not ("hero" in answer and not answer["hero"] and answer["rows"])

    def parse(self, kind, number, raw):
        """One upstream page -> the value that is cached, or None if unusable. Raises Pending if it is not to be kept."""
        if not isinstance(raw, dict) or not isinstance(raw.get("rows"), list):
            return None
        wanted = KINDS[kind]
        hero, rows, seen = [], [], set()
        if number == 0:
            for item in explore.objects(raw.get("hero")):
                entry = self.title(item)
                if not entry or entry[1]["kind"] not in wanted or entry[0] in {h[0] for h in hero}:
                    continue
                if len(hero) < HERO_CAP:
                    ident, title, extra = entry
                    badge = hero_badge(item, title, extra, self.plain)
                    hero.append((ident, title, dict(extra, badge=badge) if badge else extra))
        for item in explore.objects(raw["rows"]):
            ident, heading = item.get("id"), self.plain(item.get("title"), 60)
            if not isinstance(ident, str) or not ROW_ID.fullmatch(ident) or ident in seen or not heading:
                continue
            ranked = ident in RANKED
            if ranked and RANKED[ident] not in wanted:
                continue
            first, cap = {}, explore.RANKED_CAP if ranked else explore.ITEM_CAP
            for entry in self.entries(item.get("items")):
                if entry[1]["kind"] not in wanted or (ranked and entry[1]["kind"] != RANKED[ident]):
                    continue
                first.setdefault(entry[0], entry)
            entries = list(first.values())[:cap]
            if not entries:
                continue
            if ranked:
                entries = [(i, t, dict(e, rank=n)) for n, (i, t, e) in enumerate(entries, 1)]
            meta = {"type": ident, "layout": "ranked" if ranked else "wide", "heading": heading}
            subtitle = self.plain(item.get("subtitle"), 80)
            if subtitle:
                meta["subtitle"] = subtitle
            seen.add(ident)
            rows.append((ident, meta, entries))
        value = {"building": raw.get("building") is True, "more": raw.get("more") is True, "hero": hero,
                 "rows": rows}
        if value["building"] or (number == 0 and rows and not hero):
            raise Pending(value)
        return value


class Value:
    """An unkept page, shaped as build() reads it."""

    def __init__(self, page, name):
        self.page, self.name = page, name
        self.building = page["building"]
