"""Scratch-copy mutation testing for internal/media/stream.
Usage: python3 -I -B mutate.py MODULE_DIR SCRATCH_ROOT [WORKERS] [OUT.json]
Every mutant is applied to a COPY of the module; the real tree is never touched. Mutants come from
(1) mechanical operators applied to every eligible spot of every production file and (2) hand-written
mutants for the regular expressions, limits and strings the mechanical pass cannot reach."""
import concurrent.futures as futures
import json
import os
import re
import shutil
import subprocess
import sys

MOD, SCRATCH = sys.argv[1], sys.argv[2]
WORKERS = int(sys.argv[3]) if len(sys.argv) > 3 else 4
OUT = sys.argv[4] if len(sys.argv) > 4 else os.path.join(os.path.dirname(os.path.abspath(__file__)), "mutation-results.json")
PKG = "internal/media/stream"
PROD = sorted(f for f in os.listdir(os.path.join(MOD, PKG)) if f.endswith(".go") and not f.endswith("_test.go"))

OPS = [  # (name, regex, replacement)
    ("eq->ne", r"(?<![=!<>:])==(?!=)", "!="), ("ne->eq", r"!=", "=="),
    ("lt->le", r"(?<![<-])<(?![<=-])", "<="), ("le->lt", r"<=", "<"),
    ("gt->ge", r"(?<![>-])>(?![>=])", ">="), ("ge->gt", r">=", ">"),
    ("and->or", r"&&", "||"), ("or->and", r"\|\|", "&&"),
    ("true->false", r"\btrue\b", "false"), ("false->true", r"\bfalse\b", "true"),
    ("plus->minus", r"(?<=[\w\)\]])\s\+\s(?=[\w\(])", " - "), ("minus->plus", r"(?<=[\w\)\]])\s-\s(?=[\w\(])", " + "),
    ("not-removed", r"!(?=[\w\(])", ""),
    ("int+1", r"(?<![\w.\"'])(\d+)(?![\w.\"'])", lambda m: str(int(m.group(1)) + 1)),
    ("int-1", r"(?<![\w.\"'])([1-9]\d*)(?![\w.\"'])", lambda m: str(int(m.group(1)) - 1)),
]


def strip(line):
    """The code part of a line (comment cut off), or None for lines the mechanical pass skips."""
    code = line.split("//")[0] if '"' not in line.split("//")[0][-1:] else line
    if "`" in line or code.strip() == "" or code.lstrip().startswith(("package ", "import", "func (*Stream)", "\"")):
        return None
    return code


def mechanical():
    out = []
    for fname in PROD:
        path = os.path.join(MOD, PKG, fname)
        lines = open(path).read().split("\n")
        for no, line in enumerate(lines):
            code = strip(line)
            if code is None:
                continue
            # leave string literals alone: blank them for matching, keep positions
            masked = re.sub(r'"(?:[^"\\]|\\.)*"', lambda m: "x" * len(m.group(0)), code)
            for name, pattern, repl in OPS:
                for k, m in enumerate(re.finditer(pattern, masked)):
                    new_piece = repl(m) if callable(repl) else repl
                    new = line[:m.start()] + new_piece + line[m.end():]
                    out.append({"id": "%s:%d:%s:%d" % (fname, no + 1, name, k), "file": fname, "line": no + 1, "old": line, "new": new, "kind": name})
            stmt = line.strip()
            if re.match(r"^(?:[\w\.\[\]]+(?:, [\w\.\[\]]+)* :?= |return |continue$|break$|[\w\.]+\+\+$|out = append)", stmt) and not stmt.endswith("{"):
                out.append({"id": "%s:%d:delete" % (fname, no + 1), "file": fname, "line": no + 1, "old": line, "new": "", "kind": "delete"})
            if stmt.startswith("return ") and "," in stmt and stmt.endswith("nil"):
                pass
    return out


