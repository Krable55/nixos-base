"""Scratch-copy mutation testing for internal/media/token. Usage: python3 -I -B mutate.py MODULE_DIR SCRATCH
Every mutant is applied to a COPY; the real tree is never touched."""
import json, os, shutil, subprocess, sys

MOD, SCRATCH = sys.argv[1], sys.argv[2]
PKG = "internal/media/token"
NL = "\n"
M = []  # (id, file, old, new, note)
def m(i, f, old, new, note=""): M.append((i, f, old, new, note))

# --- allowance.go
m("A1", "allowance.go", "if wanted < 0 {", "if wanted > 0 {")
m("A2", "allowance.go", "granted := min(wanted, a.left)", "granted := wanted")
m("A3", "allowance.go", "a.left -= granted", "a.left += granted")
m("A4", "allowance.go", "a.left -= granted", "a.left -= wanted")
m("A5", "allowance.go", "if unused < 0 {", "if unused <= 0 {", "EQUIVALENT: refunding 0 is a no-op either way")
m("A6", "allowance.go", "a.left += min(unused, AllowanceCap-a.left)", "a.left += unused")
m("A7", "allowance.go", "256 << 20", "255 << 20")
m("A8", "allowance.go", "return &Allowance{left: AllowanceCap}", "return &Allowance{left: AllowanceCap - 1}")
m("A9", "allowance.go", "func (a *Allowance) Take(wanted int64) int64 {" + NL + "\ta.mu.Lock()" + NL + "\tdefer a.mu.Unlock()", "func (a *Allowance) Take(wanted int64) int64 {")
m("A10", "allowance.go", "func (a *Allowance) Left() int64 {" + NL + "\ta.mu.Lock()" + NL + "\tdefer a.mu.Unlock()", "func (a *Allowance) Left() int64 {")
m("A11", "allowance.go", "func (a *Allowance) Refund(unused int64) {" + NL + "\ta.mu.Lock()" + NL + "\tdefer a.mu.Unlock()", "func (a *Allowance) Refund(unused int64) {")
m("A12", "allowance.go", "if unused < 0 {" + NL + "\t\treturn", "if unused < -1 {" + NL + "\t\treturn")
# --- constants
m("C1", "table.go", "Lifetime = 20 * time.Minute", "Lifetime = 21 * time.Minute")
m("C2", "table.go", "Margin = 10 * time.Minute", "Margin = 9 * time.Minute")
m("C3", "table.go", "Shortest = 11 * time.Minute", "Shortest = 10 * time.Minute")
m("C4", "table.go", "Reusable = 30 * time.Second", "Reusable = 29 * time.Second")
m("C5", "table.go", "Reusable = 30 * time.Second", "Reusable = 31 * time.Second")
m("C6", "table.go", "tokenBytes = 24", "tokenBytes = 18")
m("C7", "table.go", "tokenBytes = 24", "tokenBytes = 32")
# --- New / Ticket / Check
m("N1", "table.go", "c.Wall == nil || c.Mono == nil", "c.Wall == nil && c.Mono == nil")
m("N2", "table.go", "if r == nil {" + NL + "\t\tr = rand.Reader" + NL + "\t}", "")
m("N3", "table.go", "rand.Reader", "zeroReader{}", "compile check: zeroReader undefined -> INVALID expected")
m("K1", "table.go", "t.tickets++", "")
m("K2", "table.go", "n := t.tickets" + NL + "\tt.tickets++" + NL + "\treturn n", "t.tickets++" + NL + "\treturn t.tickets")
m("K3", "table.go", "if expires.Before(t.wall().Add(Shortest)) {", "if !expires.After(t.wall().Add(Shortest)) {")
m("K4", "table.go", "return &Error{Status: 404}" + NL + "\t}" + NL + "\treturn nil", "return &Error{Status: 503}" + NL + "\t}" + NL + "\treturn nil")
m("K5", "table.go", "t.wall().Add(Shortest)", "t.wall().Add(Lifetime)")
m("K6", "table.go", "if expires.Before(t.wall().Add(Shortest)) {", "if false {")
# --- Get
m("G1", "table.go", "t.mono() < e.p().deadline {", "t.mono() <= e.p().deadline {")
m("G2", "table.go", "== 1 && !t.revoked && t.mono() < e.p().deadline", "== 1 && t.mono() < e.p().deadline")
m("G3", "table.go", "[]byte(token)) == 1 && !t.revoked", "[]byte(token)) != 1 && !t.revoked")
m("G4", "table.go", "constantTimeEqual([]byte(e.p().token), []byte(token)) == 1", "e.p().token == token")
m("G5", "table.go", "if !t.have {" + NL + "\t\treturn Entry{}, false", "if false {" + NL + "\t\treturn Entry{}, false")
m("G6", "table.go", "return e, true", "return Entry{}, true")
m("G7", "table.go", "&& !t.revoked && t.mono() < e.p().deadline", "&& !t.revoked && t.mono() < e.p().deadline+time.Second")
m("G8", "table.go", "&& !t.revoked && t.mono() < e.p().deadline", "&& !t.revoked && t.mono() < e.p().deadline-time.Nanosecond")
# --- floorSeconds
m("F1", "table.go", "f := d / time.Second * time.Second", "f := d")
m("F2", "table.go", "if d < f {", "if d > f {")
m("F3", "table.go", "if d < f {", "if false {")
m("F4", "table.go", "f -= time.Second", "f -= 2 * time.Second")
# --- reusable
m("R1", "table.go", "if t.have && !t.revoked && t.cur.p().title == title", "if !t.revoked && t.cur.p().title == title")
m("R2", "table.go", "if t.have && !t.revoked && t.cur.p().title == title", "if t.have && t.cur.p().title == title")
m("R3", "table.go", "t.cur.p().title == title && t.cur.p().deadline-now >= Reusable", "t.cur.p().title != title && t.cur.p().deadline-now >= Reusable")
m("R4", "table.go", "deadline-now >= Reusable", "deadline-now > Reusable")
m("R5", "table.go", "deadline-now >= Reusable", "deadline-now >= Reusable-time.Nanosecond")
m("R6", "table.go", "return t.reusable(title, t.mono())", "return t.reusable(title, 0)")
# --- Hold
m("H1", "table.go", "if t.closed {" + NL + "\t\treturn Entry{}, 0, ErrClosed", "if false {" + NL + "\t\treturn Entry{}, 0, ErrClosed")
m("H2", "table.go", "return Entry{}, 0, ErrClosed", "return Entry{}, 0, ErrEntropy")
m("H3", "table.go", "min(src.Expires.Sub(wall)-Margin, Lifetime)", "max(src.Expires.Sub(wall)-Margin, Lifetime)")
m("H4", "table.go", "min(src.Expires.Sub(wall)-Margin, Lifetime)", "min(src.Expires.Sub(wall), Lifetime)")
m("H5", "table.go", "min(src.Expires.Sub(wall)-Margin, Lifetime)", "Lifetime")
m("H6", "table.go", "d.ticket = max(ticket, d.ticket)", "d.ticket = min(ticket, d.ticket)")
m("H7", "table.go", "d.ticket = max(ticket, d.ticket)", "d.ticket = ticket")
m("H8", "table.go", "if d.hls == nil {", "if true {")
m("H9", "table.go", "if d.hls == nil {", "if false {")
m("H10", "table.go", 'if src.URL != "" && d.url == "" {', 'if d.url == "" {')
m("H11", "table.go", 'if src.URL != "" && d.url == "" {', 'if src.URL != "" {')
m("H12", "table.go", "min(d.deadline, now+life)", "now+life")
m("H13", "table.go", "min(d.deadline, now+life)", "d.deadline")
m("H14", "table.go", "d.url, d.audio, d.deadline = src.URL, src.Audio,", "d.url, d.audio, d.deadline = src.URL, d.audio,")
m("H15", "table.go", "case t.have && ticket < t.cur.p().ticket:", "case t.have && ticket <= t.cur.p().ticket:")
m("H16", "table.go", "case t.have && ticket < t.cur.p().ticket:", "case t.have && ticket > t.cur.p().ticket:")
m("H17", "table.go", "case t.have && ticket < t.cur.p().ticket:", "case ticket < t.cur.p().ticket:", "EQUIVALENT: with nothing held the zero record's ticket is 0 and uint64 < 0 is never true")
m("H18", "table.go", "return Entry{}, 0, &Error{Status: 503}", "return Entry{}, 0, &Error{Status: 404}")
m("H19", "table.go", "return Entry{}, 0, ErrEntropy", "return Entry{}, 0, nil")
m("H20", "table.go", "t.retire()" + NL + "\t\tt.revoked = false", "t.revoked = false")
m("H21", "table.go", "t.retire()" + NL + "\t\tt.revoked = false", "t.retire()")
m("H22", "table.go", "t.cur, t.have = e, true", "t.cur = e")
m("H23", "table.go", "t.cur, t.have = e, true", "t.have = true")
m("H24", "table.go", "return e, int64(floorSeconds(e.p().deadline-now) / time.Second), nil", "return e, int64(floorSeconds(e.p().deadline-now)/time.Second) + 1, nil")
m("H25", "table.go", "deadline: now + life, ticket: ticket,", "deadline: now + Lifetime, ticket: ticket,")
m("H26", "table.go", "deadline: now + life, ticket: ticket,", "deadline: now + life, ticket: 0,")
m("H27", "table.go", "e = newEntry(&d)", "e = held")
m("H28", "table.go", "token: base64.RawURLEncoding.EncodeToString(raw[:]), title: title,", "token: base64.StdEncoding.EncodeToString(raw[:]), title: title,")
m("H29", "table.go", "title: title, url: src.URL, audio: src.Audio,", 'title: title, url: src.URL, audio: !src.Audio,')
m("H30", "table.go", "hls: src.HLS," + NL + "\t\t\tgone: make(chan struct{}),", "gone: make(chan struct{}),")
m("H31", "table.go", "allow: NewAllowance(), hls: src.HLS,", "allow: held.Allowance(), hls: src.HLS,")
m("H32", "table.go", "now, wall := t.mono(), t.wall()", "now, wall := t.mono(), t.wall().Add(time.Second)")
m("H33", "table.go", "if _, err := io.ReadFull(t.rnd, raw[:]); err != nil {", "if _, err := t.rnd.Read(raw[:]); err != nil {")
# --- retire / Live / Revoke / RevokeAll / Close
m("V1", "table.go", "if !t.have || t.revoked {" + NL + "\t\treturn", "if !t.have {" + NL + "\t\treturn")
m("V2", "table.go", "if !t.have || t.revoked {" + NL + "\t\treturn", "if !t.have && t.revoked {" + NL + "\t\treturn")
m("V3", "table.go", "close(t.cur.p().gone)", "")
m("V4", "table.go", 'd.url, d.hls = "", nil', "")
m("V5", "table.go", "t.revoked = true" + NL + "\tclose", "close")
m("V6", "table.go", "_, ok := t.Get(e.Token())" + NL + "\treturn ok", "return true")
m("V7", "table.go", "constantTimeEqual([]byte(t.cur.p().token), []byte(token)) != 1", "constantTimeEqual([]byte(t.cur.p().token), []byte(token)) == 1")
m("V8", "table.go", "if !t.have || constantTimeEqual", "if constantTimeEqual")
m("V9", "table.go", "live := !t.revoked && t.mono() < t.cur.p().deadline", "live := t.mono() < t.cur.p().deadline")
m("V10", "table.go", "live := !t.revoked && t.mono() < t.cur.p().deadline", "live := !t.revoked && t.mono() <= t.cur.p().deadline")
m("V11", "table.go", "t.retire()" + NL + "\treturn live", "return live")
m("V12", "table.go", "t.retire()" + NL + "\treturn live", "t.retire()" + NL + "\treturn true")
m("V13", "table.go", "func (t *Table) RevokeAll() {" + NL + "\tt.mu.Lock()" + NL + "\tdefer t.mu.Unlock()" + NL + "\tt.retire()", "func (t *Table) RevokeAll() {" + NL + "\tt.mu.Lock()" + NL + "\tdefer t.mu.Unlock()")
m("V14", "table.go", "t.retire()" + NL + "\tt.closed = true", "t.closed = true")
m("V15", "table.go", "t.retire()" + NL + "\tt.closed = true", "t.retire()")
m("V16", "table.go", "func (t *Table) Close() {" + NL + "\tt.mu.Lock()" + NL + "\tdefer t.mu.Unlock()", "func (t *Table) Close() {")
m("V17", "table.go", "func (t *Table) Ticket() uint64 {" + NL + "\tt.mu.Lock()" + NL + "\tdefer t.mu.Unlock()", "func (t *Table) Ticket() uint64 {")
m("V18", "table.go", "func (t *Table) Reusable(title string) (Entry, bool) {" + NL + "\tt.mu.Lock()" + NL + "\tdefer t.mu.Unlock()", "func (t *Table) Reusable(title string) (Entry, bool) {")
m("V19", "table.go", "func (t *Table) Get(token string) (Entry, bool) {" + NL + "\tt.mu.Lock()" + NL + "\tdefer t.mu.Unlock()", "func (t *Table) Get(token string) (Entry, bool) {")
m("V20", "table.go", "func (t *Table) Revoke(token string) bool {" + NL + "\tt.mu.Lock()" + NL + "\tdefer t.mu.Unlock()", "func (t *Table) Revoke(token string) bool {")
m("V21", "table.go", "d := *t.cur.p() // a fresh record: snapshots already handed out keep theirs", "d := *t.cur.p()" + NL + "\tt.cur.p().url, t.cur.p().hls = \"\", nil")
# --- entry.go accessors and redaction
m("E1", "entry.go", "func (e Entry) Token() string { return e.rec().token }", 'func (e Entry) Token() string { return "" }')
m("E2", "entry.go", "func (e Entry) Title() string { return e.rec().title }", 'func (e Entry) Title() string { return "" }')
m("E3", "entry.go", "func (e Entry) URL() string { return e.rec().url }", 'func (e Entry) URL() string { return "" }')
m("E4", "entry.go", "func (e Entry) Audio() bool { return e.rec().audio }", "func (e Entry) Audio() bool { return !e.rec().audio }")
m("E5", "entry.go", "func (e Entry) Deadline() time.Duration { return e.rec().deadline }", "func (e Entry) Deadline() time.Duration { return 0 }")
m("E6", "entry.go", "func (e Entry) Ticket() uint64 { return e.rec().ticket }", "func (e Entry) Ticket() uint64 { return 0 }")
m("E7", "entry.go", "func (e Entry) Allowance() *Allowance { return e.rec().allow }", "func (e Entry) Allowance() *Allowance { return nil }")
m("E8", "entry.go", "func (e Entry) HLS() any { return e.rec().hls }", "func (e Entry) HLS() any { return nil }")
m("E9", "entry.go", "func (e Entry) Revoked() <-chan struct{} { return e.rec().gone }", "func (e Entry) Revoked() <-chan struct{} { return nil }")
m("E10", "entry.go", "func (Entry) Format(f fmt.State, _ rune) { fmt.Fprint(f, \"token.Entry{\"+redacted+\"}\") }", "func (e Entry) Format(f fmt.State, _ rune) { fmt.Fprint(f, e.Token()) }")
m("E11", "entry.go", "func (Entry) String() string { return \"token.Entry{\" + redacted + \"}\" }", "func (e Entry) String() string { return e.URL() }")
m("E12", "entry.go", "func (Entry) GoString() string { return \"token.Entry{\" + redacted + \"}\" }", "func (e Entry) GoString() string { return e.URL() }")
m("E13", "entry.go", "func (Entry) LogValue() slog.Value { return slog.StringValue(redacted) }", "func (e Entry) LogValue() slog.Value { return slog.StringValue(e.Token()) }")
m("E14", "entry.go", "func (Entry) MarshalJSON() ([]byte, error) { return []byte(`\"` + redacted + `\"`), nil }", "func (e Entry) MarshalJSON() ([]byte, error) { return []byte(`\"` + e.URL() + `\"`), nil }")
m("E15", "entry.go", "func (Entry) MarshalText() ([]byte, error) { return []byte(redacted), nil }", "func (e Entry) MarshalText() ([]byte, error) { return []byte(e.Token()), nil }")
m("E16", "entry.go", "func (Source) Format(f fmt.State, _ rune) { fmt.Fprint(f, \"token.Source{\"+redacted+\"}\") }", "func (s Source) Format(f fmt.State, _ rune) { fmt.Fprint(f, s.URL) }")
m("E17", "entry.go", "func (Source) String() string { return \"token.Source{\" + redacted + \"}\" }", "func (s Source) String() string { return s.URL }")
m("E18", "entry.go", "func (Source) GoString() string { return \"token.Source{\" + redacted + \"}\" }", "func (s Source) GoString() string { return s.URL }")
m("E19", "entry.go", "func (Source) LogValue() slog.Value { return slog.StringValue(redacted) }", "func (s Source) LogValue() slog.Value { return slog.StringValue(s.URL) }")
m("E20", "entry.go", "func (Source) MarshalJSON() ([]byte, error) { return []byte(`\"` + redacted + `\"`), nil }", "func (s Source) MarshalJSON() ([]byte, error) { return []byte(`\"` + s.URL + `\"`), nil }")
m("E21", "entry.go", "func (Source) MarshalText() ([]byte, error) { return []byte(redacted), nil }", "func (s Source) MarshalText() ([]byte, error) { return []byte(s.URL), nil }")
m("E22", "entry.go", "type Entry struct{ open func() *record }", "type Entry struct{ open func() *record; leak *record }")
m("E23", "entry.go", "func newEntry(r *record) Entry { return Entry{open: func() *record { return r }} }", "func newEntry(r *record) Entry { return Entry{open: func() *record { return r }, leak: r} }")
m("E24", "table.go", "func (e *Error) Error() string {" + NL + "\tif e.Status == 404 {", "func (e *Error) Error() string {" + NL + "\tif e.Status != 404 {")
m("E25", "table.go", 'return "token: preview unavailable"', 'return "token: preview unavailable " + string(rune(e.Status))')
m("E26", "table.go", 'var ErrEntropy = errors.New("token: entropy source failed")', 'var ErrEntropy = errors.New("token: entropy source failed")' + NL + "func init() { ErrEntropy = ErrClosed }")
m("E27", "table.go", "var constantTimeEqual = subtle.ConstantTimeCompare", "var constantTimeEqual = func(x, y []byte) int { if string(x) == string(y) { return 1 }; return 0 }")

