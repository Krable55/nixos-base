"""Scratch-copy mutation testing for internal/media/source.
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
PKG = "internal/media/source"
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
    if "`" in line or code.strip() == "" or code.lstrip().startswith(("package ", "import", "func (redacted)", "\"")):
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
    ("H-int-anchor", "preview.go", r"`\A(?:0|[1-9][0-9]*)\z`", r"`(?:0|[1-9][0-9]*)`"),
    ("H-int-lead0", "preview.go", "[1-9][0-9]*)\\z`", "[0-9]*)\\z`"),
    ("H-stamp-readback", "stamp.go", "read != f {", "false {"),
    ("H-stamp-readback2", "stamp.go", "int(t.Month()), t.Day()", "int(t.Month()), 1"),
    ("H-with-inplace", "state.go", "next := *st // hls.Media", "next := *st; defer func() { *st = next }() // hls.Media"),
    ("H-master-once", "state.go", "Body: []byte(st.master)}, nil", "Body: []byte(st.master[1:])}, nil"),
    ("H-unterminated", "preview.go", "if j >= len(b) {\n\t\t\t\treturn nil\n\t\t\t}", "if j >= len(b) {\n\t\t\t\tj = len(b) - 1\n\t\t\t}"),
    ("H-scan-nil", "preview.go", "if depth++; depth > MaxDepth {\n\t\t\t\treturn nil\n\t\t\t}", ""),
    ("H-trackindex", "state.go", "\treturn 0, false\n}", "\treturn 0, true\n}"),
    ("H-stamp-frac", "stamp.go", r"(?:\.\d{1,12})?", r"(?:\.\d{1,11})?"),
    ("H-stamp-frac2", "stamp.go", r"(?:\.\d{1,12})?", r"(?:\.\d{1,13})?"),
    ("H-stamp-frac3", "stamp.go", r"(?:\.\d{1,12})?", r"(?:\.\d{0,12})?"),
    ("H-stamp-T", "stamp.go", r"(\d\d)T(\d\d)", r"(\d\d)[Tt](\d\d)"),
    ("H-stamp-Z", "stamp.go", r"(?:Z|([+-])", r"(?:[Zz]|([+-])"),
    ("H-stamp-hour", "stamp.go", r"([01]\d|2[0-3])", r"([012]\d|2[0-4])"),
    ("H-stamp-min", "stamp.go", r"([0-5]\d))\z`", r"([0-6]\d))\z`"),
    ("H-stamp-end", "stamp.go", r"\z`)", r"$`)"),
    ("H-stamp-start", "stamp.go", "`\\A(\\d{4})", "`(\\d{4})"),
    ("H-stamp-year4", "stamp.go", r"(\d{4})-", r"(\d{3,4})-"),
    ("H-stamp-year0", "stamp.go", "if f[0] < 1 {", "if f[0] < 0 {"),
    ("H-stamp-sign", "stamp.go", 'if m[7] == "+" {', 'if m[7] == "-" {'),
    ("H-stamp-offset-sign", "stamp.go", "offset = -offset", "offset = offset"),
    ("H-stamp-local", "stamp.go", "time.UTC)\n\t// time.Date", "time.Local)\n\t// time.Date"),
    ("H-body-cap", "preview.go", "MaxBody = 64 * 1024", "MaxBody = 64*1024 - 1"),
    ("H-body-cap2", "preview.go", "MaxBody = 64 * 1024", "MaxBody = 64*1024 + 1"),
    ("H-url-cap", "preview.go", "MaxURL = 8192", "MaxURL = 8191"),
    ("H-url-cap2", "preview.go", "len(u) <= MaxURL", "len(u) < MaxURL"),
    ("H-depth", "preview.go", "MaxDepth = 32", "MaxDepth = 31"),
    ("H-depth2", "preview.go", "MaxDepth = 32", "MaxDepth = 33"),
    ("H-depth3", "preview.go", "depth > MaxDepth", "depth >= MaxDepth"),
    ("H-master-anchor", "preview.go", r"`\A/api/v1/trailer/stream/", r"`/api/v1/trailer/stream/"),
    ("H-master-end", "preview.go", r"manifest\.m3u8\z`)", r"manifest\.m3u8$`)"),
    ("H-master-dot", "preview.go", r"manifest\.m3u8", "manifest.m3u8"),
    ("H-master-tok", "preview.go", "{1,128})/manifest", "{1,129})/manifest"),
    ("H-master-tok0", "preview.go", "{1,128})/manifest", "{0,128})/manifest"),
    ("H-master-class", "preview.go", "([A-Za-z0-9_-]{1,128})", "([A-Za-z0-9_.-]{1,128})"),
    ("H-landscape", "preview.go", "w.Lsh(w, 1).Cmp(h.Mul(h, big.NewInt(3))) < 0", "w.Lsh(w, 1).Cmp(h.Mul(h, big.NewInt(3))) <= 0"),
    ("H-landscape2", "preview.go", "big.NewInt(3)", "big.NewInt(2)"),
    ("H-landscape3", "preview.go", "w.Lsh(w, 1)", "w.Lsh(w, 2)"),
    ("H-narrow-or", "preview.go", "if !ok1 || !ok2 {", "if !ok1 && !ok2 {"),
    ("H-positive", "preview.go", "return n, n.Sign() > 0", "return n, n.Sign() >= 0"),
    ("H-kind-and", "preview.go", '(kind != "mp4" && kind != "hls")', '(kind != "mp4" || kind != "hls")'),
    ("H-kind-swap", "preview.go", 'urlField, audioField = "mp4_url", "mp4_audio"', 'urlField, audioField = "url", "audio"'),
    ("H-audio-hls-field", "preview.go", 'urlField, audioField := "url", "audio"', 'urlField, audioField := "url", "mp4_audio"'),
    ("H-audio-true", "preview.go", 'case "true":\n\t\tp.audio = true', 'case "true":\n\t\tp.audio = false'),
    ("H-audio-default", "preview.go", 'case "", "false":', 'case "false":'),
    ("H-master-only-hls", "preview.go", 'kind == "hls" && masterPattern', 'true && masterPattern'),
    ("H-utf8", "preview.go", "len(body) > MaxBody || !utf8.Valid(body)", "len(body) > MaxBody"),
    ("H-nan", "preview.go", 'bytes.HasPrefix(b[i:], []byte("NaN"))', "false"),
    ("H-inf", "preview.go", 'bytes.HasPrefix(b[i:], []byte("Infinity"))', "false"),
    ("H-neginf", "preview.go", 'bytes.HasPrefix(b[i:], []byte("-Infinity"))', "false"),
    ("H-nan-skip", "preview.go", 'out, i = append(out, "null"...), i+2', 'out, i = append(out, "null"...), i+1'),
    ("H-inf-skip", "preview.go", 'out, i = append(out, "null"...), i+7', 'out, i = append(out, "null"...), i+6'),
    ("H-neginf-skip", "preview.go", 'out, i = append(out, "null"...), i+8', 'out, i = append(out, "null"...), i+7'),
    ("H-str-escape", "preview.go", "if b[j] == '\\\\' {\n\t\t\t\t\tj++\n\t\t\t\t}", ""),
    ("H-depth-dec", "preview.go", "depth--", "depth -= 0"),
    ("H-str-raw0", "preview.go", "len(raw) == 0 || raw[0] != '\"' ||", "len(raw) == 0 ||"),
    ("H-source-nil", "bridge.go", "if h != nil {", "if true {"),
    ("H-v1-404", "bridge.go", "Status: 404", "Status: 503"),
    ("H-v1-empty", "bridge.go", 'if p.p().mp4 == "" {', "if false {"),
    ("H-v1-hls", "bridge.go", "return p.Source(nil), nil", "return token.Source{URL: p.p().mp4}, nil"),
    ("H-master-rx", "state.go", r"`\A(?:(m)\.m3u8|([va])\.m3u8|([va])/(i|0|[1-9][0-9]{0,3}))\z`", r"`\A(?:(m)\.m3u8|([va])\.m3u8|([va])/(i|0|[1-9][0-9]{0,4}))\z`"),
    ("H-name-rx2", "state.go", r"[1-9][0-9]{0,3}))\z`", r"[0-9]{1,4}))\z`"),
    ("H-name-rx3", "state.go", r"\A(?:(m)", r"(?:(m)"),
    ("H-name-rx4", "state.go", r"{0,3}))\z`", r"{0,3}))`"),
    ("H-name-rx5", "state.go", r"(i|0|", r"(i|"),
    ("H-name-rx6", "state.go", r"([va])/(i", r"([vab])/(i"),
    ("H-name-rx7", "state.go", r"|([va])\.m3u8|", r"|([vab])\.m3u8|"),
    ("H-offer-master", "state.go", "m := masterPattern.FindStringSubmatch(path)\n\tif m == nil {", "m := masterPattern.FindStringSubmatch(path)\n\tif false {"),
    ("H-offer-audio", "state.go", "if choice.SeparateAudio {", "if false {"),
    ("H-offer-audio2", "state.go", "hls.Resolve(path, choice.AudioURI, st.token)", "hls.Resolve(path, choice.Video, st.token)"),
    ("H-offer-video", "state.go", "hls.Resolve(path, choice.Video, st.token)", "hls.Resolve(path, choice.AudioURI, st.token)"),
    ("H-offer-token", "state.go", "st := state{token: m[1], choice: choice}", 'st := state{token: "x", choice: choice}'),
    ("H-with-loaded", "state.go", "if st.lists[i] != nil {", "if false {"),
    ("H-with-track", "state.go", 'if !ok || st.paths[i] == "" {', "if !ok {"),
    ("H-with-token", "state.go", "hls.Media(body, st.paths[i], st.token, track)", "hls.Media(body, st.paths[i], st.token, \"v\")"),
    ("H-with-path", "state.go", "hls.Media(body, st.paths[i], st.token, track)", "hls.Media(body, st.paths[video], st.token, track)"),
    ("H-reason", "state.go", "return refuse(r.Reason)", 'return refuse("playlist")'),
    ("H-reason2", "state.go", 'return refuse("playlist")\n}\n\n// OfferHLS', 'return refuse("x")\n}\n\n// OfferHLS'),
    ("H-audio-sep", "state.go", 's.s() != nil && s.s().paths[audio] != ""', "s.s() != nil"),
    ("H-audio-flag", "state.go", "func (s *State) Audio() bool { return s.s() != nil }", "func (s *State) Audio() bool { return s.SeparateAudio() }"),
    ("H-route-m", "state.go", "if m[1] != \"\" {", "if false {"),
    ("H-route-audio-path", "state.go", 'if st.paths[i] == "" {\n\t\treturn Action{}, ErrNotFound', 'if false {\n\t\treturn Action{}, ErrNotFound'),
    ("H-route-load", "state.go", "if list == nil {\n\t\t\treturn Action{Kind: LoadPlaylist", "if false {\n\t\t\treturn Action{Kind: LoadPlaylist"),
    ("H-route-seg-nolist", "state.go", "if list == nil {\n\t\treturn Action{}, ErrNotFound", "if false {\n\t\treturn Action{}, ErrNotFound"),
    ("H-route-init", "state.go", "if !list.hasInit {", "if false {"),
    ("H-route-index", "state.go", "if n >= len(list.segments) {", "if n > len(list.segments) {"),
    ("H-route-index2", "state.go", "if n >= len(list.segments) {", "if n >= len(list.segments)-1 {"),
    ("H-route-nil", "state.go", "if st == nil || m == nil {", "if m == nil {"),
    ("H-route-nil2", "state.go", "if st == nil || m == nil {", "if st == nil {"),
    ("H-route-track", "state.go", "track := m[2] + m[3]", "track := m[2]"),
    ("H-route-pl-track", "state.go", "Fetch: newRequest(request{track: track, path: st.paths[i], playlist: true, index: -1})}", "Fetch: newRequest(request{track: track, path: st.paths[i], playlist: false, index: -1})}"),
    ("H-route-pl-index", "state.go", "playlist: true, index: -1", "playlist: true, index: 0"),
    ("H-route-init-index", "state.go", "path: list.init, init: true, index: -1", "path: list.init, init: true, index: 0"),
    ("H-route-seg-path", "state.go", "path: list.segments[n], index: n", "path: list.init, index: n"),
    ("H-route-body-copy", "state.go", "Body: []byte(list.text)", "Body: []byte(list.text + \"\")"),
    ("H-keys-init", "state.go", "if st.lists[i].hasInit {\n\t\tkeys = append(keys, track+\"/i\")\n\t}", ""),
    ("H-keys-nil", "state.go", "st == nil || !ok || st.lists[i] == nil", "st == nil || !ok"),
    ("H-with-nil", "state.go", "st := s.s()\n\tif st == nil {\n\t\treturn nil, refuse(\"state\")\n\t}\n\ti, ok", "st := s.s()\n\ti, ok"),
    ("H-s-open", "state.go", "if s == nil || s.open == nil {", "if s == nil {"),
    ("H-req-key-track", "request.go", 'case q.track == "":\n\t\treturn ""', "case false:\n\t\treturn \"\""),
    ("H-req-key-pl", "request.go", 'return q.track + ".m3u8"', 'return q.track + "/m"'),
    ("H-req-key-init", "request.go", 'return q.track + "/i"', 'return q.track + "/0"'),
    ("H-req-empty", "request.go", "if r.open == nil {", "if false {"),
    ("H-req-empty-index", "request.go", "var emptyRequest = &request{index: -1}", "var emptyRequest = &request{}"),
    ("H-prev-empty", "preview.go", "if p.open == nil {", "if false {"),
    ("H-redact-format", "redact.go", 'fmt.Fprint(f, "source."+marker)', "fmt.Fprint(f, f)"),
    ("H-redact-string", "redact.go", 'func (redacted) String() string { return "source." + marker }', 'func (redacted) String() string { return "" }'),
    ("H-redact-gostring", "redact.go", 'func (redacted) GoString() string { return "source." + marker }', 'func (redacted) GoString() string { return "x" }'),
    ("H-redact-log", "redact.go", "slog.StringValue(marker)", 'slog.StringValue("")'),
    ("H-redact-json", "redact.go", '[]byte(`"` + marker + `"`)', "[]byte(`{}`)"),
    ("H-redact-text", "redact.go", "[]byte(marker), nil", '[]byte(""), nil'),
    ("H-marker", "redact.go", 'const marker = "[redacted]"', 'const marker = "[hidden]"'),
    ("H-embed-state", "state.go", "type State struct {\n\tredacted\n", "type State struct {\n"),
    ("H-embed-request", "request.go", "type Request struct {\n\tredacted\n", "type Request struct {\n"),
    ("H-embed-preview", "preview.go", "type Preview struct {\n\tredacted\n", "type Preview struct {\n"),
    ("H-unavailable", "preview.go", "return &token.Error{Status: 503}", "return &token.Error{Status: 404}"),
    ("H-notfound", "errors.go", 'errors.New("source: not found")', 'errors.New("source: gone")'),
    ("H-refused-msg", "errors.go", '"source: refused: " + r.Reason', '"refused: " + r.Reason'),
    ("H-track-names", "state.go", 'case "a":\n\t\treturn audio, true', 'case "a":\n\t\treturn video, true'),
    ("H-ssrf-skip", "preview.go", "if _, ok := ssrf.ParseVideoURL(u); ok {", "if true {"),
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
    for sub in ("internal/hls", "internal/ssrf", "internal/media/token", PKG):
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
            rc, out = run(["go", "test", "-count=1", "-timeout", "180s", "./" + PKG + "/"], dest)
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
