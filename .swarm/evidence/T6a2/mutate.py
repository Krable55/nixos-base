#!/usr/bin/env python3
"""T6a2 mutation check: each mutant is applied to a scratch copy of the whole module (never the
working tree), then `go test ./internal/server` runs there. Usage: mutate.py SCRATCH OUT.json"""
import concurrent.futures
import json
import os
import shutil
import subprocess
import sys

ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), "../../../packages/holyarrs-tv-proxy-go"))
S = "internal/server/"

MUTANTS = [
    ("handler.go", "if r.Method != http.MethodGet {", "if r.Method != http.MethodGet && r.Method != http.MethodHead {"),
    ("handler.go", 'hostOK := strings.HasPrefix(raw, "/") && s.hostAllowed(r.Host)', "hostOK := s.hostAllowed(r.Host)"),
    ("handler.go", 'nullOrigin := len(origins) == 1 && origins[0] == "null"', 'nullOrigin := len(origins) >= 1 && origins[0] == "null"'),
    ("handler.go", "p.cors = hostOK && nullOrigin && res.CORSPath", "p.cors = nullOrigin && res.CORSPath"),
    ("handler.go", "if !hostOK || !(len(origins) == 0 || nullOrigin) {", "if !hostOK {"),
    ("handler.go", 'if res.Status == 404 && strings.Contains(raw, "?") {', "if res.Status == 404 && false {"),
    ("handler.go", "te := len(r.TransferEncoding) > 0", "te := false"),
    ("handler.go", 'body := !(cl == nil || len(cl) == 1 && cl[0] == "0")', "body := !(cl == nil || len(cl) == 1)"),
    ("handler.go", 'w.Header()["Connection"] = []string{"close"}', "_ = w"),
    ("handler.go", "if res.PreviewShape {", "if false {"),
    ("handler.go", "p.noStore = p.noStore || a.NoStore", "p.noStore = p.noStore"),
    ("handler.go", 'Ready: s.cfg.Key() != ""', "Ready: true"),
    ("handler.go", "if p.answered {\n\t\tabort()\n\t}", ""),
    ("handler.go", "if v == http.ErrAbortHandler {\n\t\tpanic(v)\n\t}", ""),
    ("handler.go", "if kind == upstream.KindNotFound {", "if false {"),
    ("handler.go", "s.up.Image(r.Context(), path)", "s.up.Image(s.base, path)"),
    ("handler.go", "s.relay.MP4(r.Context(),", "s.relay.MP4(s.base,"),
    ("handler.go", "s.handlers.add()\n\tdefer s.handlers.done()", ""),
    ("handler.go", "p.noStore = res.NoStore", "p.noStore = false"),
    ("handler.go", "if res.Status == 400 || te || body {", "if te || body {"),
    ("reply.go", 'h["Date"] = nil', ""),
    ("reply.go", "if p.r.Method != http.MethodHead {", "if true {"),
    ("reply.go", "if p.answered {\n\t\treturn\n\t}", ""),
    ("reply.go", "_ = p.rc.SetWriteDeadline(p.now().Add(p.write))", ""),
    ("reply.go", 'h["X-Content-Type-Options"] = []string{"nosniff"}', ""),
    ("reply.go", 'h["Vary"] = []string{"Origin"}', ""),
    ("media.go", 'h["Transfer-Encoding"] = []string{"identity"}', ""),
    ("media.go", "defer m.Close()", ""),
    ("media.go", 's.log(Info, label+" stream ended: "+reason)\n\t\tabort()', 's.log(Info, label+" stream ended: "+reason)'),
    ("media.go", 's.log(Info, label+": client left")\n\t\tabort()', 's.log(Info, label+": client left")'),
    ("media.go", "err = m.rc.Flush()", ""),
    ("media.go", "if !errors.Is(err, relay.ErrPlaylist) {", "if true {"),
    ("media.go", "_ = p.rc.SetWriteDeadline(time.Now().Add(s.tm.MediaWrite))", ""),
    ("media.go", 'h["Date"] = nil', ""),
    ("preview.go", "ctx := s.base", "ctx := context.Background()"),
    ("preview.go", "timeout = min(timeout, s.tm.ResolveV2)", ""),
    ("preview.go", "if status == 0 && s.base.Err() == nil {", "if false {"),
    ("preview.go", 'label = "upstream hls master: "', 'label = "upstream hls playlist: "'),
    ("preview.go", "Cap: PreviewBodyCap, Timeout: timeout", "Timeout: timeout"),
    ("preview.go", "SingleType: true, Timeout: s.tm.Manifest", "Timeout: s.tm.Manifest"),
    ("server.go", "ReadHeaderTimeout:            tm.ReadHeader,", ""),
    ("server.go", "IdleTimeout:                  tm.Idle,", ""),
    ("server.go", "DisableGeneralOptionsHandler: true,", ""),
    ("server.go", "MaxHeaderBytes:               MaxHeaderBytes,", ""),
    ("server.go", 'ErrorLog:                     log.New(sanitiser{cfg.Log}, "", 0),', ""),
    ("server.go", "newLimitListener(l, s.maxConns)", "l"),
    ("server.go", '"localhost:" + port: true', '"localhost:1": true'),
    ("server.go", "allowed[h] = true", "allowed[h] = false"),
    ("server.go", "\t\ts.stop()\n", "\n"),
    ("server.go", "\t\ts.tokens.Close()\n", "\n"),
    ("server.go", "\t\t\t_ = s.hs.Close()\n", "\n"),
    ("server.go", "s.handlers.wait(s.tm.Drain)", ""),
    ("server.go", "s.downErr = ctx.Err()", ""),
    ("server.go", "cfg.Media == nil || ", ""),
    ("server.go", "protocols.SetHTTP1(true)", "protocols.SetHTTP1(true)\n\tprotocols.SetUnencryptedHTTP2(true)"),
    ("wire.go", 'const pythonSpace = " \\t\\n\\v\\f\\r\\x1c\\x1d\\x1e\\x1f"', 'const pythonSpace = " \\t\\n\\v\\f\\r"'),
    ("wire.go", "io.LimitReader(f, 256)", "io.LimitReader(f, 257)"),
    ("wire.go", "if c >= 0x80 {", "if c > 0x80 {"),
    ("wire.go", 'name = dir + "api-key"', 'name = dir + "/api-key"'),
    ("wire.go", "PreferGo: true", "PreferGo: false"),
    ("wire.go", "DisableKeepAlives:   true,", "DisableKeepAlives:   false,"),
    ("wire.go", "defer f.Close()", ""),
    ("wire.go", "Segments: origin.Open,", "Segments: nil,"),
    ("limit.go", "c.once.Do(c.release)", "c.release()"),
    ("limit.go", "<-l.sem\n\t\treturn nil, err", "return nil, err"),
    ("limit.go", "l.closeOnce.Do(func() { close(l.done) })", ""),
    ("logs.go", 'if bytes.HasPrefix(p, []byte("http: Accept error")) {', "if false {"),
    ("logs.go", "ResolveV2:  orDefault(t.ResolveV2, 3500*time.Millisecond),", "ResolveV2:  orDefault(t.ResolveV2, 3000*time.Millisecond),"),
    ("logs.go", "if d < 0 {", "if d < -1 {"),
]


