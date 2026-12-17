#!/usr/bin/env python3
"""T6b mutation check: each mutant is applied to its own scratch copy of the whole module
(never the working tree), then `go test ./cmd/holyarrs-tv-proxy-go` runs there with the Python
argv oracle enabled. Usage: mutate.py SCRATCH OUT.json [ORACLE_PYTHON]"""
import concurrent.futures
import json
import os
import shutil
import subprocess
import sys

ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), "../../../packages/holyarrs-tv-proxy-go"))
PYPKG = os.path.abspath(os.path.join(ROOT, "../holyarrs-tv-proxy"))
C = "cmd/holyarrs-tv-proxy-go/"

MUTANTS = [
    # main.go
    ("main.go", 'listen("tcp4",', 'listen("tcp",'),
    ("main.go", "\tsignal.Ignore(syscall.SIGPIPE)\n", ""),
    ("main.go", "signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)", "signal.Notify(signals, syscall.SIGTERM)"),
    ("main.go", "\t\t_ = s.Shutdown(ctx)\n", "\t\t_ = ctx\n"),
    ("main.go", "\t\tcase <-served:\n\t\t\treturn 0", "\t\tcase <-served:\n\t\t\treturn 1"),
    ("main.go", 'cfg.Log(server.Error, "serve failed")\n\t\treturn 1', 'cfg.Log(server.Error, "serve failed")\n\t\treturn 0'),
    ("main.go", 'cfg.Log(server.Error, "listen failed")\n\t\treturn 1', 'cfg.Log(server.Error, "listen failed")\n\t\treturn 0'),
    ("main.go", "_, _ = io.WriteString(stderr, usageText+invalidText)\n\t\treturn 2",
     "_, _ = io.WriteString(stderr, usageText+invalidText)\n\t\treturn 1"),
    ("main.go", "io.WriteString(stdout, helpText)", "io.WriteString(stderr, helpText)"),
    ("main.go", "\tcfg.AllowHosts = o.hosts\n", ""),
    ("main.go", "server.KeyReader(env, openFile)", "server.KeyReader(os.LookupEnv, openFile)"),
    ("main.go", '"listening on "+l.Addr().String()', '"listening on "+net.JoinHostPort(o.listen, strconv.Itoa(o.port))'),
    ("main.go", "shutdownGrace = 10 * time.Second", "shutdownGrace = 0"),
    ("main.go", "os.Exit(run(os.Args[1:],", "os.Exit(run(os.Args,"),
    ("main.go", "\t\t_ = l.Close()\n\t\tcfg.Log(server.Error, \"config refused\")", "\t\tcfg.Log(server.Error, \"config refused\")"),
    ("main.go", "\t\tcancel()\n\t\t_ = s.Close()\n", "\t\tcancel()\n"),
    ("main.go", "\t\t_ = s.Close()\n\t\tcfg.Log(server.Error, \"serve failed\")", "\t\tcfg.Log(server.Error, \"serve failed\")"),
    ("main.go", "serveExitWait = 5 * time.Second", "serveExitWait = 0"),
    ("main.go", "\tcfg.Log = server.WriterLogger(stderr)", "\tcfg.Log = server.WriterLogger(stdout)"),
    # args.go
    ("args.go", "if negativeNumber(a) || strings.Contains(a, \" \") {", "if strings.Contains(a, \" \") {"),
    ("args.go", "if negativeNumber(a) || strings.Contains(a, \" \") {", "if negativeNumber(a) {"),
    ("args.go", "\t\tif a == \"--\" { // every later string is an argument\n\t\t\tbreak", "\t\tif a == \"--\" { // every later string is an argument\n\t\t\tcontinue"),
    ("args.go", "if cur.sep != \"\" || e[0] == '-' {", "if cur.sep != \"\" {"),
    ("args.go", "if e[0] != 'h' {", "if true {"),
    ("args.go", "\t\t\t\tcase e[0] == '=':\n", "\t\t\t\tcase false:\n"),
    ("args.go", "if i+1 >= len(args) || opts[i+1] != nil || args[i+1] == \"--\" {", "if i+1 >= len(args) || args[i+1] == \"--\" {"),
    ("args.go", "if i+1 >= len(args) || opts[i+1] != nil || args[i+1] == \"--\" {", "if i+1 >= len(args) || opts[i+1] != nil {"),
    ("args.go", "\t\t\t\tcfg, err := server.Wire(a.value, key)\n\t\t\t\tif err != nil {", "\t\t\t\tcfg, err := server.Wire(a.value, key)\n\t\t\t\tif err != nil && false {"),
    ("args.go", "return 0, true // \"0\", \"-0\", \"0_0\"", "return 0, false"),
    ("args.go", "if neg || len(digits) > 5 {", "if neg && false || len(digits) > 5 {"),
    ("args.go", "if len(digits) > 4300 {", "if len(digits) > 1<<30 {"),
    ("args.go", " || strings.Contains(s, \"__\") {", " {"),
    ("args.go", "func pySpace(r rune) bool { return unicode.IsSpace(r) }", "func pySpace(r rune) bool { return false }"),
    ("args.go", "return int(r-start) % 10", "return int(r - start)"),
    ("args.go", "if !seenUp || !seenListen || !seenPort || extras {", "if !seenUp || !seenListen || !seenPort || extras && false {"),
    ("args.go", "o.hosts = append(o.hosts, a.value)", "o.hosts = []string{a.value}"),
    ("args.go", "\treturn cut && negativeBody(trimmed)", "\treturn cut && negativeBody(trimmed) && false"),
    ("args.go", "\tif a == \"-\" {\n\t\treturn optional{}, false\n\t}\n", ""),
    ("args.go", "s := strings.Trim(b.String(), \" \\t\\n\\v\\f\\r\")", "s := strings.Trim(b.String(), \" \")"),
    ("args.go", "\t\t\tcase cur.explicit != nil:\n\t\t\t\treturn options{}, outcomeInvalid // \"ignored explicit argument\"",
     "\t\t\tcase cur.explicit != nil:\n\t\t\t\tacts = append(acts, taken{act: actHelp})\n\t\t\t\tbreak consume"),
]


