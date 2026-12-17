"""T8c raw-TCP probe against the built binary (tcp4 only, so one real source: 127.0.0.1).

Usage: python3 -I -B p_cap_sources.py PORT
The two-source property (a second host is served at once) is covered in-package by
TestPerSourceCapRawTCPHealth on a dual-stack listener; this probe checks the binary's
over-cap closing, that the cap frees on close, and survival under reconnect churn.
"""
import socket, sys, threading, time

PORT = int(sys.argv[1])
REQ = b"GET /healthz HTTP/1.1\r\nHost: 127.0.0.1:%d\r\nConnection: close\r\n\r\n" % PORT


def health():
    t0 = time.time()
    s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    s.settimeout(30)
    try:
        s.connect(("127.0.0.1", PORT))
        tc = time.time() - t0
        s.sendall(REQ)
        data = b""
        while True:
            c = s.recv(4096)
            if not c:
                break
            data += c
    except OSError as e:
        return "error %s" % type(e).__name__, time.time() - t0, None
    finally:
        s.close()
    return (data.split(b"\r\n")[0].decode() or "closed-without-reply"), time.time() - t0, tc


def server_closed(s):
    s.settimeout(0.02)
    try:
        return s.recv(1) == b""
    except socket.timeout:
        return False
    except OSError:
        return True


for n in (16, 64, 200):
    held = [socket.create_connection(("127.0.0.1", PORT), timeout=30) for _ in range(n)]
    time.sleep(0.4)
    closed = sum(server_closed(s) for s in held)
    line_full, w_full, _ = health()   # same source, every slot of its share in use
    survivors = [s for s in held if not server_closed(s)]
    for s in held:
        s.close()
    time.sleep(0.3)
    line, w, tc = health()
    print("idle_from_127=%d server_closed=%d still_held=%d | healthz while held=%r | after release=%r total %.3fs connect %.3fs"
          % (n, closed, len(survivors), line_full, line, w, tc or -1))

# Renewal churn: reconnect as fast as possible for 3 s, holding up to 64 at a time.
stop = time.time() + 3
churn = [0, 0]
pool = []
while time.time() < stop:
    try:
        pool.append(socket.create_connection(("127.0.0.1", PORT), timeout=5))
        churn[0] += 1
    except OSError:
        churn[1] += 1
    if len(pool) > 64:
        pool.pop(0).close()
for s in pool:
    s.close()
print("churn: connects=%d connect_errors=%d" % tuple(churn))
for i in range(6):
    time.sleep(1)
    line, w, tc = health()
    print("after churn +%ds: %r total %.3fs connect %s" % (i + 1, line, w, "%.3fs" % tc if tc is not None else "-"))