HAND = [  # (id, file, old, new) -- each `old` must occur exactly once
    # check.go: strings and byte sets the mechanical pass masks
    ("H-untyped", "check.go", 'untyped = "application/octet-stream"', 'untyped = "application/octet"'),
    ("H-segtype-ts", "check.go", '"video/mp2t": true, "video/mp4"', '"video/mp4"'),
    ("H-segtype-iso", "check.go", '"video/iso.segment": true,', ''),
    ("H-segtype-amp4", "check.go", '"audio/mp4": true, "audio/aac": true}', '"audio/aac": true}'),
    ("H-segtype-aac", "check.go", '"audio/mp4": true, "audio/aac": true}', '"audio/mp4": true}'),
    ("H-video-prefix", "check.go", 'strings.HasPrefix(ctype, "video/")', 'strings.HasPrefix(ctype, "video")'),
    ("H-identity", "check.go", '!= "identity"', '!= "identity "'),
    ("H-chunked", "check.go", '== "chunked"', '== "chunk"'),
    ("H-ct-name", "check.go", 'values(r.Header, "Content-Type")', 'values(r.Header, "Content-type ")'),
    ("H-ce-name", "check.go", 'values(r.Header, "Content-Encoding")', 'values(r.Header, "Content-Encodin")'),
    ("H-te-name", "check.go", 'values(r.Header, "Transfer-Encoding")', 'values(r.Header, "Transfer-Encodin")'),
    ("H-cl-name", "check.go", 'values(r.Header, "Content-Length")', 'values(r.Header, "Content-Lengt")'),
    ("H-passed-cr", "check.go", '[]string{"Content-Range", "Accept-Ranges"}', '[]string{"Content-Rang", "Accept-Ranges"}'),
    ("H-passed-ar", "check.go", '[]string{"Content-Range", "Accept-Ranges"}', '[]string{"Content-Range", "Accept-Range"}'),
    ("H-text-plain", "check.go", 'return "text/plain"', 'return v'),
    ("H-semicolon", "check.go", 'strings.Cut(v, ";")', 'strings.Cut(v, ",")'),
    ("H-slash", "check.go", 'strings.Count(v, "/") != 1', 'strings.Count(v, "-") != 1'),
    ("H-slash-present", "check.go", 'strings.Count(v, "/") != 1', 'strings.Count(v, "/") > 1'),
    ("H-space-85", "check.go", "c == 0x85 || c == 0xa0", "c == 0xa0"),
    ("H-space-a0", "check.go", "c == 0x85 || c == 0xa0", "c == 0x85"),
    ("H-space-1c", "check.go", "c >= 0x1c && c <= ' '", "c == ' '"),
    ("H-space-tab", "check.go", "c >= '\\t' && c <= '\\r'", "c == '\\t'"),
    ("H-strip-left", "check.go", "for len(v) > 0 && space(v[0]) {\n\t\tv = v[1:]\n\t}", ""),
    ("H-strip-right", "check.go", "for len(v) > 0 && space(v[len(v)-1]) {\n\t\tv = v[:len(v)-1]\n\t}", ""),
    ("H-lower", "check.go", "b[i] = c + 'a' - 'A'", "b[i] = c"),
    ("H-lower-range", "check.go", "if c >= 'A' && c <= 'Z' {", "if c >= 'A' && c <= 'Y' {"),
    ("H-digit-range", "check.go", "if v[i] < '0' || v[i] > '9' {", "if v[i] < '0' || v[i] > '8' {"),
    ("H-passable-lo", "check.go", "if v[i] < ' ' || v[i] > '~' {", "if v[i] < '!' || v[i] > '~' {"),
    ("H-passable-hi", "check.go", "if v[i] < ' ' || v[i] > '~' {", "if v[i] < ' ' || v[i] > 0x7f {"),
    ("H-crosscheck-chunked", "check.go", "if r.Chunked != chunked || r.ContentLength != length {", "if r.ContentLength != length {"),
    ("H-crosscheck-length", "check.go", "if r.Chunked != chunked || r.ContentLength != length {", "if r.Chunked != chunked {"),
    ("H-values-fold", "check.go", "if equalFold(k, name) {", "if k == name {"),
    ("H-cap-swap", "check.go", "if k == MP4 {\n\t\treturn ResponseCap", "if k != MP4 {\n\t\treturn ResponseCap"),
    ("H-upstream-status", "check.go", "upstream: r.Status}", "upstream: 0}"),
    # sniff.go
    ("H-sent-v-iso", "sniff.go", '"video/iso.segment": "video/mp4"},', '"video/iso.segment": "video/mp2t"},'),
    ("H-sent-a-ts", "sniff.go", 'Audio: {"video/mp2t": "audio/mp2t"', 'Audio: {"video/mp2t": "video/mp2t"'),
    ("H-sent-a-vmp4", "sniff.go", '"video/mp4": "audio/mp4", "audio/mp4"', '"video/mp4": "video/mp4", "audio/mp4"'),
    ("H-sent-a-amp4", "sniff.go", '"audio/mp4": "audio/mp4",\n', '\n'),
    ("H-sent-a-iso", "sniff.go", '"video/iso.segment": "audio/mp4", "audio/aac"', '"audio/aac"'),
    ("H-sent-a-aac", "sniff.go", '"audio/aac": "audio/aac"}', '"audio/aac": "audio/mp4"}'),
    ("H-sent-v-ts", "sniff.go", 'Video: {"video/mp2t": "video/mp2t", ', 'Video: {'),
    ("H-sent-v-mp4", "sniff.go", '"video/mp4": "video/mp4", "video/iso', '"video/iso'),
    ("H-later-part", "sniff.go", 'strings.HasPrefix(h.contentRange, "bytes 0-")', 'strings.HasPrefix(h.contentRange, "bytes 0")'),
    ("H-later-206", "sniff.go", "if h.status == 206 &&", "if h.status == 200 &&"),
    ("H-sync", "sniff.go", "first[0] == 'G'", "first[0] == 'g'"),
    ("H-ftyp", "sniff.go", 'box == "ftyp" ||', ''),
    ("H-styp", "sniff.go", 'box == "styp" ||', ''),
    ("H-moof", "sniff.go", '|| box == "moof"', ''),
    ("H-box-at", "sniff.go", "string(first[4:8])", "string(first[3:7])"),
    ("H-id3", "sniff.go", 'string(first[:3]) == "ID3"', 'string(first[:3]) == "ID4"'),
    ("H-adts-mask", "sniff.go", "first[1]&0xf6 == 0xf0", "first[1]&0xf0 == 0xf0"),
    ("H-adts-ff", "sniff.go", "first[0] == 0xff &&", "first[0] == 0xfe &&"),
    ("H-adts-f0", "sniff.go", "first[1]&0xf6 == 0xf0", "first[1]&0xf6 == 0xf6"),
    ("H-audio-prefix", "sniff.go", 'prefix = "audio/"', 'prefix = "video/"'),
    ("H-aac-audio-only", "sniff.go", "if kind == Audio && (len(first)", "if (len(first)"),
    # plan.go
    ("H-plan-ct", "plan.go", '{{"Content-Type", p.ContentType}}', '{{"Content-type", p.ContentType}}'),
    ("H-plan-cl", "plan.go", '[2]string{"Content-Length", strconv', '[2]string{"Content-length", strconv'),
    ("H-plan-cr", "plan.go", '[2]string{"Content-Range", p.ContentRange}', '[2]string{"Content-Range", p.AcceptRanges}'),
    ("H-plan-ar", "plan.go", '[2]string{"Accept-Ranges", p.AcceptRanges}', '[2]string{"Accept-Ranges", p.ContentRange}'),
    ("H-plan-cache", "plan.go", '"no-store"', '"no-cache"'),
    ("H-plan-nosniff", "plan.go", '"nosniff"', '"sniff"'),
    ("H-plan-order", "plan.go", 'return append(out, [2]string{"Cache-Control", "no-store"}, [2]string{"X-Content-Type-Options", "nosniff"})', 'return append(out, [2]string{"X-Content-Type-Options", "nosniff"}, [2]string{"Cache-Control", "no-store"})'),
    ("H-plan-mode", "plan.go", "if p.Mode == Known {", "if p.Length > 0 {"),
    # stream.go
    ("H-chunk", "stream.go", "Chunk = 64 << 10", "Chunk = 64<<10 - 1"),
    ("H-chunk2", "stream.go", "Chunk = 64 << 10", "Chunk = 64<<10 + 1"),
    ("H-idle", "stream.go", "Idle = 20 * time.Second", "Idle = 21 * time.Second"),
    ("H-mp4-type", "stream.go", 'newPlan(h, "video/mp4")', 'newPlan(h, h.ctype)'),
    ("H-soft", "stream.go", "soft: h.length >= 0,", "soft: true,"),
    ("H-soft2", "stream.go", "soft: h.length >= 0,", "soft: false,"),
    ("H-setup-default", "stream.go", "cfg.Setup = cfg.Idle", "cfg.Setup = Idle"),
    ("H-idle-default", "stream.go", "if cfg.Idle == 0 {\n\t\tcfg.Idle = Idle\n\t}", ""),
    ("H-total-start", "stream.go", "s.end = cfg.Now().Add(cfg.Total)", "s.end = cfg.Now().Add(cfg.Total + 1)"),
    ("H-watch-ctx", "stream.go", "case <-s.ctx.Done():\n\tcase <-revoked:", "case <-revoked:"),
    ("H-watch-revoked", "stream.go", "case <-s.ctx.Done():\n\tcase <-revoked:", "case <-s.ctx.Done():"),
    ("H-watch-close", "stream.go", "\ts.body.Close()\n}\n\n// Plan", "}\n\n// Plan"),
    ("H-close-wait", "stream.go", "close(s.stop)\n\t<-s.watched", "close(s.stop)"),
    ("H-close-body", "stream.go", "<-s.watched\n\ts.body.Close()", "<-s.watched"),
    ("H-prepare-close", "stream.go", "if err := s.answer(kind, h); err != nil {\n\t\ts.Close()", "if err := s.answer(kind, h); err != nil {"),
    ("H-fail-close", "stream.go", "\t\t\tresp.Body.Close()\n", ""),
    ("H-ctx-precheck", "stream.go", "if ctx.Err() != nil {\n\t\treturn fail(ErrCanceled)\n\t}", ""),
    ("H-revoked-gone", "stream.go", "case errors.Is(err, ErrRevoked):\n\t\treturn ErrGone", "case false:\n\t\treturn ErrGone"),
    ("H-first-ctx", "stream.go", "case s.ctx.Err() != nil:\n\t\treturn ErrCanceled\n\tcase !s.cfg.Live(s.entry):\n\t\treturn ErrGone", "case !s.cfg.Live(s.entry):\n\t\treturn ErrGone"),
    ("H-first-live", "stream.go", "\tcase !s.cfg.Live(s.entry):\n\t\treturn ErrGone\n\t}", "\t}"),
    ("H-copy-ctx", "stream.go", "case s.ctx.Err() != nil:\n\t\t\treturn res, afterHead(ErrCanceled)", "case false:\n\t\t\treturn res, afterHead(ErrCanceled)"),
    ("H-copy-spent", "stream.go", "case n == 0 && !s.eof && granted == 0:", "case n == 0 && granted == 0:"),
    ("H-copy-spent2", "stream.go", "case n == 0 && !s.eof && granted == 0:", "case n == 0 && !s.eof:"),
    ("H-copy-live-after", "stream.go", "case !s.cfg.Live(s.entry):\n\t\t\treturn res, afterHead(ErrRevoked)\n\t\t}", "}"),
    ("H-copy-total", "stream.go", "if !s.end.IsZero() && !s.cfg.Now().Before(s.end) {", "if false {"),
    ("H-capped", "stream.go", "res.Capped = s.plan.Mode == CloseDelimited", "res.Capped = false"),
    ("H-refund", "stream.go", "s.allow.Refund(granted - int64(n))", "s.allow.Refund(granted)"),
    ("H-refund2", "stream.go", "s.allow.Refund(granted - int64(n))", ""),
    ("H-started", "stream.go", "if m > 0 {\n\t\t\ts.started = true\n\t\t}", "s.started = true"),
    ("H-started2", "stream.go", "if m > 0 {\n\t\t\ts.started = true\n\t\t}", ""),
    ("H-deadline", "stream.go", "if err := s.body.SetReadDeadline(at); err != nil {\n\t\t\treturn n, s.cause(err)\n\t\t}", ""),
    ("H-eof-soft", "stream.go", "case err == io.EOF, err == io.ErrUnexpectedEOF && s.soft:", "case err == io.EOF:"),
    ("H-eof-any", "stream.go", "case err == io.EOF, err == io.ErrUnexpectedEOF && s.soft:", "case err == io.EOF, err == io.ErrUnexpectedEOF:"),
    ("H-stall", "stream.go", "if empty++; empty >= stalls {", "if false {"),
    ("H-stall-reset", "stream.go", "\t\tdefault:\n\t\t\tempty = 0\n", ""),
    ("H-bound", "stream.go", "if !s.end.IsZero() && !at.Before(s.end) {", "if false {"),
    ("H-bound2", "stream.go", "if !s.end.IsZero() && !at.Before(s.end) {", "if !at.Before(s.end) {"),
    ("H-cause-revoked", "stream.go", "\tcase <-s.entry.Revoked():\n\t\tif s.ctx.Err() == nil {\n\t\t\treturn ErrRevoked\n\t\t}", ""),
    ("H-cause-ctx-first", "stream.go", "\t\tif s.ctx.Err() == nil {\n\t\t\treturn ErrRevoked\n\t\t}", "\t\treturn ErrRevoked"),
    ("H-cause-ctx", "stream.go", "case s.ctx.Err() != nil:\n\t\treturn ErrCanceled\n\tcase errors.Is", "case errors.Is"),
    ("H-cause-timeout", "stream.go", "case errors.Is(err, transport.ErrTimeout):\n\t\treturn s.limit", "case false:\n\t\treturn s.limit"),
    ("H-write-deadline", "stream.go", "if d.SetWriteDeadline(at) != nil {\n\t\t\treturn s.wrote()\n\t\t}", "d.SetWriteDeadline(at)"),
    ("H-write-deadline2", "stream.go", "at, _ := s.bound(s.cfg.Idle, ErrIdle)\n", "at := s.cfg.Now().Add(s.cfg.Idle)\n"),
    ("H-write-short", "stream.go", "if err != nil || n != len(p) {", "if err != nil {"),
    ("H-wrote-ctx", "stream.go", "if s.ctx.Err() != nil {\n\t\treturn afterHead(ErrCanceled)\n\t}\n\treturn ErrWrite", "return ErrWrite"),
    ("H-clear", "stream.go", "d.SetWriteDeadline(time.Time{})", ""),
    ("H-clear-defer", "stream.go", "defer clearDeadline(w)", ""),
    ("H-afterhead", "stream.go", "return &Error{reason: e.reason}", "return e"),
    ("H-copy-once", "stream.go", "if s.used || s.closed {", "if s.closed {"),
    ("H-copy-closed", "stream.go", "if s.used || s.closed {", "if s.used {"),
    ("H-first-write", "stream.go", "if len(s.first) > 0 {\n\t\tif err := s.write(w, s.first); err != nil {\n\t\t\treturn res, err\n\t\t}\n\t\tres.Written += int64(len(s.first))\n\t}", ""),
    ("H-budget-zero", "stream.go", "if h.length > s.allow.Left() {", "if h.length >= s.allow.Left() {"),
    ("H-config-entry", "stream.go", "entry.Allowance() == nil ||", ""),
    ("H-config-kind", "stream.go", "kind < MP4 || kind > Audio ||", ""),
    ("H-config-neg", "stream.go", "cfg.Setup < 0 || cfg.Idle < 0 || cfg.Total < 0", "cfg.Idle < 0 || cfg.Total < 0"),
    # slots.go
    ("H-range-prefix", "slots.go", 'strings.HasPrefix(values[0], "bytes=")', 'strings.HasPrefix(values[0], "bytes")'),
    ("H-range-len", "slots.go", 'values[0][len("bytes="):], "-")', 'values[0][len("bytes"):], "-")'),
    ("H-range-found", "slots.go", "if !found || !ok {", "if _ = found; !ok {"),
    ("H-range-order", "slots.go", "if !ok || n < first {", "if !ok {"),
    ("H-range-many", "slots.go", "if len(values) != 1 ||", "if"),
    ("H-admit-order", "slots.go", "if a == nil || a.Left() == 0 {", "if a == nil {"),
    ("H-release-once", "slots.go", "once.Do(func() {\n\t\t\ts.mu.Lock()\n\t\t\ts.used--\n\t\t\ts.mu.Unlock()\n\t\t})", "s.mu.Lock()\n\t\ts.used--\n\t\ts.mu.Unlock()"),
    ("H-busy-status", "slots.go", 'reason: "busy", status: 429', 'reason: "busy", status: 503'),
    # errors.go and redact.go
    ("H-err-prefix", "errors.go", 'return "stream: " + e.reason', 'return e.reason'),
    ("H-err-is", "errors.go", "return ok && t.reason == e.reason", "return ok"),
    ("H-reason-status", "errors.go", 'reason: "status"', 'reason: "status code"'),
    ("H-redact-format", "redact.go", "fmt.Fprint(f, redacted)", "fmt.Fprintf(f, \"%v\", f)"),
    ("H-redact-string", "redact.go", "func (*Stream) String() string { return redacted }", "func (*Stream) String() string { return \"\" }"),
    ("H-redact-log", "redact.go", "slog.StringValue(redacted)", "slog.StringValue(\"\")"),
    ("H-redact-json", "redact.go", "[]byte(`\"` + redacted + `\"`)", "[]byte(`{}`)"),
    ("H-redact-text", "redact.go", "[]byte(redacted), nil", "[]byte(\"\"), nil"),
    ("H-redact-gostring", "redact.go", "func (*Stream) GoString() string { return redacted }", "func (*Stream) GoString() string { return \"x\" }"),
]


