"""Scratch-copy mutation testing for internal/media/transport.
Usage: python3 -I -B mutate.py MODULE_DIR SCRATCH_ROOT OUT_JSON [WORKERS]
Every mutant is applied to a per-worker COPY of the module; the real tree is never touched.
Outcome per mutant: KILLED (tests fail), KILLED-VET (go vet fails), INVALID (does not compile), SURVIVED."""
import concurrent.futures, json, os, shutil, subprocess, sys

MOD, SCRATCH, OUT = sys.argv[1], sys.argv[2], sys.argv[3]
WORKERS = int(sys.argv[4]) if len(sys.argv) > 4 else 4
PKG = "internal/media/transport"
M = []  # (id, file, old, new, note, expected)  expected: kill | equiv


def m(i, f, old, new, note="", expected="kill"):
    M.append((i, f, old, new, note, expected))


# ---------------------------------------------------------------- client.go
m("C1", "client.go", "const SetupTimeout = 5 * time.Second", "const SetupTimeout = 6 * time.Second")
m("C2", "client.go", "cfg.Resolver == nil || cfg.Dialer == nil", "cfg.Resolver == nil && cfg.Dialer == nil")
m("C3", "client.go", "if setup <= 0 {", "if setup < 0 {")
m("C4", "client.go", "if strings.IndexByte(s, '#') >= 0 {", "if strings.IndexByte(s, '#') > 0 {")
m("C5", "client.go", "if i+2 >= len(s) ||", "if i+2 > len(s) ||")
m("C6", "client.go", "!isHex(s[i+1]) || !isHex(s[i+2])", "!isHex(s[i+1]) && !isHex(s[i+2])")
m("C7", "client.go", "\t\ti += 2\n\t}\n\treturn true", "\t\ti += 1\n\t}\n\treturn true",
  "EQUIVALENT: the two hex digits after a valid escape are never '%', so skipping one or two gives the same verdict", "equiv")
