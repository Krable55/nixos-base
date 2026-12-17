#!/usr/bin/env python3
"""Mutation proof for the cache, upstream and ratelimit guards.

Copies go.mod and the three packages into a scratch module, applies ONE mutation at a time to
the copy (never to the source tree) and requires `go test` to fail. Every mutation must apply
exactly once; a surviving mutant or a mutation that does not apply exits non-zero.

Run from packages/holyarrs-tv-proxy-go:  python3 -I internal/cache/testdata/mutate.py [scratch-dir]
"""
import os, shutil, subprocess, sys, tempfile

ROOT = os.getcwd()
PKGS = ("cache", "upstream", "ratelimit")

# (label, package, file, old, new)
MUTANTS = [
 # --- cache: publication-order and flight guards ---
 ("settle: identity guard removed (replaced call deletes the newer flight)", "cache", "cache.go",
  "\tcurrent := c.flights[f.key] == f\n\tif current {\n\t\tdelete(c.flights, f.key)\n\t}",
  "\tcurrent := true\n\tdelete(c.flights, f.key)"),
 ("error path: identity guard removed", "cache", "cache.go",
  "\t\tif c.flights[f.key] == f {\n\t\t\tdelete(c.flights, f.key)\n\t\t}\n\t\tif verdict == Gone {",
  "\t\tdelete(c.flights, f.key)\n\t\tif verdict == Gone {"),
 ("settle: replaced call may publish (!current guard removed)", "cache", "cache.go",
  "if !current || c.clock.Mono() > f.deadline {", "if c.clock.Mono() > f.deadline {"),
 ("settle: late call may publish (deadline guard removed)", "cache", "cache.go",
  "if !current || c.clock.Mono() > f.deadline {", "if !current {"),
 ("settle: deadline is >= (call at the deadline rejected)", "cache", "cache.go",
  "c.clock.Mono() > f.deadline {", "c.clock.Mono() >= f.deadline {"),
 ("get: replacement only strictly after the deadline", "cache", "cache.go",
  "if f == nil || now >= f.deadline {", "if f == nil || now > f.deadline {"),
 ("get: expired calls are never replaced", "cache", "cache.go",
  "if f == nil || now >= f.deadline {", "if f == nil {"),
 ("settle: auth failure does not evict", "cache", "cache.go",
  "\t\tif verdict == Revoke {\n\t\t\tc.evict(f.key)\n\t\t}\n\t\treturn c.stale(f.key, f.policy)",
  "\t\treturn c.stale(f.key, f.policy)"),
 ("settle: stale answer taken BEFORE the auth eviction", "cache", "cache.go",
  "\t\tif verdict == Revoke {\n\t\t\tc.evict(f.key)\n\t\t}\n\t\treturn c.stale(f.key, f.policy)",
  "\t\te, ok := c.stale(f.key, f.policy)\n\t\tif verdict == Revoke {\n\t\t\tc.evict(f.key)\n\t\t}\n\t\treturn e, ok"),
 ("error path: Gone does not evict", "cache", "cache.go",
  "\t\tif verdict == Gone {\n\t\t\tc.evict(f.key)\n\t\t}\n", ""),
 ("fly: waiters released before the value is published", "cache", "cache.go",
  "\tval, err := safeLoad(it.Load, f.ctx)\n",
  "\tval, err := safeLoad(it.Load, f.ctx)\n\tf.finished = true\n\tclose(f.done)\n\tdefer func() { recover() }()\n"),
 ("fresh tier is <= (age == Fresh still fresh)", "cache", "cache.go",
  "if now-e.at < pol.Fresh {", "if now-e.at <= pol.Fresh {"),
 ("stale tier is >= (age == Stale refused)", "cache", "cache.go",
  "if c.clock.Mono()-e.at > pol.Stale {", "if c.clock.Mono()-e.at >= pol.Stale {"),
 ("LRU: a fresh hit does not refresh recency", "cache", "cache.go",
  "\t\t\t\tc.lru.MoveToFront(el)\n\t\t\t\trows[it.Key]", "\t\t\t\trows[it.Key]"),
 ("LRU: stale serve does not refresh recency", "cache", "cache.go",
  "\tc.lru.MoveToFront(el)\n\treturn Entry[V]{Fetched: e.wall, Value: e.val, Stale: true}, true",
  "\treturn Entry[V]{Fetched: e.wall, Value: e.val, Stale: true}, true"),
 ("bound: entries never evicted", "cache", "cache.go",
  "for c.lru.Len() > c.cfg.Entries {", "for false {"),
 ("cancellation: last waiter does not wait for lingering ones", "cache", "cache.go",
  "if f.active <= 0 && f.lingering == 0 {", "if f.active <= 0 {"),
 ("cancellation: abandoned call is never cancelled", "cache", "cache.go",
  "\t\tif c.flights[f.key] == f {\n\t\t\tdelete(c.flights, f.key)\n\t\t}\n\t\tf.cancel()\n\t}\n}",
  "\t}\n}"),
 ("deadline: the call's context is not cancelled at its deadline", "cache", "cache.go",
  "\tdefer c.clock.AfterFunc(f.policy.Timeout, f.cancel)()\n", ""),
 ("panic containment removed", "cache", "cache.go",
  "\t\tif recover() != nil {\n\t\t\tvar zero V", "\t\tif false {\n\t\t\tvar zero V"),
 ("timeout hook panic not contained", "cache", "cache.go",
  "\tdefer func() { _ = recover() }() // a log hook must not break an answer\n", ""),
 ("a finished call no longer wins over a simultaneous cancellation", "cache", "cache.go",
  "\tif isDone(f.done) {\n\t\treturn waitDone\n\t}\n\treturn state", "\treturn state"),
 ("await: no clock recheck after registering the timer (waiter stranded)", "cache", "cache.go",
  "\tif c.clock.Mono() >= limit {\n\t\tif isDone(f.done) {\n\t\t\treturn waitDone\n\t\t}\n\t\treturn waitTimedOut\n\t}\n", ""),
 ("await: the clock recheck ignores a call that has finished", "cache", "cache.go",
  "\tif c.clock.Mono() >= limit {\n\t\tif isDone(f.done) {\n\t\t\treturn waitDone\n\t\t}\n\t\treturn waitTimedOut",
  "\tif c.clock.Mono() >= limit {\n\t\treturn waitTimedOut"),
 ("early error return abandons the other calls", "cache", "cache.go",
  "c.leaveAll(waiting[i+1:], false) // the other calls go on and publish, as in Python",
  "c.leaveAll(waiting[i+1:], true)"),
 # --- ratelimit ---
 ("bucket: tokens may exceed capacity", "ratelimit", "bucket.go",
  "b.tokens = math.Min(b.capacity, b.tokens+elapsed.Seconds()*b.rate)", "b.tokens = b.tokens + elapsed.Seconds()*b.rate"),
 ("bucket: stamp does not follow a clock that went back", "ratelimit", "bucket.go",
  "\tb.stamp = now\n\tif b.tokens < 1 {", "\tif now > b.stamp {\n\t\tb.stamp = now\n\t}\n\tif b.tokens < 1 {"),
 ("bucket: a partial token is granted", "ratelimit", "bucket.go", "if b.tokens < 1 {", "if b.tokens <= 0 {"),
 ("slots: over-release mints capacity", "ratelimit", "limits.go", "\tif s.free < s.size {\n\t\ts.free++\n\t}", "\ts.free++"),
 ("refusals: never cleared", "ratelimit", "limits.go", "\tif len(r.counts) >= r.kept {\n\t\tclear(r.counts)\n\t}\n", ""),
 # --- upstream ---
 ("upstream: redirects followed", "upstream", "upstream.go",
  "CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },", ""),
 ("upstream: cap is >= (a body at the cap rejected)", "upstream", "upstream.go",
  "int64(len(body)) > limit ||", "int64(len(body)) >= limit ||"),
 ("upstream: cap not enforced", "upstream", "upstream.go",
  "int64(len(body)) > limit ||", "false ||"),
 ("upstream: dot segments allowed", "upstream", "upstream.go",
  "if seg == \".\" || seg == \"..\" {", "if false {"),
 ("upstream: path may start with //", "upstream", "upstream.go",
  "|| strings.HasPrefix(path, \"//\")", ""),
 ("upstream: key shape unchecked", "upstream", "upstream.go",
  "if !keyPattern.MatchString(secret) {", "if secret == \"\" {"),
 ("upstream: 403 is not an auth failure", "upstream", "upstream.go", "case 401, 403:", "case 401:"),
 ("upstream: error body read on failure status", "upstream", "upstream.go",
  "\t\treturn nil, &Error{Kind: statusKind(res.StatusCode), Status: res.StatusCode}",
  "\t\t_, _ = io.ReadAll(res.Body)\n\t\treturn nil, &Error{Kind: statusKind(res.StatusCode), Status: res.StatusCode}"),
 ("upstream: transport panic not contained", "upstream", "upstream.go",
  "\t\tif recover() != nil { // a transport", "\t\tif false { // a transport"),
 ("upstream: caller cancellation reported as timeout", "upstream", "upstream.go",
  "\t\treturn &Error{Kind: KindUnavailable, cause: context.Canceled}", "\t\treturn fail(KindTimeout)"),
 ("upstream: unusable-key call still reaches the transport", "upstream", "upstream.go",
  "\tif !keyPattern.MatchString(secret) {\n\t\treturn nil, fail(KindUnavailable)\n\t}\n", ""),
]