def run(i, scratch):
    f, old, new = MUTANTS[i]
    d = os.path.join(scratch, "mut%d" % i)
    shutil.rmtree(d, ignore_errors=True)
    shutil.copytree(ROOT, d, ignore=shutil.ignore_patterns("testdata/fuzz"))
    p = os.path.join(d, S, f)
    src = open(p).read()
    if src.count(old) != 1:
        shutil.rmtree(d, ignore_errors=True)
        return {"id": i, "file": f, "old": old, "result": "not-applied", "count": src.count(old)}
    open(p, "w").write(src.replace(old, new))
    r = subprocess.run(["go", "test", "-count=1", "-timeout", "150s", "./internal/server"], cwd=d,
                       capture_output=True, text=True)
    out = r.stdout + r.stderr
    if r.returncode == 0:
        res = "survived"
    elif "[build failed]" in out or "setup failed" in out:
        res = "no-compile"
    else:
        res = "killed"
    fails = [l.strip() for l in out.splitlines() if l.startswith("--- FAIL")][:5]
    shutil.rmtree(d, ignore_errors=True)
    return {"id": i, "file": f, "old": old, "new": new, "result": res, "fails": fails}


def main():
    scratch, out = sys.argv[1], sys.argv[2]
    os.makedirs(scratch, exist_ok=True)
    with concurrent.futures.ThreadPoolExecutor(max_workers=2) as ex:
        results = list(ex.map(lambda i: run(i, scratch), range(len(MUTANTS))))
    json.dump(results, open(out, "w"), indent=1)
    counts = {}
    for r in results:
        counts[r["result"]] = counts.get(r["result"], 0) + 1
        if r["result"] != "killed":
            print(r["result"], r["id"], r["file"], repr(r["old"])[:90])
    print(len(results), "mutants", counts)


if __name__ == "__main__":
    main()