m("N2b", "table.go", "r = rand.Reader", "r = nil")
m("N3b", "table.go", "return &Table{wall: c.Wall, mono: c.Mono, rnd: r}, nil", "return &Table{wall: c.Wall, mono: c.Mono, rnd: rand.Reader}, nil")
m("H5b", "table.go", "min(src.Expires.Sub(wall)-Margin, Lifetime)", "min(Lifetime, src.Expires.Sub(wall)*0+Lifetime)")
m("V12b", "table.go", "t.retire()" + NL + "\treturn live", "t.retire()" + NL + "\treturn !live")
m("E27b", "table.go", "var constantTimeEqual = subtle.ConstantTimeCompare", "var constantTimeEqual = func(x, y []byte) int {" + NL + "\tif string(x) == string(y) {" + NL + "\t\treturn 1" + NL + "\t}" + NL + "\treturn 0" + NL + "}")
ONLY = set(sys.argv[3].split(",")) if len(sys.argv) > 3 else None
OUTNAME = sys.argv[4] if len(sys.argv) > 4 else "mutation-results.json"
if ONLY: M[:] = [x for x in M if x[0] in ONLY]

def run(cmd, cwd, timeout=300):
    try:
        p = subprocess.run(cmd, cwd=cwd, capture_output=True, text=True, timeout=timeout,
                           env=dict(os.environ, CGO_ENABLED="1" if "-race" in cmd else "0"))
        return p.returncode, (p.stdout + p.stderr)
    except subprocess.TimeoutExpired:
        return 124, "timeout"