import re
WEAK = ("timed out waiting for", "test timed out", "did not stop after Close", "goroutines leaked", "did not return",
        "deadlocked")

def describe(out):
    """(compiled, killer, message, weak): the first failing test and its assertion text."""
    lines = out.splitlines()
    if any("[build failed]" in l or l.startswith("# ") and "[" in l for l in lines) or \
       any(re.match(r"^\S+\.go:\d+:\d+: ", l) for l in lines[:6]):
        return False, "", next((l for l in lines if ".go:" in l), "build failure"), True
    killer, msg = "", ""
    for i, l in enumerate(lines):
        m = re.match(r"^--- FAIL: (\S+)", l)
        if m:
            killer = m.group(1)
            # without -v the assertion text is the indented file:line lines right after the verdict
            j = i + 1
            texts = []
            while j < len(lines) and lines[j].startswith("    "):
                texts.append(lines[j].strip()); j += 1
            msg = " | ".join(texts)[:160]
            break
    if not killer:
        for i, l in enumerate(lines):
            if l.startswith("panic:"):
                msg = l[:120]
                killer = next((m.group(1) for ll in lines[i:] for m in [re.search(r"\.(Test\w+)", ll)] if m), "(panic)")
                break
    if not msg:  # a panic that escaped the guard under test: the crash is the failure
        msg = next((l[:120] for l in lines if l.startswith("panic:")), "")
        if msg and "test timed out" in msg:
            msg = msg  # a hang is not an assertion
    weak = (not msg) or any(w in msg for w in WEAK)
    return True, killer, msg, weak

