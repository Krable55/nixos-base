"""T3e mutation testing: each mutant is one textual change to a downloads*.go production file, applied in a
scratch copy of the Go module (never the real tree). A mutant must compile; it is killed if the downloads
tests fail. Run:  python3 -I -B mutate.py SCRATCH_DIR [ids...]   (writes mutation-matrix.txt next to this file)
"""
import concurrent.futures
import os
import shutil
import subprocess
import sys
import time

HERE = os.path.dirname(os.path.abspath(__file__))
MODULE = os.path.abspath(os.path.join(HERE, "..", "..", "..", "packages", "holyarrs-tv-proxy-go"))
SCRATCH = sys.argv[1]
ONLY = set(sys.argv[2:])
TESTS = "Download|BuildDownloads"
D, P, R, B = ("internal/views/downloads.go", "internal/views/downloads_parse.go", "internal/views/downloads_rows.go",
              "internal/views/downloads_build.go")

M = [
    # downloads.go: route, partitions, ids, page
    ("M01", D, "(all|movies|shows)", "(all|movies)"),
    ("M02", D, r"(all|movies|shows)\z`)", "(all|movies|shows)`)"),  # run 1 had an extra ")": rewritten
    ("M03", D, "`^/tv/v2/downloads", "`/tv/v2/downloads"),
    ("M04", D, "Fresh: 5 * time.Second", "Fresh: 6 * time.Second"),
    ("M05", D, "Stale: 120 * time.Second", "Stale: 121 * time.Second"),
    ("M06", D, "120 * time.Second, Entries: 1}", "120 * time.Second, Entries: 2}"),
    ("M07", D, "Fresh: 300 * time.Second", "Fresh: 299 * time.Second"),
    ("M08", D, "Stale: 24 * time.Hour", "Stale: 23 * time.Hour"),
    ("M09", D, "24 * time.Hour, Entries: 2}", "24 * time.Hour, Entries: 1}"),
    ("M10", D, '"download:" + strconv', '"download" + strconv'),
    ("M11", D, "[:16]", "[:15]"),
    ("M12", D, 'return "dl-" + hex', 'return "dl_" + hex'),
    ("M13", D, "key = append([]byte(nil), key...)", "_ = key"),
    ("M14", D, "DownloadsBytes = 30 * 1024", "DownloadsBytes = 30*1024 + 1"),
    ("M15", D, "if _, ok := downloadKinds[kind]; !ok {\n\t\treturn nil, nil, ErrBadType\n\t}\n\tif ids",
     "if _, ok := downloadKinds[kind]; !ok && false {\n\t\treturn nil, nil, ErrBadType\n\t}\n\tif ids"),
    ("M16", D, "if ids == nil {", "if ids == nil && false {"),
    ("M17", D, "if live == nil || slow == nil {", "if live == nil {"),
    ("M18", D, "for name, p := range <-slowParts {\n\t\tparts[name] = p\n\t}",
     "for name := range <-slowParts {\n\t\t_ = name\n\t}"),
    ("M19", D, "for name, p := range live(DownloadsLiveSpecs(ids)) {\n\t\tparts[name] = p\n\t}",
     "for name := range live(DownloadsLiveSpecs(ids)) {\n\t\t_ = name\n\t}"),
    ("M20", D, "go func() { slowParts <- slow(DownloadsSlowSpecs()) }()", "slowParts <- slow(DownloadsSlowSpecs())"),
    # downloads_parse.go: primitives
    ("P01", P, "return int(r-run[0]) % 10", "return int(r-run[0]) % 9"),
    ("P02", P, "n = n*10 + downloadDigitValue(r)", "n = n*11 + downloadDigitValue(r)"),
    ("P03", P, "if !ok || n < low || n > high {", "if !ok || n <= low || n > high {"),
    ("P04", P, "if !ok || n < low || n > high {", "if !ok || n < low || n >= high {"),
    ("P05", P, r"(?:\.D{1,9})?", r"(?:\.D{1,8})?"),
    ("P06", P, "`^(D{4})-", "`^(D{3,4})-"),
    ("P07", P, "(Z|[+-]D{2}:D{2})", "(Z|[+]D{2}:D{2})"),
    ("P08", P, "if !(1970 <= year", "if !(1971 <= year"),
    ("P09", P, "year <= 2100 &&", "year < 2100 &&"),
    ("P10", P, "month <= 12 &&", "month < 12 &&"),
    ("P11", P, "1 <= month &&", "0 <= month &&"),
    ("P12", P, "1 <= day &&", "0 <= day &&"),
    ("P13", P, "day <= 31 &&", "day <= 30 &&"),
    ("P14", P, "hour < 24 &&", "hour <= 24 &&"),
    ("P15", P, "minute < 60 && second", "minute <= 60 && second"),
    ("P16", P, "second < 61)", "second < 60)"),
    ("P17", P, "downloadNumber(string(zone[1:3]))*3600", "downloadNumber(string(zone[1:3]))*360"),
    ("P18", P, "downloadNumber(string(zone[4:]))*60", "downloadNumber(string(zone[4:]))*61"),
    ("P19", P, "\t\t\toffset = -offset\n", "\t\t\toffset = +offset\n"),
    ("P20", P, "at.Add(-time.Duration(offset)", "at.Add(time.Duration(offset)"),
    ("P21", P, "if err != nil && !math.IsInf(f, 0) {", "if err != nil {"),
    ("P22", P, 'hint == "checking" || hint == "moving"', 'hint == "moving"'),
    ("P23", P, 'case "waiting":\n\t\treturn "queued"', 'case "waiting":\n\t\treturn "paused"'),
    ("P24", P, "ok && p >= 1 {", "ok && p > 1 {"),
    ("P25", P, 'case "waiting_to_import", "importing":', 'case "waiting_to_import":'),
    ("P26", P, 'if raw["replaced"] == true {\n\t\t\treturn "done"', 'if raw["replaced"] != nil {\n\t\t\treturn "done"'),
    ("P27", P, 'case "import_refused":\n\t\treturn "failed"', 'case "import_refused":\n\t\treturn "done"'),
    ("P28", P, 'phase == "done" && raw["state"] == "seeding"', 'phase == "done" && raw["seeding"] == true'),
    ("P29", P, "return ok1 && ok2 && taken < total", "return ok1 && ok2 && taken <= total"),
    ("P30", P, 'downloadWhole(pack["total"], 0, 100000)', 'downloadWhole(pack["total"], 0, 99999)'),
    ("P31", P, 'if phase := raw["phase"]; phase == "failed" || phase == "vanished" {',
     'if phase := raw["phase"]; phase == "failed" {'),
    ("P32", P, 'if (stage == "done" || stage == "seeding") && downloadPartialPack(raw) {',
     'if stage == "done" && downloadPartialPack(raw) {'),
    ("P33", P, 'if raw["client_hint"] == "moving" {\n\t\t\treturn "Moving"',
     'if raw["client_hint"] == "checking" {\n\t\t\treturn "Moving"'),
    ("P34", P, 'if raw["seeding"] == true {', 'if raw["seeding"] != nil {'),
    ("P35", P, '"decide": "Review"', '"decide": "Decide"'),
    ("P36", P, 'ok && downloadHints[hint] != "" {', 'ok {'),
    ("P37", P, 'if raw["phase"] == "stalled" {\n\t\treturn downloadStalledHint', 'if false {\n\t\treturn downloadStalledHint'),
    ("P38", P, "utf8.RuneCountInString(text) > downloadNoteCap", "utf8.RuneCountInString(text) >= downloadNoteCap"),
    ("P39", P, "utf8.RuneCountInString(text) > downloadNoteCap", "utf8.RuneCountInString(text[:0])+len(text) > downloadNoteCap"),  # run 1: unused import, rewritten
    ("P40", P, '\t"In the library.": true,\n', "\n"),
    ("P41", P, "(?:, SD{2}ED{2,4}){0,9}", "(?:, SD{2}ED{2,4}){0,10}"),
    ("P42", P, "`^D{1,4} of D{1,4}", "`^D{1,5} of D{1,4}"),
    ("P43", P, " needs? a decision)?", " needs a decision)?"),
    ("P44", P, " looks? for another copy)?", " looks for another copy)?"),
    ("P45", P, "`^(?:100|[1-9]?[0-9])% done", "`^(?:100|[0-9]?[0-9])% done"),
    ("P46", P, "math.Min(math.Max(p, 0), 1) * 100", "math.Max(p, 0) * 100"),
    ("P47", P, "return int(math.Min(math.Max(p, 0), 1) * 100)", "return int(math.Round(math.Min(math.Max(p, 0), 1) * 100))"),
    ("P48", P, "const downloadNoteCap = 200", "const downloadNoteCap = 199"),
    ("P49", P, 'case "paused", "stalled":\n\t\treturn phase', 'case "paused", "stalled":\n\t\treturn "paused"'),
    ("P50", P, 'case "failed", "vanished":', 'case "failed":'),
    ("P51", P, 'if hint, ok := raw["client_hint"].(string); ok', 'if hint, ok := raw["phase"].(string); ok'),
    ("P52", P, "`^D{1,4} of D{1,4} episodes", "`^D{1,4} of D{1,3} episodes"),
    ("P53", P, "return downloadHints[hint]", 'return "To a new folder"'),
    # downloads_rows.go: parsers
    ("R01", R, "const downloadBytesCap = 1 << 53", "const downloadBytesCap = 1 << 52"),
    ("R02", R, "const downloadETACap = 30 * 24 * 3600", "const downloadETACap = 29 * 24 * 3600"),
    ("R03", R, '`json:"progress"`', '`json:"progress,omitempty"`'),
    ("R04", R, "\t\t\titem.ETA = &eta\n", "\t\t\t_ = eta\n"),
    ("R05", R, 'if raw["client_item"] == true ||', 'if raw["client_item"] != nil ||'),
    ("R06", R, '|| raw["outside"] == true {', '|| false {'),
    ("R07", R, 'downloadWhole(raw["id"], 1, downloadBytesCap)', 'downloadWhole(raw["id"], 0, downloadBytesCap)'),
    ("R08", R, '(kind != "movie" && kind != "show") || !downloadPhases', 'kind == "" || !downloadPhases'),
    ("R09", R, '|| phase == "removed" {', "{"),
    ("R10", R, 'if name == "" {\n\t\treturn DownloadRow{}, false // never', 'if false {\n\t\treturn DownloadRow{}, false // never'),
    ("R11", R, 'popularPlain(raw["title"], 200)', 'popularPlain(raw["title"], 199)'),
    ("R12", R, 'downloadWhole(raw["year"], 1870, 2100)', 'downloadWhole(raw["year"], 1869, 2100)'),
    ("R13", R, 'if kind == "show" {\n\t\titem.Covers', 'if kind != "" {\n\t\titem.Covers'),
    ("R14", R, 'popularPlain(raw["covers"], 80)', 'popularPlain(raw["covers"], 79)'),
    ("R15", R, 'popularPlain(raw["version"], 32)', 'popularPlain(raw["version"], 31)'),
    ("R16", R, 'downloadWhole(raw["size"], 1, downloadBytesCap)', 'downloadWhole(raw["size"], 2, downloadBytesCap)'),
    ("R17", R, 'if stage == "downloading" {\n\t\titem.Speed', 'if stage != "" {\n\t\titem.Speed'),
    ("R18", R, 'downloadWhole(raw["eta"], 0, downloadETACap)', 'downloadWhole(raw["eta"], 1, downloadETACap)'),
    ("R19", R, 'if stage == "done" || stage == "seeding" {\n\t\titem.FinishedAt', 'if stage == "done" {\n\t\titem.FinishedAt'),
    ("R20", R, 'item.FinishedAt = downloadStamp(raw["updated_at"])', '_ = raw["updated_at"]'),
    ("R21", R, '"waiting_to_import": true, "importing": true}', '"waiting_to_import": true, "importing": false}'),
    ("R22", R, 'downloadNowPhases = map[string]bool{"waiting": true, "downloading": true, "stalled": true, "paused": true,',
     'downloadNowPhases = map[string]bool{"waiting": true, "downloading": true, "stalled": true, "paused": false,'),
    ("R23", R, "if ok && !seen[row.Item.ID] {", "if ok {"),
    ("R24", R, 'if _, ok := obj["downloads"].([]any); !ok {', 'if _, ok := obj["downloads"].([]any); !ok && false {'),
    ("R25", R, "\t\t\t\tout.ByTitle[number] = poster\n", "\t\t\t\tif _, held := out.ByTitle[number]; !held {\n\t\t\t\t\tout.ByTitle[number] = poster\n\t\t\t\t}\n"),
    ("R26", R, 'if kind := title["kind"]; !ok || (kind != "movie" && kind != "show") || !isList {',
     'if kind := title["kind"]; !ok || kind == "" || !isList {'),
    ("R27", R, "poster := artwork(art[0])", "poster := artwork(art[len(art)-1])"),
    ("R28", R, "ok && (out.Bytes == 0 || size < out.Bytes) {", "ok && (out.Bytes == 0 || size > out.Bytes) {"),
    ("R29", R, 'downloadWhole(status["free_space"], 1, downloadBytesCap)', 'downloadWhole(status["free_space"], 0, downloadBytesCap)'),
    ("R30", R, 'if _, ok := obj["clients"].([]any); !ok {', 'if _, ok := obj["clients"].([]any); !ok && false {'),
    ("R31", R, 'if _, ok := obj["titles"].([]any); !ok {', 'if _, ok := obj["titles"].([]any); !ok && false {'),
    ("R32", R, '"/api/v1/downloads/view?limit=100&outside_limit=1"', '"/api/v1/downloads/view?limit=101&outside_limit=1"'),
    ("R33", R, 'downloadsTitlesName  = "downloads titles"', 'downloadsTitlesName  = "downloads title"'),
    ("R34", R, '"/api/v1/titles?brief=1"', '"/api/v1/titles"'),
    ("R35", R, '"/api/v1/downloads/clients"', '"/api/v1/downloads/client"'),
    ("R36", R, "\"failed\": true, \"vanished\": true, \"removed\": true,", "\"failed\": true, \"vanished\": false, \"removed\": true,"),
    ("R37", R, '`json:"eta,omitempty"`', '`json:"eta_s,omitempty"`'),
    ("R38", R, "if len(art) > 0 {", "if len(art) > 1 {"),
    ("R39", R, 'status, ok := client["status"].(map[string]any)', 'status, ok := client["state"].(map[string]any)'),
    ("R40", R, 'downloadsViewName    = "downloads view"', 'downloadsViewName    = "downloads views"'),
    # downloads_build.go: builder and fit
    ("B01", B, '"Downloading now", []string{"downloading", "stalled", "checking", "importing"}, 20}',
     '"Downloading now", []string{"downloading", "stalled", "checking", "importing"}, 19}'),
    ("B02", B, '"Recently finished", []string{"done", "seeding"}, 10}', '"Recently finished", []string{"done", "seeding"}, 11}'),
    ("B03", B, '"Needs attention"', '"Needs Attention"'),
    ("B04", B, '[]string{"downloading", "stalled", "checking", "importing"}', '[]string{"downloading", "stalled", "importing"}'),
    ("B05", B, '[]string{"queued", "paused"}', '[]string{"queued"}'),
    ("B06", B, '"shows": {"show"}}', '"shows": {"show", "movie"}}'),
    ("B07", B, "case a.Item.FinishedAt > b.Item.FinishedAt:\n\t\t\t\t\treturn -1",
     "case a.Item.FinishedAt > b.Item.FinishedAt:\n\t\t\t\t\treturn 1"),
    ("B08", B, "slices.SortStableFunc(found,", "slices.SortFunc(found,"),
    ("B09", B, "\t\t\t\titem.Poster = poster\n", "\t\t\t\t_ = poster\n"),
    ("B10", B, "\t\tif row.Now {\n\t\t\tr.ActiveCount++", "\t\tif row.Now && slices.Contains(wanted, row.Item.Kind) {\n\t\t\tr.ActiveCount++"),
    ("B11", B, "r.FreeBytes = free.Value.(*DownloadFree).Bytes", "_ = free"),
    ("B12", B, "Envelope(parts, !hasTitles || !hasFree)", "Envelope(parts, !hasTitles && !hasFree)"),
    ("B13", B, "if _, ok := p.Value.(*DownloadPosters); ok {", "if true {"),
    ("B14", B, "for i := len(r.Groups) - 1; i >= 0; i-- {", "for i := 0; i < len(r.Groups); i++ {"),
    ("B15", B, "if err != nil || len(body) <= limit {", "if err != nil || len(body) < limit {"),
    ("B16", B, "\t\t\tif trimmed && r.Source == \"live\" {\n\t\t\t\tr.Source = \"partial\"\n\t\t\t\tbody, err = contract.Encode(r)\n\t\t\t}\n\t\t\treturn body, err\n\t\t}\n\t\tlast",
     "\t\t\treturn body, err\n\t\t}\n\t\tlast"),
    ("B17", B, "\t\t\tif trimmed && r.Source == \"live\" {\n\t\t\t\tr.Source = \"partial\"\n\t\t\t\tbody, err = contract.Encode(r)\n\t\t\t}\n\t\t\treturn body, err\n\t\t}\n\t\tlast",
     "\t\t\tif trimmed && r.Source != \"partial\" {\n\t\t\t\tr.Source = \"partial\"\n\t\t\t\tbody, err = contract.Encode(r)\n\t\t\t}\n\t\t\treturn body, err\n\t\t}\n\t\tlast"),
    ("B18", B, "g.Items = g.Items[:len(g.Items)-1]", "g.Items = g.Items[1:]"),
    ("B19", B, "\t\tif last < 0 {\n\t\t\tif trimmed && r.Source == \"live\" {", "\t\tif last < 0 {\n\t\t\tif false {"),
    ("B20", B, "items := []DownloadItem{}", "var items []DownloadItem"),
    ("B21", B, "return buildDownloads(kind, parts, DownloadsBytes)", "return buildDownloads(kind, parts, DownloadsBytes-1)"),
    ("B22", B, "func (*DownloadsResponse) NoStore() bool { return true }", "func (*DownloadsResponse) NoStore() bool { return false }"),
    ("B23", B, "func (*DownloadsResponse) CORS() bool { return true }", "func (*DownloadsResponse) CORS() bool { return false }"),
    ("B24", B, "if _, ok := p.Value.(*DownloadRows); ok {", "if p.Value != nil {"),
    ("B25", B, "if _, ok := p.Value.(*DownloadFree); ok {", "if p.Value != nil {"),
    ("B26", B, "\t\tif g.id == \"finished\" { // newest", "\t\tif g.id == \"attention\" { // newest"),
    ("B27", B, "for _, row := range found[:min(len(found), g.limit)] {", "for _, row := range found[:min(len(found), g.limit+1)] {"),
    ("B28", B, "Count: len(found), Items: items}", "Count: len(items), Items: items}"),
    ("B29", B, "r.ActiveCount++", "r.ActiveCount += 2"),
    ("B30", B, '`json:"free_bytes,omitempty"`', '`json:"free_bytes"`'),
    ("B31", B, "SchemaVersion: 2,", "SchemaVersion: 1,"),
    ("B32", B, "\tparts = downloadParts(parts)\n", "\n"),
]