HEX = "return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'"
m("C8a", "client.go", HEX, HEX.replace("c <= 'f'", "c <= 'g'"))
m("C8b", "client.go", HEX, HEX.replace("c <= 'F'", "c <= 'G'"))
m("C8c", "client.go", HEX, HEX.replace("c <= '9'", "c <= ':'"))
m("C8d", "client.go", HEX, HEX.replace("c >= '0'", "c >= '/'"))
m("C8e", "client.go", HEX, HEX.replace("c >= 'a'", "c >= '`'"))
m("C8f", "client.go", HEX, HEX.replace("c >= 'A'", "c >= '@'"))
m("C8g", "client.go", HEX, HEX.replace("c >= '0' && c <= '9' ||", ""))
PR = "if s[i] < '!' || s[i] > '~' || s[i] == '\\\\' {"
m("C9a", "client.go", PR, PR.replace("< '!'", "<= '!'"))
m("C9b", "client.go", PR, PR.replace("> '~'", ">= '~'"))
m("C9c", "client.go", PR, PR.replace(" || s[i] == '\\\\'", ""))
m("C9d", "client.go", PR, PR.replace("< '!' ||", "< '!' &&"))
m("C10a", "client.go", "if len(r) > 100 {", "if len(r) >= 100 {")
m("C10b", "client.go", "if len(r) > 100 {", "if len(r) > 101 {")
m("C10c", "client.go", "if r[i] < ' ' || r[i] > '~' {", "if r[i] <= ' ' || r[i] > '~' {")
m("C10d", "client.go", "if r[i] < ' ' || r[i] > '~' {", "if r[i] < ' ' || r[i] >= '~' {")
m("C10e", "client.go", "if r[i] < ' ' || r[i] > '~' {", "if r[i] < ' ' || r[i] > 0x7f {")
m("C10f", "client.go", "if r[i] < ' ' || r[i] > '~' {", "if r[i] < 0x1f || r[i] > '~' {")
m("C11a", "client.go", "if !rangeOK(req.Range) {\n\t\treturn nil, ErrRequest\n\t}", "")
m("C11b", "client.go", "if !rangeOK(req.Range) {\n\t\treturn nil, ErrRequest", "if !rangeOK(req.Range) {\n\t\treturn nil, ErrDestination")
m("C12", "client.go", "if !wellFormed(req.URL) {\n\t\treturn nil, ErrDestination\n\t}", "")
m("C13a", "client.go", "family = video.FamilyOr(family)", "family = video.FamilyOr(0)")
m("C13b", "client.go", "family = video.FamilyOr(family)", "family = video.Family")
m("C13c", "client.go", "family := video.FamilyOr(0)", "family := 0")
m("C14a", "client.go", "if redirects == ssrf.MostRedirects {", "if redirects > ssrf.MostRedirects {")
m("C14b", "client.go", "if redirects == ssrf.MostRedirects {", "if redirects == ssrf.MostRedirects-1 {")
m("C14c", "client.go", "if redirects == ssrf.MostRedirects {", "if redirects == ssrf.MostRedirects+1 {")
m("C15a", "client.go", 'if location == "" || !printable(location) {', 'if location == "" && !printable(location) {')
m("C15b", "client.go", 'if location == "" || !printable(location) {', "if !printable(location) {")
m("C15c", "client.go", 'if location == "" || !printable(location) {', 'if location == "" {')
m("C15d", "client.go", "\t\t\treturn nil, ErrRedirects\n\t\t}\n\t\tif !wellFormed", "\t\t\treturn nil, ErrDestination\n\t\t}\n\t\tif !wellFormed")
m("C16", "client.go", "if !wellFormed(location) {\n\t\t\treturn nil, ErrDestination\n\t\t}", "")
m("C17a", "client.go", "case 301, 302, 303, 307, 308:", "case 302, 303, 307, 308:")
m("C17b", "client.go", "case 301, 302, 303, 307, 308:", "case 301, 303, 307, 308:")
m("C17c", "client.go", "case 301, 302, 303, 307, 308:", "case 301, 302, 307, 308:")
m("C17d", "client.go", "case 301, 302, 303, 307, 308:", "case 301, 302, 303, 308:")
m("C17e", "client.go", "case 301, 302, 303, 307, 308:", "case 301, 302, 303, 307:")
m("C17f", "client.go", "case 301, 302, 303, 307, 308:", "case 300, 301, 302, 303, 307, 308:")
m("C17g", "client.go", "case 301, 302, 303, 307, 308:", "case 301, 302, 303, 304, 307, 308:")
m("C17h", "client.go", "case 301, 302, 303, 307, 308:", "case 301, 302, 303, 307, 308, 305:")
m("C18", "client.go", "\t\tconn.Close() // the redirect body is never read\n", "")
m("C19", "client.go", 'location := p.header.Get("Location")', 'location := p.header.Values("Location")[len(p.header.Values("Location"))-1]')
m("C19b", "client.go", 'location := p.header.Get("Location")', 'location := strings.Join(p.header.Values("Location"), "")')
m("C20", "client.go", "return newResponse(parent, conn, p, redirects), nil", "return newResponse(setup, conn, p, redirects), nil")
m("C21", "client.go", "\tdefer cancel()\n", "\t_ = cancel\n")
m("C22", "client.go", "video, ok := ssrf.ParseVideoURL(req.URL)\n\tif !ok {\n\t\treturn nil, ErrDestination", "video, ok := ssrf.ParseVideoURL(req.URL)\n\tif !ok {\n\t\treturn nil, ErrRequest")
m("C23", "client.go", "setup, cancel := context.WithTimeout(parent, c.setup)", "setup, cancel := context.WithTimeout(context.Background(), c.setup)")
m("C24", "client.go", "if !redirect(p.status) {", "if false && !redirect(p.status) {")
# ---------------------------------------------------------------- hop.go
m("H1", "hop.go", "\tif err := ctx.Err(); err != nil {\n\t\tvar zero T\n\t\treturn zero, err\n\t}\n", "")
m("H2a", "hop.go", "r.err == nil && discard != nil {", "r.err != nil && discard != nil {")
m("H2b", "hop.go", "r.err == nil && discard != nil {", "r.err == nil && discard != nil && false {")
m("H3", "hop.go", "\t\tvar zero T\n\t\treturn zero, ctx.Err()\n\t}\n}", "\t\tvar zero T\n\t\treturn zero, nil\n\t}\n}",
  "EQUIVALENT: failure() re-derives timeout/cancel from the contexts, so a nil error here still ends as the same reason", "equiv")
