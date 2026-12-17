"""The home.v2 answers: HolyArrs Explore, normalized and bounded for the TV."""
import functools
import hashlib
import json
import re
import time

# The exact request targets: the only ones on this proxy that may carry a query.
ROUTES = (("home", re.compile(r"/tv/v2/home\?type=(all|movies|shows)")),
          ("page", re.compile(r"/tv/v2/home/rows\?type=(all|movies|shows)&page=([1-5])")),
          ("browse", re.compile(r"/tv/v2/browse\?type=(all|movies|shows)&"
                                r"(?:cat=([a-z0-9-]{1,40})|genre=([1-9][0-9]{0,5}))")),
          ("section", re.compile(r"/tv/v2/browse/section\?type=(all|movies|shows)&"
                                 r"section=(genres|moods|stories|worlds|eras|world|collections)")),
          ("new", re.compile(r"/tv/v2/new\?type=(all|movies|shows)")),
          ("newpage", re.compile(r"/tv/v2/new/rows\?type=(all|movies|shows)&page=([1-5])")))
PATHS = ("/tv/v2/home", "/tv/v2/home/rows", "/tv/v2/browse", "/tv/v2/browse/section", "/tv/v2/new",
         "/tv/v2/new/rows")
# Bytes at which trailing rows are dropped: below the contract's hard 256 and 128 KiB.
HOME_BYTES = 240 * 1024
PAGE_BYTES = 120 * 1024
BROWSE_BYTES = 120 * 1024  # below the contract's hard 128 KiB
LAST_PAGE = 5

HERO_CAP = 6
HOME_ROWS = 6
PAGE_ROWS = 4
# Tail pages that can lie within home and its five pages: (6 + 5 * 4) rows, four to a tail page.
TAIL_PAGES = 7
CREDIT_CAP = 120
ITEM_CAP = 20
RANKED_CAP = 10
STRIP_CAP = 12
SECTION_TILES = 60
HEADING_CAP = 32
BROWSE_ITEMS = 40  # a category: two rows of ITEM_CAP
GENRE_ROWS = 6
NAME_CAP = 60
CATEGORY = re.compile(r"[a-z0-9-]{1,40}")
KIND_TYPES = {"movie": "movies", "show": "shows"}
# The web asks per browser region and falls back to US; the TV sends none. head and tail need it
# too, to keep the streaming list's titles out of the rows under it. "services" must never be
# sent: on the head it overwrites the key owner's saved choice.
REGION = "US"
KICKERS = {"genres": ("genre", "Genre"), "moods": ("mood", "Mood"), "stories": ("story", "Story"),
           "worlds": ("world", "World"), "eras": ("era", "Era"), "world": ("around", "Around the world"),
           "collections": ("collection", "Collection")}
SUMMARY_CAP = 320
JSON_UNITS = 1 << 22  # more than any upstream answer holds: strip control characters without cutting
TOKEN = re.compile(r"[a-z_]{1,32}")
# Title field -> the one TMDB size sent for it.
ART_SIZES = (("poster", "w342"), ("backdrop", "w1280"), ("card_art", "w780"), ("card_logo", "w500"))
TMDB_SIZE = re.compile(r"/img/t/[a-z0-9]+/")
# Upstream words that may hold an address or a credential. Such text is omitted whole.
PRIVATE = re.compile(r"""(?ix) :// | www\. | \bhak_ | api/ | @ | \blocalhost\b | \.(?:local|lan|internal)\b
    | (?:\d{1,3}\.){3}\d{1,3} | [a-z0-9-]\.[a-z]{2,}/ | \bbearer\s
    | (?:key|token|secret|password|sig)\s*[=:] | (?=[A-Za-z_-]*\d)[A-Za-z0-9_-]{40,}""")
ASK_MARKS = {"asked": "requested", "approved": "requested", "turned_down": "declined", "available": "available"}


def objects(value):
    """The JSON objects in value, if it is a list."""
    return [entry for entry in value if isinstance(entry, dict)] if isinstance(value, list) else []


def token(value):
    return value if isinstance(value, str) and TOKEN.fullmatch(value) else None