def hand():
    out = []
    for hid, fname, old, new in HAND:
        out.append({"id": hid, "file": fname, "old_text": old, "new_text": new, "kind": "hand"})
    return out


def base_copy(dest):
    if os.path.exists(dest):
        shutil.rmtree(dest)
    os.makedirs(dest)
    for f in ("go.mod", "go.sum"):
        shutil.copy(os.path.join(MOD, f), os.path.join(dest, f))
    for sub in ("internal/ssrf", "internal/media/token", "internal/media/transport", PKG):
        shutil.copytree(os.path.join(MOD, sub), os.path.join(dest, sub), ignore=shutil.ignore_patterns("fuzz"))


def run(cmd, cwd, timeout=300):
    try:
        p = subprocess.run(cmd, cwd=cwd, capture_output=True, text=True, timeout=timeout, env=dict(os.environ, CGO_ENABLED="0"))
        return p.returncode, p.stdout + p.stderr
    except subprocess.TimeoutExpired:
        return 124, "timeout"


def work(args):
    wid, jobs = args
    dest = os.path.join(SCRATCH, "w%d" % wid)
    base_copy(dest)
    results = []
    for mutant in jobs:
        path = os.path.join(dest, PKG, mutant["file"])
        original = open(path).read()
        if mutant["kind"] == "hand":
            if original.count(mutant["old_text"]) != 1:
                results.append({"id": mutant["id"], "status": "BAD_PATTERN", "count": original.count(mutant["old_text"])})
                continue
            mutated = original.replace(mutant["old_text"], mutant["new_text"])
        else:
            lines = original.split("\n")
            if lines[mutant["line"] - 1] != mutant["old"]:
                results.append({"id": mutant["id"], "status": "BAD_PATTERN"})
                continue
            lines[mutant["line"] - 1] = mutant["new"]
            mutated = "\n".join(lines)
        if mutated == original:
            results.append({"id": mutant["id"], "status": "NOOP"})
            continue
        open(path, "w").write(mutated)
        try:
            rc, out = run(["go", "build", "./" + PKG + "/"], dest)
            if rc != 0:
                results.append({"id": mutant["id"], "status": "INVALID", "why": (out.strip().splitlines() or [""])[-1][:100]})
                continue
            rc, out = run(["go", "test", "-count=1", "-timeout", "90s", "./" + PKG + "/"], dest)
            status = "SURVIVED" if rc == 0 else "KILLED"
            by = next((l.strip() for l in out.splitlines() if l.startswith("--- FAIL") or l.startswith("panic") or "timeout" in l[:20]), "")
            results.append({"id": mutant["id"], "status": status, "by": by[:100]})
        finally:
            open(path, "w").write(original)
        if results[-1]["status"] == "SURVIVED":
            print("SURVIVED", mutant["id"], flush=True)
    return results