def run(mutant, worker):
    ident, path, old, new = mutant
    tree = os.path.join(SCRATCH, "w%d" % worker)
    target = os.path.join(tree, path)
    with open(target, encoding="utf-8") as f:
        original = f.read()
    if original.count(old) != 1:
        return ident, "INVALID", "old text occurs %d times" % original.count(old), 0
    with open(target, "w", encoding="utf-8") as f:
        f.write(original.replace(old, new))
    start = time.time()
    try:
        build = subprocess.run(["go", "vet", "./internal/views"], cwd=tree, capture_output=True, text=True, timeout=300)
        if build.returncode != 0:
            return ident, "NO-COMPILE", (build.stdout + build.stderr).strip().splitlines()[-1][:160], time.time() - start
        # Stage 1: the unit, privacy and fuzz-seed tests; stage 2 (only if they pass): the differential.
        test = subprocess.run(["go", "test", "./internal/views", "-run", TESTS, "-skip", "Differential", "-count=1",
                               "-failfast"], cwd=tree, capture_output=True, text=True, timeout=600)
        if test.returncode == 0:
            test = subprocess.run(["go", "test", "./internal/views", "-run", "Differential", "-count=1", "-failfast"],
                                  cwd=tree, capture_output=True, text=True, timeout=900)
        out = test.stdout + test.stderr
        if test.returncode == 0:
            return ident, "SURVIVED", "", time.time() - start
        first = next((line.strip() for line in out.splitlines() if line.strip().startswith("--- FAIL")), "")
        return ident, "KILLED", first[:160], time.time() - start
    except subprocess.TimeoutExpired:
        return ident, "KILLED", "timeout", time.time() - start
    finally:
        with open(target, "w", encoding="utf-8") as f:
            f.write(original)