results = []
for mid, fname, old, new, note in M:
    if os.path.exists(SCRATCH): shutil.rmtree(SCRATCH)
    os.makedirs(SCRATCH + "/" + PKG)
    for f in ("go.mod", "go.sum"): shutil.copy(MOD + "/" + f, SCRATCH + "/" + f)
    shutil.copytree(MOD + "/" + PKG, SCRATCH + "/" + PKG, dirs_exist_ok=True, ignore=shutil.ignore_patterns("fuzz"))
    path = SCRATCH + "/" + PKG + "/" + fname
    src = open(path).read()
    if src.count(old) != 1:
        results.append({"id": mid, "status": "BAD_PATTERN", "count": src.count(old), "note": note}); print(mid, "BAD_PATTERN", src.count(old)); continue
    open(path, "w").write(src.replace(old, new))
    rc, out = run(["go", "build", "./" + PKG + "/"], SCRATCH)
    if rc != 0:
        results.append({"id": mid, "status": "INVALID", "note": note, "why": out.strip().splitlines()[-1][:120] if out.strip() else ""}); print(mid, "INVALID"); continue
    rc, out = run(["go", "test", "-race", "-count=1", "-timeout", "120s", "./" + PKG + "/"], SCRATCH)
    status = "SURVIVED" if rc == 0 else "KILLED"
    first = next((l.strip() for l in out.splitlines() if l.startswith("--- FAIL") or "DATA RACE" in l or "panic" in l), "")
    results.append({"id": mid, "status": status, "by": first[:110], "note": note}); print(mid, status, first[:90])
shutil.rmtree(SCRATCH, ignore_errors=True)
json.dump(results, open(os.path.dirname(os.path.abspath(__file__)) + "/" + OUTNAME, "w"), indent=1)
c = {}
for r in results: c[r["status"]] = c.get(r["status"], 0) + 1
print("SUMMARY", json.dumps(c), "total", len(results))
