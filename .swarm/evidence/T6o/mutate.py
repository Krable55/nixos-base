"""Mutation run for internal/media/transport/origin.go in scratch copies of the module (never the
working tree). Each mutant changes one occurrence of one pattern on one line; the origin tests and
fuzz seeds (-run HLSOrigin) must fail for it to be killed. argv: module-src out.json scratch-dir."""
import json, os, re, shutil, subprocess, sys, concurrent.futures as cf
SRC = os.path.abspath(sys.argv[1]); OUT = sys.argv[2]; SCRATCH = sys.argv[3]
REL = "internal/media/transport"; FILE = "origin.go"
PATTERNS = [(r"!=", "=="), (r"==", "!="), (r"&&", "||"), (r"\|\|", "&&"), (r" < ", " <= "), (r" > ", " >= "),
            (r"<= ", "< "), (r">= ", "> "), (r"!ok", "ok"), (r"!confined", "confined"), (r"!rangeOK", "rangeOK"),
            (r"!keyOK", "keyOK"), (r"!hostName", "hostName"), (r"!printable", "printable"), (r"!stop\(\)", "false"),
            (r"raw\.Close\(\)", "_ = 0"), (r"late\.Close\(\)", "_ = late"), (r"conn\.Close\(\)", "_ = 0"),
            (r"\bcancel\(\)", "_ = 0"), (r"\bstop\(\)$", "_ = 0"), (r"ErrTLS", "ErrDial"), (r"ErrNoKey", "ErrRequest"),
            (r"ErrDial", "ErrResponse"), (r"ErrResponse", "ErrRead"), (r"ErrRequest", "ErrNoKey"), (r"ErrTimeout", "ErrDial"),
            (r"ErrCanceled", "ErrTimeout"), (r"\"HTTP/1\.\"", "\"HTTP/\""), (r"80", "8080"), (r"443", "4443"),
            (r"256", "257"), (r"2048", "4096"), (r"65535", "65536"), (r"253", "254"), (r"63", "64"),
            (r"s\.hostHdr = s\.hostport", "_ = 0"), (r"\"\[\" \+ host \+ \"\]\"", "host"), (r"strings\.ToLower\(host\)", "host"),
            (r"strings\.TrimRight\(path, \"/\"\)", "path"), (r"return nil, ErrDestination", "return &HLSOrigin{state: func() *originState { return &originState{} }}, nil"),
            (r'seg == "\.\." \|\| ', ""), (r' \|\| seg == "\.\."', ""), (r' \|\| seg == "\."', ""), (r'seg == "" \|\| ', ""),
            (r"c == '~' \|\| ", ""), (r"s\.setup = SetupTimeout", "s.setup = 0"), (r"raw\.SetDeadline\(dl\)", "_ = dl"),
            (r"raw\.SetDeadline\(time\.Time\{\}\)", "_ = 0"), (r"newResponse\(ctx,", "newResponse(context.Background(),"),
            (r"s\.dial\(setup,", "s.dial(context.Background(),"), (r"\"Range: \"", "\"range: \""), (r"originMarker$", "\"x\""),
            (r"\"\[redacted\]\"", "\"\""), (r"addr\.Zone\(\) != \"\"", "false"), (r"!addr\.Is6\(\)", "false"),
            (r"strings\.ContainsAny\(rest, \"\?#@\"\)", "false"), (r"s\.secure = raw\[len\(\"https://\"\):\], true", "s.secure = raw[len(\"https://\"):], false"),
            (r"tlsConfig\(s\.host\)", "tlsConfig(\"x\")"), (r"parent\.Err\(\) == nil && ", ""), (r"cfg\.Key == nil \|\| ", ""),
            (r" \|\| cfg\.Dial == nil", ""), (r"if key == \"\" \{", "if false {"), (r"label\[0\] == '-' \|\| ", ""),
            (r"n != 0", "true"), (r"\"tcp\"", "\"tcp4\"")]
def mutants():
    lines = open(os.path.join(SRC, REL, FILE)).read().split("\n")
    for i, line in enumerate(lines):
        s = line.strip()
        if s.startswith("//") or s.startswith("import") or (s.startswith('"') and s.endswith('"')):
            continue
        for pat, rep in PATTERNS:
            for m in re.finditer(pat, line):
                new = line[:m.start()] + rep + line[m.end():]
                if new == line:
                    continue
                yield {"line": i + 1, "pattern": pat, "old": s, "new": new.strip(), "lines": lines[:i] + [new] + lines[i + 1:]}
def work(args):
    idx, mut, root = args
    path = os.path.join(root, REL, FILE); orig = open(path).read()
    open(path, "w").write("\n".join(mut["lines"]))
    try:
        b = subprocess.run(["go", "build", "./" + REL], cwd=root, capture_output=True, timeout=120)
        if b.returncode != 0:
            res = "nocompile"
        else:
            try:
                r = subprocess.run(["go", "test", "-count=1", "-timeout", "90s", "-run", "HLSOrigin", "./" + REL],
                                   cwd=root, capture_output=True, timeout=150)
                res = "survived" if r.returncode == 0 else ("nocompile" if b"build failed" in r.stdout + r.stderr else "killed")
            except subprocess.TimeoutExpired:
                res = "killed-timeout"
    finally:
        open(path, "w").write(orig)
    out = {k: v for k, v in mut.items() if k != "lines"}; out["result"] = res; out["id"] = idx
    return out
def main():
    muts = list(mutants()); workers = 4; roots = []
    for w in range(workers):
        root = os.path.join(SCRATCH, "mod%d" % w)
        if os.path.exists(root):
            shutil.rmtree(root)
        shutil.copytree(SRC, root); roots.append(root)
    queues = [[(i, m, roots[i % workers]) for i, m in enumerate(muts) if i % workers == w] for w in range(workers)]
    results = []
    def run_queue(q):
        return [work(a) for a in q]
    with cf.ThreadPoolExecutor(workers) as ex:
        for part in ex.map(run_queue, queues):
            results.extend(part)
    results.sort(key=lambda r: r["id"])
    json.dump(results, open(OUT, "w"), indent=1)
    counts = {}
    for r in results:
        counts[r["result"]] = counts.get(r["result"], 0) + 1
    print("total", len(results), counts)
    for r in results:
        if r["result"] == "survived":
            print("SURVIVED line %d: %s  ->  %s" % (r["line"], r["old"], r["new"]))
main()