def main():
    mutants = mechanical() + hand()
    only = set(sys.argv[5].split(",")) if len(sys.argv) > 5 else None
    if only:
        mutants = [m for m in mutants if m["id"] in only]
    if os.environ.get("DRY"):
        print(len(mutants), "mutants")
        return
    shards = [(i, mutants[i::WORKERS]) for i in range(WORKERS)]
    info = {m["id"]: {k: v for k, v in m.items() if k in ("file", "line", "old", "new", "kind", "old_text", "new_text")} for m in mutants}
    results = []
    with futures.ThreadPoolExecutor(WORKERS) as pool:
        for part in pool.map(work, shards):
            results.extend(part)
    for r in results:
        r.update({k: v for k, v in info[r["id"]].items() if k in ("file", "line", "kind")})
        r["mutation"] = (info[r["id"]].get("new_text") or info[r["id"]].get("new", "")).strip()[:120] if r["status"] != "KILLED" else ""
    shutil.rmtree(SCRATCH, ignore_errors=True)
    json.dump(sorted(results, key=lambda r: r["id"]), open(OUT, "w"), indent=1)
    counts = {}
    for r in results:
        counts[r["status"]] = counts.get(r["status"], 0) + 1
    print("SUMMARY", json.dumps(counts), "total", len(results))


if __name__ == "__main__":
    main()
