"""T3c mutation matrix: scratch copies of the Go module, one source mutation each, never the real tree.

Run:  python3 -I -B mutate.py            (about 3 minutes; 4 workers)
Every mutation must (a) match its old text exactly once, (b) compile, and (c) be KILLED by the T3c tests. A mutation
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
RUN = r"TestSearch|TestPeople|TestDifferentialAgainstPython(Search|DecodeTerm|PublicText|TopMatches)"
S, P = "internal/views/search.go", "internal/views/people.go"

M = []  # (id, file, old, new, description, equivalent-note or None)


def m(file, old, new, desc, eq=None):
    M.append(("M%02d" % (len(M) + 1), file, old, new, desc, eq))


# ---- labels, specs, quoting
m(S, "[:16]", "[:15]", "label digest 15 hex digits")
m(S, "mac.Write([]byte(text.Lower(term)))", "mac.Write([]byte(term))", "label is case sensitive")
m(S, "hmac.New(sha256.New, key)", "hmac.New(sha256.New, nil)", "label ignores its key")
m(S, '"search " + kind + " "', '"search " + " "', "label drops the kind")
m(S, '"search " + kind', '"find " + kind', "label prefix")
m(S, "/api/v1/titles/lookup?term=", "/api/v1/title/lookup?term=", "movie lookup path")
m(S, "/api/v1/shows/lookup?term=", "/api/v1/show/lookup?term=", "show lookup path")
m(S, '"all": {searchMovies, searchShows}', '"all": {searchShows, searchMovies}', "all asks shows first")
m(S, '"movies": {searchMovies}', '"movies": {searchMovies, searchShows}', "movies also asks shows")
m(S, "c == '~'", "c == '~' && false", "quote encodes ~")
m(S, '"0123456789ABCDEF"', '"0123456789abcdef"', "quote writes lower-case hex")
m(S, "c == '-'", "c == '-' && false", "quote encodes -")
m(S, "c == '.'", "c == '.' && false", "quote encodes .")
m(S, "if !ok {\n\t\treturn \"\", nil, ErrBadType", "if !ok && false {\n\t\treturn \"\", nil, ErrBadType", "an unknown type is not refused")
m(S, "if label == nil {\n\t\treturn \"\", nil, ErrNoLabeler", "if label == nil && false {\n\t\treturn \"\", nil, ErrNoLabeler", "a nil labeler is not refused")
m(S, "text.DecodeTerm(raw)", "text.NormalizeTerm(raw)", "the raw q is not percent-decoded")
# ---- lookup parser
m(S, "listed, ok := obj[g.key]\n\tif !ok {\n\t\treturn nil", "listed, ok := obj[g.key]\n\tif !ok {\n\t\tlisted = []any{}", "a missing key is a usable empty answer")
m(S, "if listed == nil { // an empty Go slice may be sent as null", "if false { // an empty Go slice may be sent as null", "null is not an empty list")
m(S, "if _, ok := listed.([]any); !ok {\n\t\treturn nil", "if _, ok := listed.([]any); !ok {\n\t\tlisted = []any{}", "a non-list is a usable empty answer")
m(S, "len(entries) < ItemCap", "len(entries) <= ItemCap", "21 titles kept")
m(S, "ok && len(entries) < ItemCap && !seen[entry.ID]", "ok && len(entries) < ItemCap", "duplicate ids are kept")
m(S, 'raw["hidden"] == true', 'raw["hidden"] != nil', "any hidden value hides")
m(S, 'raw["hidden"] == true', 'raw["hidden"] == false', "hidden:false hides, hidden:true does not")
m(S, "owned = id > 0", "owned = id >= 0", "title_id 0 is owned")
m(S, "owned = id > 0", "owned = id != 0", "negative title_id is owned")
m(S, "owned = s != \"\"", "owned = len(s) >= 0", "an empty string title_id is owned")
m(S, "number = string(number.(json.Number))", 'number = string(number.(json.Number)) + "0"', "integer tmdb ids get a trailing 0")
m(S, '"owned_on", "ask"}', '"owned_on"}', "the ask field is not handed on")
m(S, '"owned_on", "ask"}', '"ask"}', "the owned_on field is not handed on")
m(S, '"poster", "backdrop",', '"backdrop",', "the poster is not handed on")
m(S, '"year", "genres",', '"genres",', "the year is not handed on")
m(S, '"owned_on", "ask"}', '"owned_on", "ask", "trailer_key"}', "trailer_key is handed on")
m(S, '"owned_on", "ask"}', '"owned_on", "ask", "card_art"}', "card_art is handed on")
m(S, '"owned_on", "ask"}', '"owned_on", "ask", "fresh"}', "fresh is handed on")
m(S, '"kind": g.kind,', '"kind": raw["kind"],', "the item's own kind is used")
m(S, '"in_library": owned}', '"in_library": owned && false}', "ownership is lost")
m(S, '"tmdb_id": number,', '"tmdb_id": raw["tmdb_id"],', "a top-level tmdb_id is used")
# ---- ranking
m(S, "taken[e.ID] = true", "_ = taken", "exact hits are not taken out of the rest")
m(S, "len(picked) < SearchTopCap {\n\t\t\t\tpicked = append(picked, group[rank])", "len(picked) < SearchTopCap+1 {\n\t\t\t\tpicked = append(picked, group[rank])", "7 top matches", "the final slice still cuts to the cap; with M40 and M41 the cap is enforced twice")
m(S, "len(picked) < SearchTopCap {\n\t\t\t\tpicked = append(picked, group[rank])", "true {\n\t\t\t\tpicked = append(picked, group[rank])", "the loop does not stop at the cap", "the final slice cuts to the cap anyway")
m(S, "return picked[:min(len(picked), SearchTopCap)]", "return picked", "the final cut is gone", "the loop already stops at the cap, and at most two exact hits come first")
m(S, "wanted := text.Lower(strings.TrimFunc(term, searchSpace))", "wanted := text.Lower(term)", "the term's space is not trimmed")
m(S, "text.Lower(strings.TrimFunc(e.Title.Title, searchSpace)) == wanted", "text.Lower(e.Title.Title) == wanted", "a title's space is not trimmed")
m(S, "wanted := text.Lower(strings.TrimFunc(term, searchSpace))", "wanted := strings.ToLower(strings.TrimFunc(term, searchSpace))", "simple lower casing of the term")
m(S, "text.Lower(strings.TrimFunc(e.Title.Title, searchSpace)) == wanted", "strings.ToLower(strings.TrimFunc(e.Title.Title, searchSpace)) == wanted", "simple lower casing of titles")
m(S, "wanted := text.Lower(strings.TrimFunc(term, searchSpace))", "wanted := strings.ToUpper(strings.TrimFunc(term, searchSpace))", "upper casing of the term")
m(S, "\t\t\t\tbreak\n", "\t\t\t\tcontinue\n", "every exact hit of a group is taken, not the first")
m(S, "longest = max(longest, len(rest[i]))", "longest = len(rest[i])", "the longest group is the last")
m(S, "unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f", "unicode.IsSpace(r)", "the separator controls are not space")
m(S, "groups := [][]Entry{movies, shows}", "groups := [][]Entry{shows, movies}", "shows rank before movies")
# ---- the search answer
m(S, 'kind == "all" && len(found["movie"]) > 0 && len(found["show"]) > 0', 'kind == "all" && (len(found["movie"]) > 0 || len(found["show"]) > 0)', "the top row needs one group")
m(S, 'len(found["show"]) > 0 {\n\t\tlisted', 'len(found["show"]) >= 0 {\n\t\tlisted', "the top row needs no shows")
m(S, 'Heading: "Top matches"', 'Heading: "Top"', "top heading")
m(S, 'Type: "search_top", Layout: "poster"', 'Type: "search_top", Layout: "wide"', "top layout")
m(S, 'Type: "search_" + g.key, Layout: "poster"', 'Type: "search_" + g.key, Layout: "wide"', "group layout")
m(S, 'Upstream: "top"', 'Upstream: "tops"', "top row id")
m(S, "Heading: g.heading", 'Heading: "Results"', "group heading")
m(S, "len(parts) < len(specs)", "len(parts) <= len(specs)", "a whole answer is partial")
m(S, "len(parts) == 0", "len(parts) < 0", "no part is an answer")
m(S, "usable && result != nil", "usable", "a nil result is used")
m(S, "SchemaVersion: 2, GeneratedAt: stamp, Source: source, Type: kind, Q: term", "SchemaVersion: 1, GeneratedAt: stamp, Source: source, Type: kind, Q: term", "schema version 1")
m(S, "Type: kind, Q: term", "Type: kind, Q: raw", "q is the raw term")
m(S, "Type: kind, Q: term", 'Type: "all", Q: term', "type is always all")
m(S, "const SearchBytes = 90 * 1024", "const SearchBytes = 96 * 1024", "cap 96 KiB")
m(S, "return searchWithin(kind, raw, label, load, SearchBytes)", "return searchWithin(kind, raw, label, load, 1<<30)", "Search never trims")
m(S, "out.Source = partialIfLive(r.Source)", "out.Source = r.Source", "a trimmed answer stays live")
m(S, "out.Titles = keepTitles(r.Titles, out.Rows, nil)", "out.Titles = r.Titles", "a trimmed answer keeps every title")
m(S, "out.Rows = trimRows(r.Rows, count)", "out.Rows = r.Rows", "trimming leaves the rows")
m(S, "contract.Fit(limit, r, ItemCap-1,", "contract.Fit(limit, r, ItemCap-2,", "at most 18 items survive a trim")
m(S, "contract.Fit(limit, r, ItemCap-1,", "contract.Fit(limit, r, ItemCap,", "trim search may keep all 20 items", "when the full answer does not fit, 20 trimmed items is the full answer plus the word partial, which does not fit either")
m(S, "func (*SearchResponse) NoStore() bool { return true }", "func (*SearchResponse) NoStore() bool { return false }", "a search answer may be stored")
# ---- people
m(P, "PeopleCap     = 96", "PeopleCap     = 97", "97 people")
m(P, "PersonNameCap = 60", "PersonNameCap = 61", "name cap 61")
m(P, "PersonDeptCap = 24", "PersonDeptCap = 25", "department cap 25")
m(P, "[1-9][0-9]{0,17}", "[0-9][0-9]{0,17}", "person id may start with 0")
m(P, "[1-9][0-9]{0,17}", "[1-9][0-9]{0,18}", "person id of 19 digits")
m(P, "[1-9][0-9]{0,5} titles?", "[1-9][0-9]{0,6} titles?", "note of seven digits")
m(P, "[1-9][0-9]{0,5} titles?", "[0-9][0-9]{0,5} titles?", "note of 0 titles")
m(P, "titles?\\z", "titles\\z", "note '1 title' refused")
m(P, 'portraitSize = "h632"', 'portraitSize = "w185"', "portrait size")
m(P, 'name := public(item["name"], PersonNameCap)', 'name := plain(item["name"], PersonNameCap)', "a private name is shown")
m(P, 'Department: public(item["department"], PersonDeptCap)', 'Department: plain(item["department"], PersonDeptCap)', "a private department is shown")
m(P, 'len(entries) == PeopleCap || name == "" ||', "len(entries) == PeopleCap ||", "a nameless person is kept")
m(P, "len(entries) == PeopleCap ||", "len(entries) > PeopleCap ||", "the 97th person is kept")
m(P, "|| !isString ||", "|| !isString && false ||", "a non-string id is kept", "an id that is not a string reads as '' here, which the id pattern refuses")
m(P, "if seen[id] {\n\t\t\tcontinue\n\t\t}", "if false {\n\t\t\tcontinue\n\t\t}", "duplicate people are kept")
m(P, "if listed == nil { // an empty Go slice may be sent as null", "if false { // an empty Go slice may be sent as null", "null people is unusable")
m(P, "if _, ok := listed.([]any); !ok {\n\t\treturn nil", "if _, ok := listed.([]any); !ok {\n\t\tlisted = []any{}", "a non-list people is a usable empty answer")
m(P, 'listed, ok := obj["people"]\n\tif !ok {\n\t\treturn nil', 'listed, ok := obj["people"]\n\tif !ok {\n\t\tlisted = []any{}', "a missing people key is a usable empty answer")
m(P, 'item["profile"]', 'item["image"]', "the profile is not read")
m(P, 'item["note"].(string)', 'item["notes"].(string)', "the note is not read")
m(P, "ok && countNote.MatchString(note)", "ok", "any note is kept")
m(P, "/api/v1/people/search?q=", "/api/v1/people/find?q=", "people search path")
m(P, "/api/v1/people/shelves/library", "/api/v1/people/library", "library path")
m(P, 'Name: "search people library"', 'Name: "search library"', "library part name")
m(P, "text.DecodeTerm(raw)", "text.NormalizeTerm(raw)", "people q is not percent-decoded")
m(P, 'label("people", term)', 'label("movie", term)', "people name uses the movie kind")
m(P, "if label == nil {\n\t\treturn \"\", Spec{}, ErrNoLabeler", "if label == nil && false {\n\t\treturn \"\", Spec{}, ErrNoLabeler", "a nil people labeler is not refused")
m(P, "map[string]Part{spec.Name: part}, false)", "map[string]Part{spec.Name: part}, true)", "a people answer is partial")
m(P, "ID: text.RowID(row)", 'ID: text.RowID("people")', "library row id is people")
m(P, 'Layout: "portrait"', 'Layout: "poster"', "people layout")
m(P, 'Type: "search_" + row', 'Type: "search_people"', "library row type")
m(P, 'peopleAnswer(PeopleLibrarySpec(), "", "library", "From your Library", load)', 'peopleAnswer(PeopleLibrarySpec(), "", "library", "People", load)', "library heading")
m(P, "len(result.Entries) > 0", "len(result.Entries) >= 0", "an empty answer has a row")
m(P, "PersonRef{ID: e.ID, Note: e.Note}", "PersonRef{ID: e.ID}", "notes are not listed")
m(P, "if _, held := people[e.ID]; !held {", "if true {", "a later copy replaces the person", "the parser already lists each id once")
m(P, "SchemaVersion: 2, GeneratedAt: stamp, Source: source, Type: \"people\", Q: term", "SchemaVersion: 2, GeneratedAt: stamp, Source: source, Type: \"people\", Q: \"x\"", "q is x")
m(P, "!ok || !usable || result == nil", "!ok || !usable", "a nil people result is used")
m(P, "func (*PeopleResponse) NoStore() bool { return true }", "func (*PeopleResponse) NoStore() bool { return false }", "a people answer may be stored")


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
    scratch = tempfile.mkdtemp(prefix="t3c-mut-")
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
    header = ["T3c mutation matrix (scratch copies; real tree untouched)", "mutations: %d  compiled+killed: %d  equivalent (documented): %d  survived (unexplained): %d  compile/match failures: %d"
              % (len(muts), killed, equivalent, len(survived), len([i for i in results if results[i][0] in ("COMPILE_FAIL",) or results[i][0].startswith("NO_MATCH")])), ""]
    open(os.path.join(HERE, "mutation-matrix.txt"), "w").write("\n".join(header + lines) + "\n")
    shutil.rmtree(scratch, ignore_errors=True)
    print("\n".join(header))
    for line in lines:
        if "KILLED" not in line.split()[1]:
            print(line)


if __name__ == "__main__":
    main()