m("H4a", "hop.go", "if parent.Err() != nil {", "if parent.Err() == nil {")
m("H4b", "hop.go", "if parent.Err() != nil {", "if parent.Err() != nil && false {")
m("H4c", "hop.go", "setup.Err() != nil || ok && !time.Now().Before(dl)", "setup.Err() != nil || ok && time.Now().Before(dl)")
m("H4d", "hop.go", "setup.Err() != nil || ok && !time.Now().Before(dl)", "false || ok && !time.Now().Before(dl)",
  "EQUIVALENT: setup is only cancelled by its own deadline or by the caller (handled first), so setup.Err() != nil implies the deadline has passed and the clock clause subsumes it", "equiv")
m("H4e", "hop.go", "setup.Err() != nil || ok && !time.Now().Before(dl)", "setup.Err() != nil || ok && time.Now().After(dl)",
  "EQUIVALENT: differs only at the exact nanosecond the deadline passes", "equiv")
m("H4f", "hop.go", "if dl, ok := setup.Deadline(); setup.Err() != nil || ok && !time.Now().Before(dl) {", "if setup.Err() != nil {")
m("H4g", "hop.go", "return &Error{reason: ErrTimeout.reason, cause: context.DeadlineExceeded}\n\t}\n\treturn reason", "return &Error{reason: ErrTimeout.reason, cause: nil}\n\t}\n\treturn reason")
m("H5", "hop.go", 'LookupNetIP(ctx, "ip", host)', 'LookupNetIP(ctx, "ip4", host)')
m("H6a", "hop.go", "\tcfg.ServerName = host\n", "")
m("H6b", "hop.go", "\tcfg.InsecureSkipVerify = false\n", "")
m("H6c", "hop.go", '\tcfg.NextProtos = []string{"http/1.1"}\n', "")
m("H6d", "hop.go", "if cfg.MinVersion < tls.VersionTLS12 {", "if cfg.MinVersion > tls.VersionTLS12 {")
m("H6e", "hop.go", "cfg = c.tls.Clone()", "cfg = c.tls")
m("H6f", "hop.go", "if c.tls != nil {", "if c.tls == nil {")
m("H6g", "hop.go", "cfg.MinVersion = tls.VersionTLS12", "cfg.MinVersion = tls.VersionTLS11")
m("H6h", "hop.go", "cfg.ServerName = host", "cfg.ServerName = cfg.ServerName")
m("H7a", "hop.go", 'net.JoinHostPort(addr.String(), "443")', 'net.JoinHostPort(addr.String(), "444")')
m("H7b", "hop.go", 'DialContext(ctx, "tcp", target)', 'DialContext(ctx, "tcp4", target)')
m("H7c", "hop.go", "if err != nil || raw == nil {", "if err != nil {")
m("H8", "hop.go", "tc.HandshakeContext(ctx)", "tc.Handshake()",
  "EQUIVALENT: the same deadline is enforced twice more, by the socket deadline and by the AfterFunc that closes the connection", "equiv")
m("H9a", "hop.go", 'b = append(b, "GET "...)', 'b = append(b, "POST "...)')
m("H9b", "hop.go", 'HTTP/1.1\\r\\nHost: "', 'HTTP/1.0\\r\\nHost: "')
m("H9c", "hop.go", 'if rng != "" {', 'if rng == "" {')
m("H9d", "hop.go", "Accept-Encoding: identity", "Accept-Encoding: gzip")
m("H9e", "hop.go", "holyarrs-tv-proxy/1", "holyarrs-tv-proxy/2")
m("H9f", "hop.go", 'User-Agent: holyarrs-tv-proxy/1\\r\\n\\r\\n"', 'User-Agent: holyarrs-tv-proxy/1\\r\\n"')
m("H9g", "hop.go", "b = append(b, v.Target...)", 'b = append(b, "/"...)')
m("H9h", "hop.go", "b = append(b, v.Host...)", "b = append(b, v.Target...)")
m("H9i", "hop.go", 'b = append(b, "Range: "...)', 'b = append(b, "X-Range: "...)')
m("H10a", "hop.go", "if errors.Is(err, ssrf.ErrNoAddress) {", "if !errors.Is(err, ssrf.ErrNoAddress) {")
m("H10b", "hop.go", "ssrf.SelectAddress(answers, family)", "ssrf.SelectAddress(answers, 0)")
m("H10c", "hop.go", "return nil, nil, failure(setup, parent, ErrAddress)", "return nil, nil, failure(setup, parent, ErrNoAddress)")
m("H10d", "hop.go", "return nil, nil, failure(setup, parent, ErrNoAddress)", "return nil, nil, failure(setup, parent, ErrAddress)")
m("H10e", "hop.go", "c.lookup(setup, v.Host)", "c.lookup(setup, v.Host+\".\")")
m("H11", "hop.go", "if !stop() {", "if false && !stop() {")
m("H12a", "hop.go", "\t\traw.SetDeadline(dl)\n", "\t\t_ = dl\n",
  "EQUIVALENT: the AfterFunc registered by hop closes the connection at the same deadline", "equiv")
