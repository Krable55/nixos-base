"""Mutation run for internal/media/relay in scratch copies of the module (never the working tree).
Each mutant changes one occurrence of one pattern in one non-test file; the relay tests (no fuzzing)
must fail for it to be killed. Writes JSON results to argv[2]."""
import json, os, re, shutil, subprocess, sys, tempfile, concurrent.futures as cf
SRC = os.path.abspath(sys.argv[1]); OUT = sys.argv[2]; SCRATCH = sys.argv[3]
REL = "internal/media/relay"
PATTERNS = [(r"!=", "=="), (r"==", "!="), (r"&&", "||"), (r"\|\|", "&&"), (r" < ", " <= "), (r" > ", " >= "),
            (r"!ok", "ok"), (r"!live", "live"), (r"\bcancel\(\)", "_ = 0"), (r"\brelease\(\)", "_ = 0"),
            (r"closeBody\(resp\)", "_ = resp"), (r"\bunlock\(\)", "_ = 0"), (r"h\.state\.CompareAndSwap\(cur, next\)", "true"),
            (r"return nil, ErrLeft", "return nil, ErrUpstream"), (r"ErrNotFound", "ErrUnavailable"), (r"ErrLeft", "ErrNotFound"),
            (r"stream\.Audio", "stream.Video"), (r"stream\.Video", "stream.Audio"), (r"r\.segSlots", "r.mp4Slots"),
            (r"r\.manifestSlots", "r.segSlots"), (r"status: 0", "status: 502"), (r"403", "401"), (r"409", "410"),
            (r"fired <- true", "fired <- false"), (r"m\.s\.Close\(\)", "_ = 0"), (r"\"hls\"", "\"HLS\""), (r"/m\.m3u8", "/v.m3u8")]
def mutants():
    for name in sorted(os.listdir(os.path.join(SRC, REL))):
        if not name.endswith(".go") or name.endswith("_test.go") or name == "redact.go":
            continue
        lines = open(os.path.join(SRC, REL, name)).read().split("\n")
        for i, line in enumerate(lines):
            s = line.strip()
            if s.startswith("//") or s.startswith("import") or s.startswith('"'):
                continue
            for pat, rep in PATTERNS:
                for m in re.finditer(pat, line):
                    new = line[:m.start()] + rep + line[m.end():]
                    yield {"file": name, "line": i + 1, "pattern": pat, "old": line.strip(), "new": new.strip(),
                           "lines": lines[:i] + [new] + lines[i + 1:]}
def work(args):
    idx, mut, root = args
    path = os.path.join(root, REL, mut["file"]); orig = open(path).read()
    open(path, "w").write("\n".join(mut["lines"]))
    try:
        b = subprocess.run(["go", "vet", "./" + REL], cwd=root, capture_output=True, timeout=120)
        if b.returncode != 0 and b"vet:" not in b.stderr and (b"cannot" in b.stderr or b"undefined" in b.stderr or b"mismatched" in b.stderr or b"invalid" in b.stderr):
            res = "nocompile"
        else:
            try:
                r = subprocess.run(["go", "test", "-count=1", "-timeout", "60s", "./" + REL], cwd=root, capture_output=True, timeout=150)
                res = "survived" if r.returncode == 0 else ("nocompile" if b"build failed" in r.stdout + r.stderr else "killed")
            except subprocess.TimeoutExpired:
                res = "killed(timeout)"
    finally:
        open(path, "w").write(orig)
    return {k: v for k, v in mut.items() if k != "lines"} | {"result": res}
def main():
    muts = list(mutants())
    roots = []
    for w in range(4):
        root = os.path.join(SCRATCH, "mut%d" % w)
        shutil.rmtree(root, ignore_errors=True)
        shutil.copytree(SRC, root, ignore=shutil.ignore_patterns(".git"))
        roots.append(root)
    results = [None] * len(muts)
    import queue, threading
    free = queue.Queue(); [free.put(r) for r in roots]
    def run(i):
        root = free.get()
        try: results[i] = work((i, muts[i], root))
        finally: free.put(root)
    with cf.ThreadPoolExecutor(4) as ex:
        list(ex.map(run, range(len(muts))))
    json.dump(results, open(OUT, "w"), indent=1)
    from collections import Counter
    print(len(results), Counter(r["result"] for r in results))
    for r in results:
        if r["result"] == "survived":
            print("SURVIVED %s:%d %s  ->  %s" % (r["file"], r["line"], r["old"], r["new"]))
    for root in roots: shutil.rmtree(root, ignore_errors=True)
main()