def main():
    workers = 4
    for w in range(workers):
        tree = os.path.join(SCRATCH, "w%d" % w)
        if os.path.exists(tree):
            shutil.rmtree(tree)
        shutil.copytree(MODULE, tree, ignore=shutil.ignore_patterns("fuzz"))
    todo = [m for m in M if not ONLY or m[0] in ONLY]
    results = {}
    queue = list(todo)
    import threading
    lock = threading.Lock()

    def worker(w):
        while True:
            with lock:
                if not queue:
                    return
                m = queue.pop(0)
            res = run(m, w)
            with lock:
                results[m[0]] = res
                print("%-4s %-10s %5.1fs %s" % (res[0], res[1], res[3], res[2]), flush=True)

    with concurrent.futures.ThreadPoolExecutor(workers) as pool:
        list(pool.map(worker, range(workers)))
    summary = {}
    for res in results.values():
        summary[res[1]] = summary.get(res[1], 0) + 1
    name = "mutation-matrix.txt" if not ONLY else "mutation-matrix-rerun.txt"
    with open(os.path.join(HERE, name), "w", encoding="utf-8") as out:
        out.write("T3e mutation matrix: %d mutants, %s\n" % (len(results), summary))
        for m in todo:
            res = results[m[0]]
            out.write("%s %-10s %s | %s -> %s | %s\n" % (res[0], res[1], m[1].split("/")[-1], m[2].replace("\n", "\\n")[:70],
                                                         m[3].replace("\n", "\\n")[:70], res[2]))
    print("summary", summary)


if __name__ == "__main__":
    main()