m("H12b", "hop.go", "\traw.SetDeadline(time.Time{})\n", "")
m("H12c", "hop.go", "return nil, nil, ErrRequest", "return nil, nil, ErrTLS")
m("H12d", "hop.go", "return nil, nil, ErrRequest", "return nil, nil, ErrResponse")
m("H13", "hop.go", "\t\tstop()\n\t\traw.Close()\n\t\treturn nil, nil, failure(setup, parent, err.(*Error))", "\t\tstop()\n\t\treturn nil, nil, failure(setup, parent, err.(*Error))")
m("H14", "hop.go", "\tstop := context.AfterFunc(setup, func() { raw.Close() })\n", "\tstop := func() bool { return true }\n",
  "the AfterFunc is what bounds a stalled handshake or head on a connection that ignores deadlines")
m("H15", "hop.go", "func(late net.Conn) { late.Close() })", "nil)")
m("H16", "hop.go", "br := bufio.NewReaderSize(conn, maxHead)", "br := bufio.NewReaderSize(conn, 4096)")
m("H17", "hop.go", "answers, err := c.lookup(setup, v.Host)\n\tif err != nil {\n\t\treturn nil, nil, failure(setup, parent, err.(*Error))", "answers, err := c.lookup(setup, v.Host)\n\tif err != nil {\n\t\treturn nil, nil, failure(setup, parent, ErrDial)")
m("H18", "hop.go", "\t\treturn nil, ErrResolve\n\t}\n\tout := make", "\t\treturn nil, ErrDial\n\t}\n\tout := make")
m("H19", "hop.go", "\t\treturn nil, ErrDial\n\t}\n\treturn raw, nil", "\t\treturn nil, ErrResolve\n\t}\n\treturn raw, nil")
m("H20", "hop.go", "\t\treturn nil, ErrTLS\n\t}\n\treturn tc, nil", "\t\treturn nil, ErrResponse\n\t}\n\treturn tc, nil")
# ---------------------------------------------------------------- head.go
m("R1a", "head.go", "len(head) > maxHead {", "len(head) >= maxHead {")
m("R1b", "head.go", "maxHead    = 64 << 10", "maxHead    = 64<<10 - 1")
m("R1c", "head.go", "maxHead    = 64 << 10", "maxHead    = 64<<10 + 1")
m("R1d", "head.go", "len(head) > maxHead {", "len(head) > maxHead+1 {")
m("R2a", "head.go", "lines > maxHeaders+1 {", "lines >= maxHeaders+1 {")
m("R2b", "head.go", "lines > maxHeaders+1 {", "lines > maxHeaders+2 {")
m("R2c", "head.go", "maxHeaders = 100", "maxHeaders = 101")
m("R2d", "head.go", "maxHeaders = 100", "maxHeaders = 99")
m("R3a", "head.go", "if len(line) == 2 && line[0] == '\\r' || len(line) == 1 {", "if len(line) == 2 && line[0] == '\\r' {")
m("R3b", "head.go", "if len(line) == 2 && line[0] == '\\r' || len(line) == 1 {", "if len(line) == 2 || len(line) == 1 {",
  "EQUIVALENT: a two-byte non-CRLF line ends the block early, but the same bytes are then an invalid header line and parseHead refuses it either way (ErrResponse)", "equiv")
