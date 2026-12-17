"""T3d mutation matrix: scratch copies of the Go module, one source mutation each, never the real tree.

Run:  python3 -I -B mutate.py            (about 3 minutes; 4 workers)
Every mutation must (a) match its old text exactly once, (b) compile, and (c) be KILLED by the T3d tests. A mutation
marked EQUIVALENT is expected to survive and says why. Output: mutation-matrix.txt next to this file.
"""
import concurrent.futures as cf
import os
import re
import shutil
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
SRC = os.path.abspath(os.path.join(HERE, "..", "..", "..", "packages", "holyarrs-tv-proxy-go"))
RUN = r"^(TestTitle|TestSeason|TestDifferentialAgainstPythonTitle)"
T, P, D, B, S = ("internal/views/title.go", "internal/views/title_parse.go", "internal/views/title_side.go", "internal/views/title_build.go", "internal/views/season.go")

M = []  # (id, file, old, new, description, equivalent-note or None)


def m(file, old, new, desc, eq=None):
    M.append(("M%02d" % (len(M) + 1), file, old, new, desc, eq))


# ---- boundary, labels, specs
m(T, "[:16]", "[:15]", "label digest 15 hex digits")
m(T, 'mac.Write([]byte(kind + ":" + ident))', 'mac.Write([]byte(ident))', "label drops the kind")
m(T, 'mac.Write([]byte(kind + ":" + ident))', 'mac.Write([]byte(kind + ident))', "label drops the colon")
m(T, "hmac.New(sha256.New, key)", "hmac.New(sha256.New, nil)", "label ignores its key")
m(T, 'key = append([]byte(nil), key...)', '_ = key', "the labeler keeps the caller's key slice")
m(T, '"title " + stage + " "', '"title " + " "', "label drops the stage")
m(T, 'kind != "movie" && kind != "show"', 'kind != "movie"', "show is refused")
m(T, 'kind != "movie" && kind != "show"', 'kind != "show"', "movie is refused")
m(T, "^[1-9][0-9]{0,17}\\z`)\n\ttitleSeason", "^[0-9]{0,17}\\z`)\n\ttitleSeason", "ident may start with 0 or be empty")
m(T, "^[1-9][0-9]{0,17}\\z`)\n\ttitleSeason", "^[1-9][0-9]{0,18}\\z`)\n\ttitleSeason", "19-digit ident")
m(T, "^[1-9][0-9]{0,17}\\z`)\n\ttitleSeason", "^[1-9][0-9]{0,16}\\z`)\n\ttitleSeason", "17-digit ident cap")
m(T, "^[1-9][0-9]{0,17}\\z`)\n\ttitleSeason", "^[1-9][0-9]{0,17}`)\n\ttitleSeason", "ident anchored with no end (a newline passes)")
m(T, "(?:0|[1-9][0-9]{0,2})\\z`)", "(?:0|[1-9][0-9]{0,3})\\z`)", "4-digit season")
m(T, "(?:0|[1-9][0-9]{0,2})\\z`)", "(?:0|[0-9]{0,2})\\z`)", "season with a leading zero")
m(T, "(?:0|[1-9][0-9]{0,2})\\z`)", "(?:[1-9][0-9]{0,2})\\z`)", "season 0 refused")
m(T, "if label == nil {\n\t\treturn ErrNoLabeler", "if label == nil && false {\n\t\treturn ErrNoLabeler", "a nil labeler passes the boundary")
m(T, "/api/v1/metadata/%s/%s?region=%s", "/api/v1/metadata/%s/%s?%.0sregion=GB", "main region")
m(T, 'Path: fmt.Sprintf("/api/v1/extras/%s/%s", kind, ident)', 'Path: fmt.Sprintf("/api/v1/extras/%s/%s", ident, kind)', "extras path swaps kind and id")
m(T, 'base + "/more-from"', 'base + "/more_from"', "more-from path")
m(T, 'base + "/reviews"', 'base + "/review"', "reviews path")
m(T, 'label("extras", kind, ident)', 'label("reviews", kind, ident)', "extras and reviews share a name")
m(T, "(?:(?:movie|show)/[1-9][0-9]{0,17}\\?region=US|show/", "(?:(?:movie|show)/[1-9][0-9]{0,17}\\?region=U.|show/", "final path accepts any region")
m(T, "|show/[1-9][0-9]{0,17}/seasons/(?:0|[1-9][0-9]{0,2}))\\z`", "|show/[1-9][0-9]{0,17}/seasons/(?:0|[1-9][0-9]{0,2}))`", "final path has no end anchor")
m(T, "(?:(?:movie|show)/[1-9][0-9]{0,17}\\?", "(?:(?:movie)/[1-9][0-9]{0,17}\\?", "show page is not final")
m(T, "|show/[1-9][0-9]{0,17}/seasons/(?:0|[1-9][0-9]{0,2}))", "|show/[1-9][0-9]{0,17}/seasons/(?:[1-9][0-9]{0,2}))", "season 0 is not final")
# ---- primitives
m(P, "if !ok || n < low || n > high {", "if !ok || n < low || n >= high {", "whole excludes its upper bound")
m(P, "if !ok || n < low || n > high {", "if !ok || n <= low || n > high {", "whole excludes its lower bound")
m(P, "if !ok || n < low || n > high {", "if !ok || n > high {", "whole has no lower bound")
m(P, "!(f > 0 && f <= high)", "!(f >= 0 && f <= high)", "number accepts 0")
m(P, "!(f > 0 && f <= high)", "!(f > 0 && f < high)", "number excludes its top")
m(P, "(err != nil && !math.IsInf(f, 0)) ||", "(err != nil && math.IsInf(f, 0)) ||", "an overflowing number is not an error but Infinity")
m(P, "strconv.FormatFloat(f, 'f', 1, 64)", "strconv.FormatFloat(math.Floor(f*10+0.5)/10, 'f', 1, 64)", "number rounds half up")
m(P, "strconv.FormatFloat(f, 'f', 1, 64)", "strconv.FormatFloat(f, 'f', 2, 64)", "number keeps two decimals")
m(P, "if runes == 10 {", "if runes == 11 {", "day takes 11 characters")
m(P, "if len(head) != 10 {", "if len(head) < 10 {", "day accepts a wide character within ten", "a character wider than one byte fails the digit and dash byte checks that follow, so the answer is the same")
m(P, "case i == 4 || i == 7:", "case i == 4:", "day does not check the second dash")
m(P, "case i == 4 || i == 7:", "case i == 7:", "day does not check the first dash")
m(P, "case c < '0' || c > '9':", "case c < '0' || c > '8':", "day refuses a 9")
m(P, "case c < '0' || c > '9':", "case c < '1' || c > '9':", "day refuses a 0")
m(P, "return v == (n == 1) && (n == 0 || n == 1)", "return v == (n == 1)", "false equals every season but 1")
m(P, "return v == (n == 1) && (n == 0 || n == 1)", "return false", "a bool never equals a season")
m(P, "return err == nil && f == float64(n)", "return err != nil && f == float64(n)", "a float season equals only when unparsable")
m(P, "return i == int64(n)\n\t\t}", "return i == int64(n)+1\n\t\t}", "integer season off by one")
# ---- the title page
m(P, 'obj["kind"] != kind || obj["tmdb_id"] != ident', 'obj["tmdb_id"] != ident', "the page's kind is not checked")
m(P, 'obj["kind"] != kind || obj["tmdb_id"] != ident', 'obj["kind"] != kind', "the page's id is not checked")
m(P, 'if obj["hidden"] == true {\n\t\t\treturn Absent{}', 'if obj["hidden"] != nil {\n\t\t\treturn Absent{}', "any hidden value hides")
m(P, 'if obj["hidden"] == true {\n\t\t\treturn Absent{}', 'if obj["hidden"] == true && false {\n\t\t\treturn Absent{}', "a hidden title is shown")
m(P, 'Logo:          titlePicture(obj["logo"], "w500")', 'Logo:          titlePicture(obj["logo"], "w780")', "logo size")
m(P, 'popularPlain(obj["tagline"], 160)', 'popularPlain(obj["tagline"], 161)', "tagline cap")
m(P, 'popularPlain(obj["rating"], 12)', 'popularPlain(obj["rating"], 13)', "certification cap")
m(P, 'popularPlain(obj["status"], 32)', 'popularPlain(obj["status"], 33)', "status cap")
m(P, "titleCode(obj[\"original_language\"], titleLanguage)", "titleCode(obj[\"original_language\"], titleCountry)", "language read as a country")
m(P, "^[a-z]{2,3}\\z`", "^[a-z]{2,4}\\z`", "language of four letters")
m(P, "^[A-Z]{2}\\z`", "^[A-Za-z]{2}\\z`", "lower-case country")
m(P, 'titleWhole(obj["runtime_minutes"], 1, 2000)', 'titleWhole(obj["runtime_minutes"], 0, 2000)', "runtime 0 is a runtime")
m(P, 'titleWhole(obj["runtime_minutes"], 1, 2000)', 'titleWhole(obj["runtime_minutes"], 1, 2001)', "runtime cap")
m(P, '} else if n, ok := titleWhole(obj["episode_runtime"], 1, 2000); ok {', '} else if n, ok := titleWhole(obj["episode_runtime"], 1, 1999); ok {', "episode runtime cap")
m(P, 'if a.Released = titleDay(dates["theaters"]); a.Released == "" {', 'if a.Released = titleDay(dates["digital"]); a.Released == "" {', "released prefers digital")
m(P, 'a.Released = titleDay(dates["first_air"]); a.Released == "" {\n\t\t\t\ta.Released = titleDay(dates["digital"])', 'a.Released = titleDay(dates["digital"]); a.Released == "" {\n\t\t\t\ta.Released = titleDay(dates["first_air"])', "released digital before first air")
m(P, 'if kind == "show" {\n\t\t\ta.Ended', 'if kind == "movie" {\n\t\t\ta.Ended', "ended for movies")
m(P, 'titlePicture(b, "w780"); p != "" && len(a.Backdrops) < titleBackdropCap', 'titlePicture(b, "w780"); p != "" && len(a.Backdrops) <= titleBackdropCap', "five backdrops")
m(P, 'popularPlain(s, 60); p != "" && len(a.Studios) < titleStudioCap', 'popularPlain(s, 61); p != "" && len(a.Studios) < titleStudioCap', "studio cap")
m(P, 'popularPlain(s, 60); p != "" && len(a.Studios) < titleStudioCap', 'popularPlain(s, 60); p != "" && len(a.Studios) <= titleStudioCap', "four studios")
m(P, "len(a.Countries) < titleCountryCap", "len(a.Countries) <= titleCountryCap", "five countries")
m(P, 'a.Cast = titleCredits(obj, "actor", titleCastCap)', 'a.Cast = titleCredits(obj, "actor", titleCastCap+1)', "21 cast")
m(P, 'a.Crew = append(titleCredits(obj, "director", titleCrewCap), titleCredits(obj, "creator", titleCrewCap)...)', 'a.Crew = append(titleCredits(obj, "creator", titleCrewCap), titleCredits(obj, "director", titleCrewCap)...)', "creators before directors")
m(P, 'titleCredits(obj, "director", titleCrewCap)', 'titleCredits(obj, "director", titleCrewCap+1)', "three directors")
m(P, 'titleWhole(obj["budget"], 1, 1e12)', 'titleWhole(obj["budget"], 0, 1e12)', "budget 0", "Budget is int64 with omitempty: 0 and unset encode identically")
m(P, 'titleWhole(obj["budget"], 1, 1e12)', 'titleWhole(obj["budget"], 1, 1e13)', "budget cap")
m(P, 'titleWhole(obj["revenue"], 1, 1e13)', 'titleWhole(obj["revenue"], 1, 1e12)', "revenue cap")
m(P, 'if kind == "movie" {\n\t\t\tif n, ok := titleWhole(obj["budget"]', 'if kind == "show" {\n\t\t\tif n, ok := titleWhole(obj["budget"]', "budget for shows")
m(P, "a.Seasons = &seasons", "_ = seasons", "a show has no seasons list")
m(P, 'titleNumber(obj["score"], 10); ok && score != 0', 'titleNumber(obj["score"], 10); ok', "a score of 0.0 is a score")
m(P, 'titleNumber(obj["score"], 10); ok && score != 0', 'titleNumber(obj["score"], 100); ok && score != 0', "score on a 100 scale")
m(P, 'titleWhole(obj["votes"], 1, 1e9)', 'titleWhole(obj["votes"], 0, 1e9)', "0 votes")
m(P, 'titleWhole(obj["votes"], 1, 1e9)', 'titleWhole(obj["votes"], 1, 1e10)', "votes cap")
m(P, 'e.ID != kind+":"+ident && len(page.similar) < titleRowCap', 'len(page.similar) < titleRowCap', "the title is similar to itself")
m(P, 'e.ID != kind+":"+ident && len(page.similar) < titleRowCap', 'e.ID != kind+":"+ident && len(page.similar) <= titleRowCap', "19 similar")
m(P, 'titleWhole(obj["title_id"], 1, 1e15)', 'titleWhole(obj["title_id"], 0, 1e15)', "title_id 0 is a library id", "titleID 0 is the same as no id (the library is asked only for titleID != 0)")
m(P, 'titleWhole(obj["title_id"], 1, 1e15)', 'titleWhole(obj["title_id"], 1, 1e16)', "title_id cap")
m(P, 'q == "HD" || q == "4K"', 'q == "HD"', "4K is no quality")
m(P, 'q == "HD" || q == "4K"', 'q != ""', "any quality")
m(P, 'if p.ID != "" {\n\t\t\t\tpage.lead', 'if true {\n\t\t\t\tpage.lead', "the lead need not have an id")
m(P, "\t\t\t\tbreak\n\t\t\t}\n\t\t}\n\t\treturn page", "\t\t\t}\n\t\t}\n\t\treturn page", "the last actor with an id leads")
m(P, "name != \"\" && kind != \"\" && len(out) < titleTrailerCap", "name != \"\" && kind != \"\" && len(out) <= titleTrailerCap", "13 trailers")
m(P, "name != \"\" && kind != \"\" && len(out) < titleTrailerCap", "name != \"\" || kind != \"\" && len(out) < titleTrailerCap", "a trailer needs a name or a kind")
m(P, 'Official: video["official"] == true', 'Official: video["official"] != nil', "any official value is official")
m(P, 'popularPlain(video["name"], 80)', 'popularPlain(video["name"], 81)', "trailer name cap")
m(P, 'popularPlain(video["type"], 24)', 'popularPlain(video["type"], 25)', "trailer type cap")
m(P, 'person["role"] != role || name == "" || len(out) == limit', 'person["role"] != role || name == "" || len(out) > limit', "cast is not capped")
m(P, 'person["role"] != role || name == "" || len(out) == limit', 'name == "" || len(out) == limit', "any role is cast")
m(P, 'popularPlain(person["character"], 80)', 'popularPlain(person["character"], 81)', "character cap")
m(P, 'titlePicture(person["profile"], "h632")', 'titlePicture(person["profile"], "w185")', "portrait size")
m(P, "^(?:tmdb:)?([1-9][0-9]{0,17})\\z`", "^(?:tmdb:)?([0-9]{0,17})\\z`", "person id with a leading zero")
m(P, "^(?:tmdb:)?([1-9][0-9]{0,17})\\z`", "^(?:tmdb:)([1-9][0-9]{0,17})\\z`", "person id needs the tmdb prefix")
m(P, '"person:" + m[1]', '"person:" + id', "person id keeps its prefix")
m(P, 'titleWhole(season["number"], 0, 999)', 'titleWhole(season["number"], 1, 999)', "season 0 is no season")
m(P, 'titleWhole(season["number"], 0, 999)', 'titleWhole(season["number"], 0, 1000)', "season number cap")
m(P, 'titleWhole(season["episode_count"], 0, 9999)', 'titleWhole(season["episode_count"], 0, 10000)', "season count cap")
m(P, 'ok1 && ok2 && len(out) < titleSeasonCap', 'ok1 && ok2 && len(out) <= titleSeasonCap', "101 seasons")
m(P, 'ok1 && ok2 && len(out) < titleSeasonCap', 'ok1 || ok2 && len(out) < titleSeasonCap', "a season needs a number or a count")
m(P, 'titleWhole(season["year"], 1870, 2100)', 'titleWhole(season["year"], 1870, 2101)', "season year cap")
m(P, 'titleWhole(season["year"], 1870, 2100)', 'titleWhole(season["year"], 1869, 2100)', "season year floor")
# ---- the other parts
m(D, 'scale.source != source || !titleSameNumber(score["max"], scale.top)', 'scale.source != source', "score max is not checked")
m(D, 'value != 0 {\n\t\t\t\tif _, held := found[source]; !held {', 'value != 0 {\n\t\t\t\tif _, held := found[source]; !held || true {', "the last score of a source wins")
m(D, 'ok && value != 0 {', 'ok {', "a score of 0.0 is kept")
m(D, '{"imdb", 10}, {"rt_critics", 100}, {"rt_audience", 100}, {"metacritic", 100}', '{"rt_critics", 100}, {"imdb", 10}, {"rt_audience", 100}, {"metacritic", 100}', "score order")
m(D, '{"imdb", 10}, {"rt_critics", 100}', '{"imdb", 10}, {"rt_critics", 10}', "rt_critics scale")
m(D, 'role == "director" || role == "creator"', 'role == "director"', "creator is no role")
m(D, 'role == "director" || role == "creator"', 'role != ""', "any role")
m(D, 'popularPlain(obj["person"], PersonNameCap)', 'popularPlain(obj["person"], PersonNameCap+1)', "more-from person cap")
m(D, 'items, ok := obj["items"].([]any)\n\t\tif !ok {\n\t\t\treturn nil', 'items, _ := obj["items"].([]any)\n\t\tif false {\n\t\t\treturn nil', "more-from needs no items list")
m(D, 'e.ID != kind+":"+ident && len(out) < titleRowCap {\n\t\t\tout = append(out, e)', 'len(out) < titleRowCap {\n\t\t\tout = append(out, e)', "more-from holds the title itself")
m(D, 'e.ID != kind+":"+ident && len(out) < titleRowCap {\n\t\t\tout = append(out, e)', 'e.ID != kind+":"+ident && len(out) <= titleRowCap {\n\t\t\tout = append(out, e)', "19 more-from")
m(D, "\tcase json.Number:\n\t\tf, _ := v.Float64()\n\t\treturn f != 0", "\tcase json.Number:\n\t\treturn true", "0 is truthy")
m(D, "\tcase []any:\n\t\treturn len(v) > 0\n\tcase map", "\tcase []any:\n\t\treturn true\n\tcase map", "an empty list is truthy")
m(D, "\tcase map[string]any:\n\t\treturn len(v) > 0\n\t}", "\tcase map[string]any:\n\t\treturn true\n\t}", "an empty object is truthy")
m(D, 'case string:\n\t\treturn v != ""', 'case string:\n\t\treturn true', "an empty string is truthy")
m(D, 'if !titleTruthy(listed) {\n\t\t\tlisted = obj["movies"]', 'if listed == nil {\n\t\t\tlisted = obj["movies"]', "movies only replaces a missing known_for")
m(D, 'e.ID != kind+":"+ident && !seen[e.ID]', '!seen[e.ID]', "the lead's list holds the title itself")
m(D, 'e.ID != kind+":"+ident && !seen[e.ID]', 'e.ID != kind+":"+ident', "duplicate known titles")
m(D, 'if len(entries) > titleRowCap {', 'if len(entries) > titleRowCap+1 {', "19 known titles")
m(D, 'return Entry{}, false\n\t}\n\tvar number any', 'return Entry{}, true\n\t}\n\tvar number any', "a hidden known title is kept")
m(D, 'owned = id > 0', 'owned = id >= 0', "known title_id 0 is owned")
m(D, 'owned = s != ""', 'owned = s == ""', "an empty string title_id is owned")
m(D, 'view := map[string]any{"kind": "movie"', 'view := map[string]any{"kind": "show"', "known titles are shows")
m(D, '"genres", "poster", "backdrop", "owned_on", "ask"}', '"genres", "backdrop", "owned_on", "ask"}', "known poster dropped")
m(D, 'review["spoiler"] == true ||', 'review["spoiler"] != nil ||', "any spoiler value hides a review")
m(D, 'review["spoiler"] == true ||', '', "spoilers are kept")
m(D, 'len(out.list) == titleReviewCap', 'len(out.list) > titleReviewCap', "reviews are not capped")
m(D, 'popularPlain(review["author"], titleAuthorCap)', 'popularPlain(review["author"], titleAuthorCap+1)', "author cap")
m(D, 'titleNumber(review["rating"], 10)', 'titleNumber(review["rating"], 100)', "review rating scale")
m(D, 'if _, isList := reviews.([]any); !isList && reviews != nil {', 'if _, isList := reviews.([]any); !isList {', "null reviews is unusable")
m(D, 'if !ok || obj["kind"] != kind {\n\t\t\treturn nil', 'if !ok {\n\t\t\treturn nil', "the library's kind is not checked")
m(D, 'keep := obj["keep_up_to_date"] == true', 'keep := obj["keep_up_to_date"] != nil', "any keep value keeps")
m(D, 'titleWhole(obj["size_bytes"], 1, 1e16)', 'titleWhole(obj["size_bytes"], 0, 1e16)', "size 0", "SizeBytes is omitempty: 0 and unset encode identically")
m(D, 'popularPlain(obj["pick_rules_name"], 40)', 'popularPlain(obj["pick_rules_name"], 41)', "rules cap")
m(D, 'if kind != "show" || !isShow {', 'if !isShow {', "a movie's library has show fields")
m(D, 'titleWhole(show[field], 0, 99999)', 'titleWhole(show[field], 1, 99999)', "library count 0 is no count")
m(D, 'titleWhole(show[field], 0, 99999)', 'titleWhole(show[field], 0, 100000)', "library count cap")
m(D, 'held, ok2 := titleWhole(season["in_library"], 0, 9999)', 'held, ok2 := titleWhole(season["in_library"], 0, 99999)', "library season held cap")
m(D, 'ok1 && ok2 && ok3 && len(counts) < titleSeasonCap', 'ok1 && ok2 && ok3 && len(counts) <= titleSeasonCap', "101 library seasons")
m(D, 'if page.lead != nil {', 'if page.lead == nil {', "people page asked without a lead")
m(D, 'if page.titleID != 0 {\n\t\tspecs', 'if page.titleID == 0 {\n\t\tspecs', "library asked without an id")
m(D, 'page_size=24&page=1"', 'page_size=25&page=1"', "people page size")
m(D, '?role=actor&sort=popular', '?role=actor&sort=name', "people sort")
m(D, '"/api/v1/titles/%d", page.titleID', '"/api/v1/title/%d", page.titleID', "library path")
# ---- the builder
m(B, "if _, gone := mainPart.Value.(Absent); gone {\n\t\treturn nil, nil, ErrMissing", "if _, gone := mainPart.Value.(Absent); gone {\n\t\treturn nil, nil, ErrUnavailable", "a gone title is unavailable")
m(B, "if !ok {\n\t\treturn nil, nil, ErrUnavailable\n\t}\n\tif _, gone", "if !ok {\n\t\treturn nil, nil, ErrMissing\n\t}\n\tif _, gone", "no page is missing")
m(B, "len(parts) < len(specs)+len(second)", "len(parts) < len(specs)", "a missing second part is not partial")
m(B, "len(parts) < len(specs)+len(second)", "len(parts) <= len(specs)+len(second)", "always partial")
m(B, 'SchemaVersion: 2', 'SchemaVersion: 1', "schema version")
m(B, 'ID: kind + ":" + ident', 'ID: ident', "id without kind")
m(B, "if page.titleID != 0 {\n\t\tlib := TitleLibrary{}", "if page.titleID != 0 && library != nil {\n\t\tlib := TitleLibrary{}", "library only when the library answered")
m(B, "if page.quality != \"\" {\n\t\t\tlib.Quality = page.quality", "if false {\n\t\t\tlib.Quality = page.quality", "quality dropped")
m(B, "lib = *library\n", "lib = TitleLibrary{}\n", "the library's answer is dropped")
m(B, "strings.HasPrefix(spec.Path, \"/api/v1/people/\")", "true", "known read from any spec", "the type switch already separates *titleKnown from *TitleLibrary: only the people spec makes the first")
m(B, "ItemCap-1", "ItemCap", "Fit starts one item too high", "rows never hold more than titleRowCap (18) items, so trims at 18, 19 and 20 encode identically")
m(B, "out.Source = partialIfLive(r.Source)", "out.Source = r.Source", "a trimmed answer says live")
m(B, "out.Titles = keepTitles(r.Titles, out.Rows, nil)", "out.Titles = r.Titles", "a trimmed answer keeps every title")
# ---- the season
m(S, 'if !ok || !titleSameNumber(obj["season"], wanted) {', 'if !ok {', "the season's number is not checked")
m(S, 'if _, isList := listed.([]any); !isList && listed != nil {\n\t\t\treturn nil\n\t\t}\n\t\tout := &seasonEpisodes{}', 'if _, isList := listed.([]any); !isList {\n\t\t\treturn nil\n\t\t}\n\t\tout := &seasonEpisodes{}', "null episodes is unusable")
m(S, 'titleWhole(episode["number"], 0, 9999)', 'titleWhole(episode["number"], 1, 9999)', "episode 0 is none")
m(S, 'titleWhole(episode["number"], 0, 9999)', 'titleWhole(episode["number"], 0, 10000)', "episode number cap")
m(S, '!ok || len(out.list) == titleEpisodeCap || seen[number]', '!ok || len(out.list) == titleEpisodeCap', "duplicate episodes")
m(S, '!ok || len(out.list) == titleEpisodeCap || seen[number]', '!ok || len(out.list) > titleEpisodeCap || seen[number]', "201 episodes")
m(S, 'popularPlain(episode["name"], 120)', 'popularPlain(episode["name"], 121)', "episode name cap")
m(S, 'titlePicture(episode["still"], "w780")', 'titlePicture(episode["still"], "w300")', "still size")
m(S, 'titleWhole(episode["runtime"], 1, 2000)', 'titleWhole(episode["runtime"], 0, 2000)', "episode runtime 0", "Runtime is omitempty: 0 and unset encode identically")
m(S, 'season, ok := episode["tmdb_season"]\n\t\t\tif !ok {', 'season, ok := episode["tmdb_season"]\n\t\t\tif !ok || season == nil {', "a null tmdb_season falls back")
m(S, 'number, ok := episode["tmdb_episode"]\n\t\t\tif !ok {', 'number, ok := episode["tmdb_episode"]\n\t\t\tif !ok || number == nil {', "a null tmdb_episode falls back")
m(S, '!titleSameNumber(season, wanted) || !hasCount || len(slots) == 0', '(season == nil && false) || !hasCount || len(slots) == 0', "the file's season is not checked")
m(S, '!titleSameNumber(season, wanted) || !hasCount || len(slots) == 0', '!titleSameNumber(season, wanted) || !hasCount', "an episode without slots is read")
m(S, '\t\t\t\t\tslot = s\n\t\t\t\t\tbreak', '\t\t\t\t\tslot = s', "the last held slot wins")
m(S, 'if _, held := out.byNumber[int(count)]; !held {', 'if true {', "the last file of an episode wins")
m(S, 'titleWhole(held["Size"], 1, 1e15)', 'titleWhole(held["Size"], 0, 1e15)', "file size 0", "SizeBytes is omitempty: 0 and unset encode identically")
m(S, 'titleWhole(held["Size"], 1, 1e15)', 'titleWhole(held["Size"], 1, 1e16)', "file size cap")
m(S, 'titleWhole(quality["resolution"], 100, 9999)', 'titleWhole(quality["resolution"], 99, 9999)', "resolution floor")
m(S, 'titleWhole(quality["resolution"], 100, 9999)', 'titleWhole(quality["resolution"], 100, 10000)', "resolution cap")
m(S, 'popularPlain(quality["source"], 16)', 'popularPlain(quality["source"], 17)', "origin cap")
m(S, '"in_library": "available", "better_wanted": "available"', '"in_library": "available", "better_wanted": "missing"', "better_wanted state")
m(S, '"not_out_yet": "upcoming"', '"not_out_yet": "missing"', "not_out_yet state")
m(S, '"failed": "attention"', '"failed": "missing"', "failed state")
m(S, '"stalled": "downloading"', '"stalled": "attention"', "stalled state")
m(S, 'if e.State == "available" {', 'if e.State != "" {', "available counts every state")
m(S, 'if page.titleID != 0 {\n\t\tfilesSpec', 'if page.titleID == 0 {\n\t\tfilesSpec', "files asked without a library title")
m(S, 'Envelope(parts, page.titleID != 0 && files == nil)', 'Envelope(parts, false)', "a season without files is live")
m(S, 'Envelope(parts, page.titleID != 0 && files == nil)', 'Envelope(parts, page.titleID != 0)', "a season with files is partial")
m(S, "if files != nil {\n\t\tresp.Available = &available", "if files == nil {\n\t\tresp.Available = &available", "available without files")
m(S, "Count: len(listed)", "Count: len(episodes.list)+0*len(listed)", "count is the parsed length", "the list is not cut before the first encoding, so the counts agree")
m(S, "len(resp.Episodes)*3/4", "len(resp.Episodes)/2", "the trim halves")
m(S, "len(resp.Episodes)*3/4", "len(resp.Episodes)-1", "the trim drops one")
m(S, "if len(body) <= limit {", "if len(body) < limit {", "a body at the limit is trimmed")
m(S, "resp.Source = partialIfLive(resp.Source)", "_ = resp.Source", "a trimmed season says live")
m(S, "if len(resp.Episodes) == 0 {", "if len(resp.Episodes) == 1 {", "the last episode is dropped")
m(S, "ErrUnavailable\n\t\t}\n\t\tresp.Episodes", "ErrMissing\n\t\t}\n\t\tresp.Episodes", "an impossible limit is missing")
m(S, "if _, gone := seasonPart.Value.(Absent); gone {\n\t\treturn nil, nil, ErrMissing", "if _, gone := seasonPart.Value.(Absent); gone {\n\t\treturn nil, nil, ErrUnavailable", "a gone season is unavailable")
m(S, "wanted, _ := strconv.Atoi(season)", "wanted, _ := strconv.Atoi(season)\n\twanted++", "wrong season asked")


