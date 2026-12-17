"""A fake HolyArrs title page (generic fixtures, upstream shapes of @7e27952) and a proxy under test."""
import json

from support import TMDB, FakeUpstream, ProxyCase

START = 1768478400  # 2026-01-15T12:00:00Z
LOG = "holyarrs-tv-proxy"
MOVIE, SHOW = "/tv/v2/title/movie:501", "/tv/v2/title/show:601"
SEASON = SHOW + "/season/1"
META = "/api/v1/metadata/"
MOVIE_META, SHOW_META = META + "movie/501?region=US", META + "show/601?region=US"
SEASON_META = META + "show/601/seasons/1"
FILES = "/api/v1/titles/72/episodes?season=1&files=1"
PEOPLE = "/api/v1/people/%d?role=actor&sort=popular&page_size=24&page=1"


def item(number, kind="movie", **extra):
    """An ItemView."""
    return dict({"tmdb_id": str(number), "kind": kind, "name": "Example %s %d" % (kind, number), "year": 2020,
                 "poster": TMDB + "w342/p%d.jpg" % number, "backdrop": TMDB + "w1280/b%d.jpg" % number,
                 "overview": "Example overview.", "genres": ["Drama"], "in_library": False, "ask": None}, **extra)


def person(number, role, **extra):
    return dict({"name": "Example Person %d" % number, "role": role, "id": str(number),
                 "profile": TMDB + "w185/f%d.jpg" % number}, **extra)


def movie():
    return dict(item(501), **{
        "name": "Example Film", "year": 2016, "genres": ["Comedy", "Crime"], "in_library": True, "title_id": 71,
        "logo": TMDB + "w500/logo501.png", "runtime_minutes": 116, "rating": "R", "score": 7.1, "votes": 9200,
        "tagline": "An example line.", "status": "Released", "budget": 50000000, "revenue": 71300000,
        "studios": ["Example Studio"], "origin_country": ["US"], "original_language": "en", "quality": "HD",
        "dates": {"theaters": "2016-05-20", "digital": "2016-08-09"},
        "backdrops": [TMDB + "w1280/x1.jpg", TMDB + "w1280/x2.jpg"],
        "videos": [{"key": "SENTINELyt1", "name": "Main Trailer", "type": "Trailer", "official": True, "language": "en"},
                   {"key": "SENTINELyt2", "name": "Example Teaser", "type": "Teaser", "official": False}],
        "people": [person(1, "actor", character="Lead Part"), person(2, "actor"), person(3, "director")],
        "similar": [item(502, in_library=True, title_id=9), item(603, "show"), item(501)],
        "streaming": [{"id": 8, "name": "SENTINELSERVICE"}], "never_add": False,
        "ask": {"id": 4, "state": "approved", "state_label": "SENTINELASK", "mine": True, "people": 1}})


def show():
    return dict(item(601, "show"), **{
        "name": "Example Series", "year": 2026, "in_library": True, "title_id": 72, "quality": "HD", "status": "Ended",
        "tagline": "Another line.", "episode_runtime": 55, "original_language": "en", "origin_country": ["US"],
        "dates": {"first_air": "2026-11-24", "last_air": "2026-11-24"},
        "seasons": [{"number": 0, "episode_count": 1}, {"number": 1, "episode_count": 3, "year": 2026}],
        "people": [person(4, "actor", character="Show Lead"), person(5, "creator")], "videos": [], "similar": [],
        "similar_note": "SENTINEL"})


def library(kind):
    """A TitleView, with fields that must never leave the proxy."""
    out = {"id": 71, "kind": kind, "name": "x", "keep_up_to_date": True, "folder_path": "/data/media/SENTINELFOLDER",
           "pick_rules_name": "Standard", "size_bytes": 5500000000, "tags": ["SENTINELTAG"], "why_added": "SENTINELWHY",
           "asks": [{"user": "SENTINELUSER"}], "slots": [{"file": {"RelativePath": "SENTINELFILE.mkv"}}]}
    if kind == "show":
        out["show"] = {"status": "Ended", "network": "Example Network", "season_choice": "all", "new_seasons": "all",
                       "episode_order": "aired", "episodes": 3, "in_library": 2, "missing": 1, "downloading": 0,
                       "seasons": [{"number": 1, "name": "Season 1", "episodes": 3, "in_library": 2}]}
    return out


def files():
    held = {"ID": 1, "RelativePath": "SENTINELFILE.mkv", "ReleaseName": "SENTINELRELEASE", "Group": "SENTINELGROUP",
            "Size": 4400000000, "Quality": {"resolution": 1080, "source": "WEB-DL"}}
    return {"episode_order": "aired", "episodes": [
        {"id": 1, "season": 1, "episode": 1, "slots": [{"state": "in_library", "reason": "SENTINELWHY", "file": held}]},
        {"id": 2, "season": 1, "episode": 2, "slots": [{"state": "better_wanted", "file": held}]},
        {"id": 3, "season": 1, "episode": 3, "slots": [{"state": "wanted"}]}]}


def routes():
    """Upstream path -> JSON, for the movie and the show."""
    out = {MOVIE_META: movie(), SHOW_META: show(), FILES: files(),
           "/api/v1/titles/71": library("movie"), "/api/v1/titles/72": library("show"),
           SEASON_META: {"tmdb_id": "601", "season": 1, "episodes": [
               {"number": n, "name": "Example Episode %d" % n, "overview": "Example.", "runtime": 50 + n,
                "still": TMDB + "w780/s%d.jpg" % n, "air_day": "2026-11-24"} for n in (1, 2, 3)]}}
    for kind, number, lead, role in (("movie", 501, 1, "director"), ("show", 601, 4, "creator")):
        out["/api/v1/extras/%s/%d" % (kind, number)] = {"logo": "https://assets.example.test/x.png", "scores": [
            {"source": "rt_critics", "value": 91, "max": 100, "votes": 300},
            {"source": "imdb", "value": 7.4, "max": 10, "votes": 400000}, {"source": "other", "value": 1, "max": 10}]}
        out[META + "%s/%d/more-from" % (kind, number)] = {
            "person": "Example Maker", "role": role, "items": [item(700 + n, kind) for n in range(4)]}
        out[META + "%s/%d/reviews" % (kind, number)] = {"source": "tmdb", "score": 7.1, "votes": 9200, "reviews": [
            {"author": "Example Reviewer", "date": "2026-05-02", "rating": 9, "text": "A <b>fine</b> example."},
            {"author": "Spoiler", "text": "SENTINELSPOILER", "spoiler": True}]}
        out[PEOPLE % lead] = {"person": {"biography": "SENTINELBIO", "birthday": "1970-01-01"}, "movies": [],
                              "known_for": [{"name": "Example Known", "year": 2000, "ids": {"tmdb": "801"}, "title_id": 5,
                                             "overview": "Example.", "backdrop": TMDB + "w1280/b801.jpg"}]}
    return out


class TitleCase(ProxyCase):
    def setUp(self):
        self.fake = FakeUpstream(self)
        self.upstream = routes()
        for path, value in self.upstream.items():
            self.fake.routes[path] = {"json": value}
        self.age = 0

    def boot(self, **options):
        options.setdefault("now", lambda: START + self.age)
        options.setdefault("clock", lambda: 500.0 + self.age)
        return self.start(self.fake.url, **options)

    def get(self, path, **request):
        status, _, body = self.request(path, **request)
        return status, json.loads(body)

    def page(self, path=MOVIE):
        status, body = self.get(path)
        self.assertEqual(status, 200, body)
        return body

    def asked(self):
        return sorted(path for path, _ in self.fake.requests)