def mark(raw):
    if raw.get("in_library") is True or (isinstance(raw.get("owned_on"), list) and raw["owned_on"]):
        return "available"
    ask = raw.get("ask")
    state = ask.get("state") if isinstance(ask, dict) else None
    return ASK_MARKS.get(state) if isinstance(state, str) else None


def slug(value):
    """value in the characters of an id, which starts with a letter or digit; at most 64."""
    return re.sub(r"[^a-z0-9_:-]+", "-", value.lower()).lstrip("_:-").rstrip("-")[:64]


def row_id(upstream):
    """An id matching ^[a-z0-9][a-z0-9_:-]{0,63}$ that depends on the upstream id alone.

    A usable upstream id is kept. A changed one gets a digest, so look-alikes stay distinct.
    """
    base = slug(upstream)
    if base == upstream and base:
        return base
    digest = hashlib.sha256(upstream.encode("utf-8", "surrogatepass")).hexdigest()[:10]
    return "%s-%s" % (base[:53] or "row", digest)


# Adapted from search-browse.ts (TILE_HUES, tileHue) of HolyArrs @7e27952, AGPL-3.0-only.
TILE_HUES = ("#d0202a", "#b3123e", "#8e1f4f", "#6d2a8a", "#c2410c", "#9f1d35", "#3f6a8a", "#b91c1c", "#7a1d6b",
             "#2c7a7b", "#c0263f", "#a3402b")


def tile_hue(name):
    """The tile's colour: FNV-1a over the lowercased name, the first UTF-16 unit of each code point."""
    h = 2166136261
    for char in name.lower():
        code = ord(char)
        if code > 0xFFFF:
            code = 0xD800 + ((code - 0x10000) >> 10)
        h = ((h ^ code) * 16777619) & 0xFFFFFFFF
    return TILE_HUES[h % len(TILE_HUES)]


def tile_id(wanted, kind, taken):
    """A strip tile id, numbered if another tile has it."""
    base = slug(wanted) or kind
    ident, number = base, 1
    while ident in taken:
        number += 1
        suffix = "-%d" % number
        ident = base[:64 - len(suffix)] + suffix
    return ident


def reference(titles, ident, title, extra=None):
    """Record a title once; a later copy fills only what the first lacked."""
    held = titles.setdefault(ident, dict(title))
    for name, value in title.items():
        if name not in held or (name == "summary" and not held[name]):
            held[name] = value
    return dict({"id": ident}, **(extra or {}))


def assemble(parsed, titles):
    """The rows, with their titles recorded in first-seen order."""
    return [dict({"id": row_id(upstream)}, **meta, items=[reference(titles, *entry) for entry in entries])
            for upstream, meta, entries in parsed]


def unique(rows, seen):
    """The rows whose upstream id is not in seen, which gains them. The ranked marker is not listed."""
    out = []
    for row in rows:
        if row[2] is not None and row[0] not in seen:
            seen.add(row[0])
            out.append(row)
    return out


def target(path):
    """(view name, its arguments) if path is exactly a v2 request target, else None."""
    for name, pattern in ROUTES:
        match = pattern.fullmatch(path)
        if match:
            return name, match.groups()
    return None


class Building(Exception):
    """HolyArrs is still building a Browse section. Raised inside a cache call, so nothing is kept."""


class Missing(Exception):
    """HolyArrs has no such category or genre: answered 404. Raised inside a cache call, so nothing is kept."""


def encode(answer):
    return json.dumps(answer, ensure_ascii=False, separators=(",", ":")).encode()


def fit(answer, limit):
    """Keep the most items per row, up to all of them, at which the answer encodes within limit.

    No row is dropped: pages are counted in rows, so a dropped row could never be asked for again.
    """
    if len(encode(answer)) <= limit:
        return answer

    def trimmed(count):
        rows = [dict(row, items=row["items"][:count]) for row in answer["rows"]]
        entries = answer.get("hero", []) + [entry for row in rows for entry in row["items"]]
        used = {entry["id"] for entry in entries}
        titles = {ident: title for ident, title in answer["titles"].items() if ident in used}
        source = "partial" if answer["source"] == "live" else answer["source"]
        return dict(answer, rows=rows, titles=titles, source=source)

    low, high = 1, ITEM_CAP - 1  # one item a row always fits
    while low < high:
        middle = (low + high + 1) // 2
        if len(encode(trimmed(middle))) <= limit:
            low = middle
        else:
            high = middle - 1
    return trimmed(low)