def run(cmd, cwd):
    return subprocess.run(cmd, cwd=cwd, capture_output=True, text=True, timeout=300)

def main():
    scratch = tempfile.mkdtemp(prefix="mutate-", dir=sys.argv[1] if len(sys.argv) > 1 else None)
    survivors, misapplied, killed, unintended, matrix = [], [], 0, [], []
    try:
        only = os.environ.get("MUTATE_ONLY")
        for label, pkg, name, old, new in MUTANTS:
            if only and only not in label:
                continue
            work = os.path.join(scratch, "m")
            shutil.rmtree(work, ignore_errors=True)
            os.makedirs(os.path.join(work, "internal"))
            shutil.copy(os.path.join(ROOT, "go.mod"), work)
            if os.path.exists(os.path.join(ROOT, "go.sum")):
                shutil.copy(os.path.join(ROOT, "go.sum"), work)
            for p in PKGS:
                shutil.copytree(os.path.join(ROOT, "internal", p), os.path.join(work, "internal", p),
                                ignore=shutil.ignore_patterns("testdata") if False else None)
            path = os.path.join(work, "internal", pkg, name)
            src = open(path).read()
            if src.count(old) != 1:
                misapplied.append((label, src.count(old))); print("MISAPPLIED (%d matches): %s" % (src.count(old), label)); continue
            open(path, "w").write(src.replace(old, new))
            r = run(["go", "test", "-count=1", "-timeout", "90s", "./internal/" + pkg], work)
            if r.returncode == 0:
                survivors.append(label); print("SURVIVED:  " + label); matrix.append((label, pkg, "yes", "SURVIVED", "", "-"))
            else:
                compiled, killer, msg, weak = describe(r.stdout + r.stderr)
                if compiled and not weak:
                    killed += 1
                else:
                    unintended.append(label)
                line = "%s | %s | compiled=%s | %s | %s" % (label, pkg, "yes" if compiled else "NO", killer, msg)
                matrix.append((label, pkg, "yes" if compiled else "NO", killer, msg, "assertion" if (compiled and not weak) else "WEAK/BUILD"))
                print(("killed:    " if compiled and not weak else "UNINTENDED:") + line)
    finally:
        shutil.rmtree(scratch, ignore_errors=True)
    print("\n%d mutants: %d killed by an intended assertion, %d survived, %d weak-or-build kills, %d misapplied"
          % (len(MUTANTS), killed, len(survivors), len(unintended), len(misapplied)))
    out = os.environ.get("MUTATE_MATRIX")
    if out:
        with open(out, "w") as fh:
            fh.write("# label | package | compiled | killing test | assertion text | kill quality\n")
            for row in matrix:
                fh.write(" | ".join(row) + "\n")
            fh.write("\n%d mutants: %d killed by an intended assertion, %d survived, %d weak-or-build kills, %d misapplied\n"
                     % (len(MUTANTS), killed, len(survivors), len(unintended), len(misapplied)))
    sys.exit(1 if survivors or misapplied or unintended else 0)

main()