m("R3c", "head.go", "if len(line) == 2 && line[0] == '\\r' || len(line) == 1 {", "if len(line) == 2 && line[0] == '\\r' || len(line) == 0 {")
m("R4a", "head.go", "if !token(name) {", "if token(name) {")
m("R4b", "head.go", "resp.StatusCode < 200", "resp.StatusCode < 100")
m("R4c", "head.go", 'resp.TransferEncoding[0] == "chunked"', 'resp.TransferEncoding[0] == "identity"')
m("R4d", "head.go", "len(resp.TransferEncoding) > 0 &&", "len(resp.TransferEncoding) > 1 &&")
m("R4e", "head.go", "if err != nil || resp.StatusCode < 200 {", "if err != nil {")
m("R4f", "head.go", "contentLength: resp.ContentLength,", "contentLength: -1,")
m("R4g", "head.go", "status: resp.StatusCode, header: http.Header(header),", "status: resp.StatusCode, header: http.Header(nil),")
m("R4h", "head.go", "body: resp.Body}, nil", "body: bytes.NewReader(nil)}, nil")
m("R4i", "head.go", "if _, err := tp.ReadLine(); err != nil {\n\t\treturn nil, ErrResponse\n\t}", "tp.ReadLine()",
  "EQUIVALENT: a missing status line is refused again by http.ReadResponse, the second parser of the same bytes", "equiv")
for i, ch in enumerate("!#$%&'*+-.^_`|~"):
    old = "!#$%&'*+-.^_`|~"
    m("R5-%d" % i, "head.go", '"' + old + '", c', '"' + old.replace(ch, "", 1) + '", c')
m("R5s", "head.go", 'if s == "" {', "if false {")
m("R5t", "head.go", "case c >= '0' && c <= '9', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':", "case c >= '0' && c < '9', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':")
m("R5u", "head.go", "case c >= '0' && c <= '9', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':", "case c >= '0' && c <= '9', c >= 'a' && c < 'z', c >= 'A' && c <= 'Z':")
m("R5v", "head.go", "case c >= '0' && c <= '9', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':", "case c >= '0' && c <= '9', c >= 'a' && c <= 'z', c >= 'A' && c < 'Z':")
m("R5w", "head.go", "case c < 0x80 && strings.IndexByte(", "case strings.IndexByte(", "a high byte can never equal an ASCII tchar, so dropping the guard changes nothing", "equiv")
m("R6", "head.go", "return nil, ErrResponse\n\t\t}\n\t\tif head = append", "return nil, ErrRead\n\t\t}\n\t\tif head = append")
# ---------------------------------------------------------------- body.go
m("B1a", "body.go", "if b.closed.Load() {", "if false {")
m("B1b", "body.go", "\tb.closed.Store(true)\n", "")
m("B2a", "body.go", "err == io.EOF || err == io.ErrUnexpectedEOF", "err == io.EOF")
m("B2b", "body.go", "err == io.EOF || err == io.ErrUnexpectedEOF", "err == io.ErrUnexpectedEOF")
m("B2c", "body.go", "err == nil || err == io.EOF", "err == io.EOF")
m("B3a", "body.go", "case b.ctx.Err() != nil:", "case false:")
m("B3b", "body.go", "errors.Is(err, os.ErrDeadlineExceeded)", "errors.Is(err, os.ErrDeadlineExceeded) && false")
m("B3c", "body.go", "cause: b.ctx.Err()}", "cause: nil}")
m("B3d", "body.go", "reason: ErrTimeout.reason, cause: os.ErrDeadlineExceeded}", "reason: ErrTimeout.reason, cause: nil}")
m("B3e", "body.go", "\treturn n, ErrRead\n}", "\treturn n, err\n}")
m("B4a", "body.go", "\tb.unhook()\n", "")
m("B4b", "body.go", "\tb.conn.Close()\n\treturn nil", "\treturn nil")
m("B4c", "body.go", "return b.conn.SetReadDeadline(t)", "return nil")
m("B5a", "body.go", "Status: p.status,", "Status: 200,")
m("B5b", "body.go", "ContentLength: p.contentLength,", "ContentLength: 0,")
m("B5c", "body.go", "Chunked: p.chunked,", "Chunked: false,")
m("B5d", "body.go", "Header: p.header,", "Header: nil,")
m("B5e", "body.go", "Redirects: redirects}", "Redirects: 0}")
m("B6", "body.go", "context.AfterFunc(parent, func() { conn.Close() })", "context.AfterFunc(context.Background(), func() { conn.Close() })")
m("B7", "body.go", "b := &body{r: p.body, conn: conn, ctx: parent}", "b := &body{r: p.body, conn: conn, ctx: context.Background()}")
# ---------------------------------------------------------------- errors.go
m("E1a", "errors.go", "return ok && t.reason == e.reason", "return ok || t.reason == e.reason")
m("E1b", "errors.go", "return ok && t.reason == e.reason", "return ok && t.reason != e.reason")
m("E1c", "errors.go", "return ok && t.reason == e.reason", "_ = t\n\treturn ok")
m("E1d", "errors.go", "return ok && t.reason == e.reason", "_, _ = t, ok\n\treturn false")
m("E2z", "errors.go", "func (e *Error) Unwrap() error { return e.cause }", "func (e *Error) Unwrap() error { return nil }")
for name in ["destination", "redirects", "address", "no address", "resolve", "dial", "tls", "request", "response", "read", "timeout", "canceled"]:
    m("E3-" + name.replace(" ", "_"), "errors.go", '{reason: "%s"}' % name, '{reason: "%sx"}' % name)