def run_one(root, mut):
    ident, file, old, new, desc, eq = mut
    path = os.path.join(root, file)
    original = open(path).read()
    if original.count(old) != 1:
        return ident, "NO_MATCH(%d)" % original.count(old), ""
    try:
        open(path, "w").write(original.replace(old, new))
        env = dict(os.environ, GOFLAGS="-mod=mod", GOFLAGS_="")
        build = subprocess.run(["go", "vet", "./internal/views"], cwd=root, capture_output=True, text=True, timeout=300)
        if build.returncode != 0:
            return ident, "COMPILE_FAIL", build.stdout[-300:] + build.stderr[-300:]
        out = subprocess.run(["go", "test", "./internal/views", "-run", RUN, "-count=1"], cwd=root, capture_output=True, text=True, timeout=600)
        text = out.stdout + out.stderr
        if out.returncode == 0:
            return ident, "SURVIVED", ""
        names = re.findall(r"--- FAIL: (\w+)", text)
        return ident, "KILLED", ",".join(dict.fromkeys(names))[:200] or ("panic" if "panic:" in text else "build")
    finally:
        open(path, "w").write(original)


def main():
    muts = list(M)
    only = sys.argv[1:]
    if only:
        muts = [x for x in muts if x[0] in only]
    scratch = tempfile.mkdtemp(prefix="t3d-mut-")
    workers = 4
    roots = []
    for i in range(workers):
        dest = os.path.join(scratch, "w%d" % i)
        shutil.copytree(SRC, dest)
        roots.append(dest)
    results = {}
    queues = [muts[i::workers] for i in range(workers)]

    def work(i, queue=None):
        return [run_one(roots[i], mut) for mut in queues[i]]

    with cf.ThreadPoolExecutor(workers) as pool:
        for res in pool.map(work, range(workers)):
            for ident, status, note in res:
                results[ident] = (status, note)
    lines, killed, survived, bad, equivalent = [], 0, [], [], 0
    for ident, file, old, new, desc, eq in muts:
        status, note = results[ident]
        tag = status
        if status == "SURVIVED" and eq:
            tag, equivalent = "EQUIVALENT", equivalent + 1
        elif status == "SURVIVED":
            survived.append(ident)
        elif status == "KILLED":
            killed += 1
            if eq:
                bad.append(ident)  # expected equivalent but killed: fine, just note
        else:
            bad.append(ident)
        lines.append("%s %-10s %-24s %s%s%s" % (ident, tag, os.path.basename(file), desc, ("  <- " + note) if note and status == "KILLED" else "",
                                                ("  [equivalent: %s]" % eq) if eq else ""))
    header = ["T3d mutation matrix (scratch copies; real tree untouched)", "mutations: %d  compiled+killed: %d  equivalent (documented): %d  survived (unexplained): %d  compile/match failures: %d"
              % (len(muts), killed, equivalent, len(survived), len([i for i in results if results[i][0] in ("COMPILE_FAIL",) or results[i][0].startswith("NO_MATCH")])), ""]
    open(os.path.join(HERE, "mutation-matrix.txt"), "w").write("\n".join(header + lines) + "\n")
    shutil.rmtree(scratch, ignore_errors=True)
    print("\n".join(header))
    for line in lines:
        if "KILLED" not in line.split()[1]:
            print(line)


if __name__ == "__main__":
    main()
