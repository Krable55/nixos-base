"""Mutation run for internal/catalog in scratch copies of the module (never the working tree).
Each mutant changes one occurrence of one pattern in one non-test file; the catalog tests (no fuzzing,
the differential included) must fail for it to be killed.

usage: python3 -I -B mutate.py MODULE_DIR OUT.json SCRATCH_DIR"""
import concurrent.futures as cf
import json
import os
import re
import shutil
import subprocess
import sys

SRC = os.path.abspath(sys.argv[1]); OUT = sys.argv[2]; SCRATCH = sys.argv[3]
REL = "internal/catalog"
PATTERNS = [
    (r"!=", "=="), (r"==", "!="), (r"&&", "||"), (r"\|\|", "&&"), (r" < ", " <= "), (r" > ", " >= "),
    (r"cache\.Gone", "cache.Propagate"), (r"cache\.Propagate", "cache.Gone"), (r"cache\.Gone", "cache.Fallback"),
    (r"Log\(Info,", "Log(Warning,"), (r"slot: true", "slot: false"), (r"\bplain\)", "known)"), (r"\bknown\)", "plain)"),
    (r"partTitle, final", "partTitle, plain"), (r"4 \* second", "5 * second"), (r"return 5 \* second", "return 4 * second"),
    (r"defer l\.slots\.Release\(\)", "_ = 0"), (r"q\.setFault\(err\)", "_ = err"), (r"lim: c\.searchLim\}", "lim: c.titleLim}"),
    (r"c\.searchLim, slot: true", "c.titleLim, slot: true"), (r"partShelf,", "partSearch,"),
    (r"q\.loader\(partDownloadsSlow", "q.loader(partDownloadsLive"), (r"\b512\}", "511}"), (r"\b64\}", "63}"),
    (r"\b128\}", "127}"), (r"\b256\}", "255}"), (r"60 \* second", "5 * second"), (r"Stale: hour", "Stale: 24 * hour"),
    (r"6, 1\.5, 4", "6, 1.5, 5"), (r"6, 1\.5, 4", "7, 1.5, 4"), (r"6, 1\.5, 4", "6, 2.0, 4"),
    (r"24, 6\.0, 12", "24, 6.0, 11"), (r"24, 6\.0, 12", "23, 6.0, 12"), (r"24, 6\.0, 12", "24, 5.0, 12"),
    (r"Status: 429", "Status: 503"), (r"Status: 404", "Status: 503"), (r"Status: 400", "Status: 500"),
    (r"Status: 503", "Status: 500"), (r"q\.deliver\(out\)", "_ = out"),
    (r"return nil, lim\.lim\.refuse\(spec\.Name\)", "return nil, ue"), (r"l\.refusals\.Add\(name\)", "_ = name"),
    (r"table = contract\.Search", "table = contract.General"), (r"table = contract\.Title", "table = contract.General"),
    (r"OnTimeout: c\.timedOut", "OnTimeout: nil"), (r"!resp\.Kept\(\)", "false"),
    (r"context\.WithoutCancel\(ctx\)", "ctx"), (r"Fetched: q\.c\.cfg\.Clock\.Wall\(\)", "Fetched: time.Time{}"),
    (r"kind = upstream\.KindUnavailable", "kind = upstream.KindNotFound"), (r"needed = c\.cfg\.TitleLabel", "_ = c.cfg.TitleLabel"),
    (r"\"panic\"", "\"cache\""), (r"\"closed\"", "\"cache\""), (r"c\.cfg\.Log\(Error, \"internal error: kind\"\)", "_ = 0"),
    (r"until \+= c\.cfg\.Clock\.Mono\(\)", "_ = 0"), (r"cache\.Forever", "5 * second"),
    (r"s\.cache\.Close\(\)", "_ = s"), (r"s\.cache\.Wait\(\)", "_ = s"), (r"return nil, ErrConfig", "return nil, nil"),
]


def mutants():
    for name in sorted(os.listdir(os.path.join(SRC, REL))):
        if not name.endswith(".go") or name.endswith("_test.go"):
            continue
        lines = open(os.path.join(SRC, REL, name)).read().split("\n")
        for i, line in enumerate(lines):
            s = line.strip()
            if s.startswith("//") or s.startswith("import") or s.startswith('"'):
                continue
            for pat, rep in PATTERNS:
                for m in re.finditer(pat, line):
                    new = line[:m.start()] + rep + line[m.end():]
                    yield {"file": name, "line": i + 1, "pattern": pat, "old": s, "new": new.strip(),
                           "lines": lines[:i] + [new] + lines[i + 1:]}


def work(args):
    mut, root = args
    path = os.path.join(root, REL, mut["file"])
    orig = open(path).read()
    open(path, "w").write("\n".join(mut["lines"]))
    try:
        b = subprocess.run(["go", "vet", "./" + REL], cwd=root, capture_output=True, timeout=180)
        if b.returncode != 0 and any(w in b.stderr for w in (b"undefined", b"cannot use", b"mismatched",
                                                             b"declared and not used", b"invalid", b"not used")):
            res = "nocompile"
        else:
            try:
                r = subprocess.run(["go", "test", "-count=1", "-timeout", "120s", "./" + REL], cwd=root,
                                   capture_output=True, timeout=200)
                out = r.stdout + r.stderr
                res = "survived" if r.returncode == 0 else ("nocompile" if b"build failed" in out else "killed")
            except subprocess.TimeoutExpired:
                res = "killed(timeout)"
    finally:
        open(path, "w").write(orig)
    return {k: v for k, v in mut.items() if k != "lines"} | {"result": res}


def main():
    muts = list(mutants())
    workers = 4
    roots = []
    for w in range(workers):
        root = os.path.join(SCRATCH, "mut%d" % w)
        shutil.rmtree(root, ignore_errors=True)
        shutil.copytree(SRC, root)
        roots.append(root)
    jobs = {w: [] for w in range(workers)}
    for i, m in enumerate(muts):
        jobs[i % workers].append(m)

    def run(w):
        return [work((m, roots[w])) for m in jobs[w]]

    results = []
    with cf.ThreadPoolExecutor(workers) as pool:
        for part in pool.map(run, range(workers)):
            results += part
    for root in roots:
        shutil.rmtree(root, ignore_errors=True)
    json.dump(results, open(OUT, "w"), indent=1)
    counts = {}
    for r in results:
        counts[r["result"]] = counts.get(r["result"], 0) + 1
    print("mutants %d %s" % (len(results), counts))
    for r in results:
        if r["result"] == "survived":
            print("SURVIVED %s:%d %s -> %s" % (r["file"], r["line"], r["old"], r["new"]))


if __name__ == "__main__":
    main()