def why(raw, title, extra, taste):
    """The web's reason under a hero title: a new season, else two shared taste genres (one of a short taste)."""
    if title["kind"] == "show" and extra.get("fresh", {}).get("kind") == "new_season":
        return "New season"
    genres = raw.get("genres")
    if taste and isinstance(genres, list) and sum(g in genres for g in taste) >= min(2, len(taste)):
        return "Picked for you"
    return None


def filled(parsed, ranked):
    """The rows with each top_services marker filled, or removed when there is no list."""
    out = []
    for upstream, meta, entries in parsed:
        if entries is None:
            if not ranked:
                continue
            meta, entries = dict(meta, **ranked[0]), ranked[1]
        out.append((upstream, meta, entries))
    return out


def envelope(kind, parts, partial):
    """The fields shared by both v2 answers. generated_at is the oldest part's wall time."""
    stale = any(old for _, _, old in parts.values())
    stamp = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(min(fetched for fetched, _, _ in parts.values())))
    source = "stale" if stale else "partial" if partial else "live"
    return {"schema_version": 2, "generated_at": stamp, "source": source, "type": kind}


def head_spec(parse, kind):
    return "explore head " + kind, "/api/v1/explore/head?type=%s&region=%s" % (kind, REGION), parse


def tail_spec(parse, kind, number):
    return ("explore tail %s %d" % (kind, number),
            "/api/v1/explore/tail?type=%s&region=%s&page=%d" % (kind, REGION, number), parse)