m("E4", "errors.go", "func (e *Error) Error() string { return e.reason }", "func (e *Error) Error() string { return e.reason + \" \" + fmtCause(e.cause) }\n\nfunc fmtCause(e error) string {\n\tif e == nil {\n\t\treturn \"\"\n\t}\n\treturn e.Error()\n}")


def run(cmd, cwd, timeout):
    try:
        p = subprocess.run(cmd, cwd=cwd, capture_output=True, text=True, timeout=timeout,
                           env={**os.environ, "CGO_ENABLED": "0", "GOFLAGS": "-mod=mod"})
        return p.returncode, (p.stdout + p.stderr)
    except subprocess.TimeoutExpired as e:
        return 124, "TIMEOUT " + str(e.stdout or "")[-300:]


def worker(wid, items):
    root = os.path.join(SCRATCH, "w%d" % wid)
    shutil.rmtree(root, ignore_errors=True)
    os.makedirs(root)
    for entry in ("go.mod", "go.sum", "internal/ssrf", PKG):
        dst = os.path.join(root, entry)
        os.makedirs(os.path.dirname(dst), exist_ok=True)
        (shutil.copytree if os.path.isdir(os.path.join(MOD, entry)) else shutil.copy)(os.path.join(MOD, entry), dst)
    pristine = {}
    results = []
    for (i, f, old, new, note, expected) in items:
        path = os.path.join(root, PKG, f)
        if f not in pristine:
            pristine[f] = open(os.path.join(MOD, PKG, f)).read()
        src = pristine[f]
        res = {"id": i, "file": f, "note": note, "expected": expected}
        if src.count(old) != 1:
            res.update(outcome="BAD-MUTANT", detail="old text occurs %d times" % src.count(old))
            results.append(res)
            continue
        open(path, "w").write(src.replace(old, new))
        rc, out = run(["go", "build", "./" + PKG + "/"], root, 120)
        if rc != 0:
            res.update(outcome="INVALID", detail=out[-300:])
        else:
            rc, out = run(["go", "vet", "./" + PKG + "/"], root, 120)
            if rc != 0:
                res.update(outcome="KILLED-VET", detail=out[-300:])
            else:
                rc, out = run(["go", "test", "-count=1", "-timeout", "100s", "./" + PKG + "/"], root, 150)
                if rc == 0:
                    res.update(outcome="SURVIVED", detail="")
                else:
                    first = [l for l in out.splitlines() if "FAIL" in l or "panic" in l or "TIMEOUT" in l]
                    res.update(outcome="KILLED", detail=(first[0] if first else out[-200:])[:200])
        open(path, "w").write(src)
        results.append(res)
        print(i, res["outcome"], flush=True)
    return results


def main():
    if os.environ.get("ONLY"):
        keep = set(os.environ["ONLY"].split(","))
        M[:] = [x for x in M if x[0] in keep]
    ids = [x[0] for x in M]
    assert len(ids) == len(set(ids)), "duplicate mutant ids"
    shards = [M[w::WORKERS] for w in range(WORKERS)]
    with concurrent.futures.ThreadPoolExecutor(WORKERS) as ex:
        parts = list(ex.map(lambda a: worker(*a), enumerate(shards)))
    results = sorted([r for p in parts for r in p], key=lambda r: ids.index(r["id"]))
    counts = {}
    for r in results:
        counts[r["outcome"]] = counts.get(r["outcome"], 0) + 1
    json.dump({"total": len(results), "counts": counts, "results": results}, open(OUT, "w"), indent=1)
    print(json.dumps(counts))
    bad = [r for r in results if r["outcome"] == "SURVIVED" and r["expected"] != "equiv" or r["outcome"] == "BAD-MUTANT"]
    for r in bad:
        print("UNEXPECTED", r["id"], r["outcome"], r["detail"], r["note"])


main()