def one(i, scratch, py):
    f, old, new = MUTANTS[i]
    dst = os.path.join(scratch, f"mut{i:02d}")
    shutil.rmtree(dst, ignore_errors=True)
    shutil.copytree(ROOT, dst, ignore=shutil.ignore_patterns("difftest"))
    path = os.path.join(dst, C, f)
    src = open(path).read()
    if src.count(old) != 1:
        shutil.rmtree(dst)
        return {"id": i, "file": f, "result": "not-applied", "count": src.count(old)}
    open(path, "w").write(src.replace(old, new))
    tmp = os.path.join(scratch, f"tmp{i:02d}")  # the test binary's build dir lives here, removed below
    os.makedirs(tmp, exist_ok=True)
    env = dict(os.environ, TMPDIR=tmp)
    if py:
        env.update(HOLYARRS_ORACLE_PYTHON=py, HOLYARRS_PY_PACKAGE=PYPKG)
    r = subprocess.run(["go", "test", "-count=1", "-timeout", "120s", "./" + C], cwd=dst, env=env,
                       capture_output=True, text=True)
    out = r.stdout + r.stderr
    shutil.rmtree(dst)
    shutil.rmtree(tmp, ignore_errors=True)
    if r.returncode == 0:
        res = "survived"
    elif "[build failed]" in out or "setup failed" in out:
        res = "no-compile"
    else:
        res = "killed"
    fails = [l.strip() for l in out.splitlines() if l.startswith("--- FAIL")][:4]
    return {"id": i, "file": f, "old": old, "new": new, "result": res, "fails": fails}


def main():
    scratch, out = sys.argv[1], sys.argv[2]
    py = sys.argv[3] if len(sys.argv) > 3 else ""
    os.makedirs(scratch, exist_ok=True)
    with concurrent.futures.ThreadPoolExecutor(4) as ex:
        results = list(ex.map(lambda i: one(i, scratch, py), range(len(MUTANTS))))
    json.dump(results, open(out, "w"), indent=1)
    tally = {}
    for r in results:
        tally[r["result"]] = tally.get(r["result"], 0) + 1
        print(f'{r["id"]:2d} {r["file"]:8s} {r["result"]:11s} {r.get("fails", "")}')
    print(len(results), "mutants:", tally)


main()