class Explore:
    """cached(wanted, deadline) answers part name -> (wall time, value, is stale); text and art normalize fields.

    Home and its pages are one list of rows: the head's own rows, then the tail's, each once.
    Home holds the first HOME_ROWS of it and page n the PAGE_ROWS that follow page n - 1.
    """

    def __init__(self, cached, text, art, timeout=5.0, load=None, browsed=None):
        """load(name, path, parse) is Catalog.load, but raising Missing for a category or genre HolyArrs lacks:
        browsed(wanted, deadline, load) is cached() for browse parts, from a cache of their own (default: cached)."""
        self.cached, self.text, self.art, self.timeout, self.load = cached, text, art, timeout, load
        self.browsed = browsed or cached

    def window(self, kind, parts, end, deadline, requested=()):
        """(rows, more after them, complete, names of the tail parts read) up to at least end rows.

        parts holds the head and gains what is fetched. requested names what this request already
        asked for: it is not asked again. Not complete: a needed tail page is missing, so rows
        stops before the hole.
        """
        first = parts["explore head " + kind][1]
        requested, seen, used = set(requested), set(), []
        rows = unique(first["rows"], seen)
        more, asked = first["tail_rows"] > 0, 0
        while len(rows) < end and asked < TAIL_PAGES and (not used or more):
            name = tail_spec(self.tail, kind, asked)[0]
            if name not in parts and name not in requested:
                # Fetch together as many pages as full ones would need.
                count = min(-(-(end - len(rows)) // PAGE_ROWS), TAIL_PAGES - asked)
                wanted = [tail_spec(self.tail, kind, n) for n in range(asked, asked + count)]
                wanted = [spec for spec in wanted if spec[0] not in requested]
                requested.update(spec[0] for spec in wanted)
                parts.update(self.cached(wanted, deadline))
            if name not in parts:
                return rows, True, False, used
            rows += unique(parts[name][1]["rows"], seen)
            more = parts[name][1]["more"]
            used.append(name)
            asked += 1
        if asked == TAIL_PAGES:
            more = False
        return rows, more, True, used

    def home(self, kind):
        deadline = time.monotonic() + self.timeout
        head = head_spec(self.head, kind)
        tail = tail_spec(self.tail, kind, 0)
        strip = ("explore strip " + kind, "/api/v1/explore/strip?type=" + kind, functools.partial(self.strip, kind))
        top = ("explore top " + kind, "/api/v1/explore/service-top?type=%s&region=%s" % (kind, REGION), self.top)
        parts = self.cached([head, tail, strip, top], deadline)
        if head[0] not in parts:
            return None
        failed = any(spec[0] not in parts for spec in (tail, strip))  # the top list is extra: without it the row is dropped
        first = parts[head[0]][1]
        band = parts[strip[0]][1] if strip[0] in parts else None
        ranked = parts[top[0]][1]["row"] if top[0] in parts else None
        found = dict(parts)
        rows, more, complete, used = self.window(kind, found, HOME_ROWS, deadline, [tail[0]])
        parts.update((name, found[name]) for name in used)
        # A short home with a hole offers no pages: page 1 starts after a full home.
        more = complete and (len(rows) > HOME_ROWS or more)
        listed = rows[:HOME_ROWS]
        # The streaming row is extra, so that page numbers do not depend on its list.
        marker = next((n for n, row in enumerate(first["rows"]) if row[2] is None), None)
        if marker is not None and ranked:
            upstream, meta, _ = first["rows"][marker]
            listed.insert(marker, (upstream, dict(meta, **ranked[0]), ranked[1]))
        if not listed:
            return None
        titles = {}
        hero = [dict(reference(titles, ident, title), **extra) for ident, title, extra in first["hero"]]
        rows = assemble(listed, titles)
        if not hero:
            shown = [entry["id"] for row in rows for entry in row["items"]]
            hero = [{"id": next((i for i in shown if "backdrop" in titles[i]), shown[0])}]
        partial = failed or not complete or first["building"] or band["partial"]
        return fit({**envelope(kind, parts, partial), "titles": titles, "hero": hero,
                    "strip": band["tiles"] if band else [], "rows": rows, "more": more}, HOME_BYTES)

    def page(self, kind, number):
        number = int(number)
        start = HOME_ROWS + PAGE_ROWS * (number - 1)
        deadline = time.monotonic() + self.timeout
        head = head_spec(self.head, kind)
        parts = self.cached([head], deadline)
        if head[0] not in parts:
            return None
        found = dict(parts)
        rows, more, complete, used = self.window(kind, found, start + PAGE_ROWS, deadline)
        if not complete:
            return None
        parts.update((name, found[name]) for name in used)
        titles = {}
        listed = assemble(rows[start:start + PAGE_ROWS], titles)
        more = number < LAST_PAGE and (len(rows) > start + PAGE_ROWS or more)
        return fit({**envelope(kind, parts, parts[head[0]][1]["building"]), "page": number, "titles": titles,
                    "rows": listed, "more": more}, PAGE_BYTES)

    def browse(self, kind, cat, genre):
        """The browse.v2 answer for a category or a genre, or None if HolyArrs cannot answer. Raises Missing."""
        deadline = time.monotonic() + self.timeout
        if cat is not None:
            spec = ("browse cat %s %s" % (kind, cat), "/api/v1/explore/browse/category?type=%s&id=%s" % (kind, cat),
                    self.category)
        else:
            spec = ("browse genre %s %s" % (kind, genre), "/api/v1/explore/genre?type=%s&genre=%s" % (kind, genre),
                    self.genre)
        name = spec[0]
        parts = self.browsed([spec], deadline, self.load)
        if name not in parts:
            return None
        value = parts[name][1]
        titles = {}
        rows = assemble(value["rows"], titles)
        return fit({**envelope(kind, parts, value["partial"]), "name": value["name"], "titles": titles, "rows": rows,
                    "more": False}, BROWSE_BYTES)

    def section(self, kind, section):
        """The browse.v2 section answer, or None if HolyArrs cannot answer. Raises Missing for a section it lacks."""
        deadline = time.monotonic() + self.timeout
        index = ("browse index " + kind, "/api/v1/explore/browse?type=" + kind, functools.partial(self.index, kind))
        try:
            parts = self.browsed([index], deadline, self.load)
        except Missing:
            return None
        if index[0] not in parts:
            return None
        spec = ("browse section %s %s" % (kind, section),
                "/api/v1/explore/browse/section?type=%s&section=%s" % (kind, section),
                functools.partial(self.section_tiles, kind, section))
        building = False
        try:
            found = self.browsed([spec], deadline, self.load)
        except Building:
            found, building = {}, True
        fast = parts[index[0]][1]
        tiles = list(fast["tiles"]) if section == "genres" else []
        if spec[0] in found:
            tiles += found[spec[0]][1]
        elif not building and section != "genres":
            return None
        parts.update(found)
        taken, out = set(), []
        for base, tile in tiles:
            if len(out) == SECTION_TILES:
                break
            ident = tile_id(base, "browse", taken)
            taken.add(ident)
            out.append(dict(tile, id=ident))
        partial = fast["partial"] or (spec[0] not in found and not building)
        return {**envelope(kind, parts, partial), "section": section, "building": building,
                "sections": fast["sections"], "tiles": [
                    {name: tile[name] for name in ("id", "label", "hue", "art", "to")} for tile in out]}

    # Parsers: one upstream answer -> the normalized value that is cached, or None if unusable.

    def category(self, raw):
        if not isinstance(raw, dict) or not isinstance(raw.get("items"), list):
            return None
        name = self.text(raw.get("name"), NAME_CAP)
        if not name:
            return None
        first = {}
        for entry in self.entries(raw["items"]):
            first.setdefault(entry[0], entry)
        entries = list(first.values())[:BROWSE_ITEMS]
        rows = [("browse-1", {"type": "browse", "layout": "wide", "heading": name}, entries[:ITEM_CAP])]
        if len(entries) > ITEM_CAP:
            more = self.text("More in " + name, NAME_CAP)
            rows.append(("browse-2", {"type": "browse", "layout": "wide", "heading": more}, entries[ITEM_CAP:]))
        return {"name": name, "rows": rows if entries else [], "partial": False}

    def index(self, home, raw):
        """The sections list and the fast genre tiles of /explore/browse."""
        if not isinstance(raw, dict) or not isinstance(raw.get("tiles"), list):
            return None
        sections, seen = [], set()
        for entry in objects(raw.get("sections")):
            ident, heading = entry.get("id"), self.text(entry.get("title"), HEADING_CAP)
            if isinstance(ident, str) and ident in KICKERS and ident not in seen and heading:
                seen.add(ident)
                sections.append({"id": ident, "heading": heading})
        strict = {"movies": "movie", "shows": "show"}.get(home)
        tiles = [tile for tile in objects(raw["tiles"]) if strict is None or tile.get("kind") == strict]
        return {"sections": sections, "partial": raw.get("partial") is True,
                "tiles": self.grid_tiles(home, "genres", tiles)}

    def section_tiles(self, home, section, raw):
        if not isinstance(raw, dict) or not isinstance(raw.get("tiles"), list):
            return None
        if raw.get("building") is True:
            raise Building
        return self.grid_tiles(home, section, objects(raw["tiles"]))

    def grid_tiles(self, home, section, tiles):
        """(id base, tile without id) in upstream order, for the usable ones: a label, art and a target."""
        out = []
        for raw in tiles:
            label, path, to = self.text(raw.get("name"), HEADING_CAP), self.picture(raw), self.target(home, raw)
            if not label or not path or not to:
                continue
            key = re.sub(r"[^a-z0-9_]+", "-", (self.text(raw.get("category"), 64) or label).lower()).strip("-")
            out.append((section + ":" + key if key else section,
                        {"label": label, "hue": tile_hue(label), "art": path, "to": to}))
        return out

    def picture(self, tile):
        """The tile's art at the one size the TV uses, or None."""
        path = self.art(tile.get("backdrop"))
        return TMDB_SIZE.sub("/img/t/w780/", path) if path else None

    def genre(self, raw):
        if not isinstance(raw, dict) or not isinstance(raw.get("rows"), list) or not isinstance(raw.get("genre"), dict):
            return None
        name = self.text(raw["genre"].get("name"), NAME_CAP)
        if not name:
            return None
        rows = unique(self.rows_of(raw["rows"]), set())[:GENRE_ROWS]
        return {"name": name, "rows": rows, "partial": raw.get("partial") is True}

    def head(self, raw):
        if not isinstance(raw, dict) or not isinstance(raw.get("head"), list):
            return None
        count = raw.get("tail_rows")
        return {"rows": self.rows_of(raw["head"]),
                "tail_rows": count if type(count) is int and count >= 0 else 0,
                "building": raw.get("building") is True,
                "hero": self.hero(raw.get("hero"), raw.get("taste"))}

    def hero(self, value, taste):
        """(id, Title, extra reference fields) for at most HERO_CAP distinct titles."""
        taste = [g for g in taste if isinstance(g, str)] if isinstance(taste, list) else []
        picked = {}
        for raw in objects(value):
            entry = self.title(raw)
            if entry and len(picked) < HERO_CAP:
                ident, title, extra = entry
                badge = why(raw, title, extra, taste)
                picked.setdefault(ident, (ident, title, dict(extra, badge=badge) if badge else extra))
        return list(picked.values())

    def tail(self, raw):
        if not isinstance(raw, dict) or not isinstance(raw.get("rows"), list):
            return None
        return {"rows": self.rows_of(raw["rows"]), "more": raw.get("more") is True}

    def rows_of(self, value):
        return [row for row in map(self.row, objects(value)) if row]

    def row(self, raw):
        """(upstream id, row without id or items, entries), or None."""
        kind, heading = token(raw.get("type")), self.text(raw.get("title"), 60)
        if kind in (None, "hidden") or not heading or not isinstance(raw.get("id"), str):
            return None
        meta = {"type": kind, "layout": "wide", "heading": heading}
        subtitle = self.text(raw.get("subtitle"), 80)
        if subtitle:
            meta["subtitle"] = subtitle
        if kind == "top_services":
            return raw["id"], meta, None  # a marker: filled from the service's top list
        entries = self.entries(raw.get("items"))
        if not entries:
            return None
        # First copy of each title, at most ITEM_CAP.
        first = {}
        for entry in entries:
            first.setdefault(entry[0], entry)
        return raw["id"], meta, list(first.values())[:ITEM_CAP]

    def target(self, home, tile):
        """The tile's browse target from the upstream fields, never from its id: {"type", "cat"|"genre"} or None."""
        if isinstance(tile.get("mood"), str) and tile["mood"]:
            return None  # the web opens a mood view; the TV has none
        category, genre = tile.get("category"), tile.get("genre")
        if isinstance(category, str) and CATEGORY.fullmatch(category):
            return {"type": home, "cat": category}
        if type(genre) is not int or not 1 <= genre <= 999999:
            return None
        if home != "all":
            return {"type": home, "genre": genre}
        # Under all, as the web's browseHref: both kinds, else the tile's own.
        kind = "all" if tile.get("both") is True else KIND_TYPES.get(tile.get("kind")) if isinstance(
            tile.get("kind"), str) else None
        return {"type": kind, "genre": genre} if kind else None

    def strip(self, home, raw):
        if not isinstance(raw, dict) or not isinstance(raw.get("tiles"), list):
            return None
        tiles, taken = [], set()
        for tile in objects(raw["tiles"]):
            label = self.text(tile.get("name"), 32)
            if not label or len(tiles) == STRIP_CAP:
                continue
            section = tile.get("section")
            prefix, kicker = KICKERS.get(section if isinstance(section, str) else None, ("browse", "Browse"))
            key = self.text(tile.get("category"), 64) or label
            key = re.sub(r"[^a-z0-9_]+", "-", key.lower()).strip("-")
            ident = tile_id(prefix + ":" + key if key else prefix, prefix, taken)
            taken.add(ident)
            out = {"id": ident, "kicker": kicker, "label": label}
            path = self.picture(tile)
            if path:
                out["art"] = path
            to = self.target(home, tile)
            if to:
                out["to"] = to
            tiles.append(out)
        return {"tiles": tiles, "partial": raw.get("partial") is True}

    def top(self, raw):
        """The row parts of the default service: the first with a usable list, in upstream order."""
        if not isinstance(raw, dict) or not isinstance(raw.get("services"), list):
            return None
        for service in objects(raw["services"]):
            number, name = service.get("service"), self.public(service.get("name"), 32)
            if type(number) is not int or number <= 0 or not name:
                continue
            numbered = service.get("ranked") is True
            entries = {}
            for item in objects(service.get("items")):
                entry = self.title(item)
                if not entry or entry[0] in entries or len(entries) == RANKED_CAP:
                    continue
                ident, title, extra = entry
                rank = item.get("rank")
                if type(rank) is not int or not 1 <= rank <= RANKED_CAP:
                    rank = len(entries) + 1
                entries[ident] = (ident, title, dict(extra, rank=rank) if numbered else extra)
            if not entries:
                continue
            age = service.get("age_seconds")
            now = service.get("source") == "streaming-availability" and type(age) is int and 0 <= age < 86400
            words = "Trending now on " if numbered and now else "Trending on " if numbered else "Popular on "
            meta = {"layout": "ranked" if numbered else "poster", "subtitle": self.text(words + name, 80),
                    "service": {"id": number, "name": name}}
            # The list provider asks to be named under its lists.
            credit = self.public(raw.get("attribution"), CREDIT_CAP)
            if credit:
                meta["attribution"] = credit
            return {"row": (meta, list(entries.values()))}
        return {"row": None}

    def public(self, value, limit):
        """text() of value, or "" if any of it may be a private address or a credential."""
        return "" if PRIVATE.search(self.text(value, JSON_UNITS)) else self.text(value, limit)

    def entries(self, value):
        """(id, Title, reference fields) of the usable upstream ItemViews."""
        return [entry for entry in map(self.title, objects(value)) if entry]

    def summary(self, value):
        """At most SUMMARY_CAP units, cut between words."""
        full = self.text(value, JSON_UNITS)
        if self.text(full, SUMMARY_CAP) == full:
            return full
        cut = self.text(full, SUMMARY_CAP - 1)
        if not full[len(cut):len(cut) + 1].isspace():
            cut = cut.rsplit(None, 1)[0]
        return cut.rstrip() + "\u2026"

    def title(self, raw):
        """(id, Title, reference fields) from an ItemView, or None. Only named fields are copied.

        The freshness strip depends on the row that sent the item, so it stays with the reference.
        """
        kind, number = raw.get("kind"), raw.get("tmdb_id")
        name = self.text(raw.get("name"), 200)
        if kind not in ("movie", "show") or not name:
            return None
        if not isinstance(number, str) or not re.fullmatch(r"[1-9][0-9]{0,17}", number):
            return None
        out = {"title": name, "kind": kind, "summary": self.summary(raw.get("overview"))}
        year = raw.get("year")
        if type(year) is int and 1870 <= year <= 2100:
            out["year"] = year
        genres = raw.get("genres")
        genres = [self.text(g, 24) for g in genres] if isinstance(genres, list) else []
        if any(genres):
            out["genres"] = [g for g in genres if g][:3]
        for field, size in ART_SIZES:
            path = self.art(raw.get(field))
            if path:
                out[field] = TMDB_SIZE.sub("/img/t/%s/" % size, path)
        if "card_art" in out:
            out["art_has_title"] = raw.get("art_has_title") is True
        found = mark(raw)
        if found:
            out["mark"] = found
        extra = {}
        fresh = raw.get("fresh")
        if isinstance(fresh, dict):
            kind_of, words = token(fresh.get("kind")), self.text(fresh.get("text"), 24)
            if kind_of and words:
                extra["fresh"] = {"kind": kind_of, "text": words}
        # A hint only: the YouTube key never leaves the proxy.
        if isinstance(raw.get("trailer_key"), str) and raw["trailer_key"]:
            out["trailer"] = True
        return "%s:%s" % (kind, number), out, extra
