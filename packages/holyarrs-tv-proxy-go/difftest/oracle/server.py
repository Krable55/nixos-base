"""Whole-handler Python oracle for difftest: serves the UNCHANGED packages/holyarrs-tv-proxy
make_server (Handler, Catalog partitions, Tokens, Relay, HlsRelay) on 127.0.0.1:0, one server per
scenario, driven by a line-JSON control channel on stdin. Stdlib only. No file is written and no
module source is changed: the oracle passes make_server's own injection points (environ, now,
clock, resolve, connect) and nothing else.

Injected:
  now()    = EPOCH + offset                                  wall clock, frozen, moved by "advance"
  clock()  = MONO0 + offset                                  monotonic, frozen, moved by "advance"
  resolve  = one public address for a googlevideo.com name (the fake googlevideo is on loopback)
  connect  = TCP to the fake googlevideo on 127.0.0.1, TLS verified for the name against --ca
Request deadlines inside proxy.py read time.monotonic() directly and stay real.

usage: python3 -I -B -s server.py --pkg DIR --keydir DIR --ca FILE --gv-port N
control (one JSON object per line, one JSON answer per line):
  {"op":"new","upstream":URL,"allow":[...]}  -> {"id":N,"port":P}
  {"op":"advance","id":N,"seconds":S}        -> {"ok":true}
  {"op":"settle","id":N}                      -> {"ok":true}   (no catalog flight left, bounded)
  {"op":"logs"}                               -> {"lines":[...]} (and cleared)
  {"op":"close","id":N}                       -> {"ok":true}
  {"op":"quit"}                               -> {"ok":true}, then exit
"""
import argparse
import json
import logging
import socket
import ssl
import sys
import threading
import time

EPOCH = 1893456000.0  # 2030-01-01T00:00:00Z, the Go side's epoch too
MONO0 = 3600.0
PUBLIC = "142.250.80.46"


class Rec(logging.Handler):
    def __init__(self):
        super().__init__()
        self.mu = threading.Lock()
        self.lines = []

    def emit(self, record):
        with self.mu:
            self.lines.append("%s %s" % (record.levelname, record.getMessage()))

    def take(self):
        with self.mu:
            out, self.lines = self.lines, []
        return out


class Clock:
    def __init__(self):
        self.offset = 0.0
        self.lock = threading.Lock()

    def now(self):
        with self.lock:
            return EPOCH + self.offset

    def mono(self):
        with self.lock:
            return MONO0 + self.offset

    def advance(self, seconds):
        with self.lock:
            self.offset += seconds


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--pkg", required=True)
    parser.add_argument("--keydir", required=True)
    parser.add_argument("--ca", required=True)
    parser.add_argument("--gv-port", type=int, required=True)
    args = parser.parse_args()
    sys.path.insert(0, args.pkg)
    import proxy  # noqa: E402  the unchanged oracle

    rec = Rec()
    logger = logging.getLogger("holyarrs-tv-proxy")
    logger.addHandler(rec)
    logger.setLevel(logging.INFO)
    logger.propagate = False

    context = ssl.create_default_context(cafile=args.ca)

    def resolve(host):
        return [PUBLIC] if host.endswith(".googlevideo.com") else []

    def connect(address, host, timeout):
        sock = socket.create_connection(("127.0.0.1", args.gv_port), timeout=timeout)
        try:
            return context.wrap_socket(sock, server_hostname=host)
        except BaseException:
            sock.close()
            raise

    servers = {}
    out = sys.stdout

    def answer(value):
        out.write(json.dumps(value) + "\n")
        out.flush()

    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        msg = json.loads(line)
        op = msg["op"]
        if op == "new":
            clock = Clock()
            server = proxy.make_server(("127.0.0.1", 0), msg["upstream"],
                                       environ={"CREDENTIALS_DIRECTORY": args.keydir},
                                       now=clock.now, clock=clock.mono, resolve=resolve, connect=connect)
            server.allowed_hosts.update(msg.get("allow", []))
            server.daemon_threads = True
            thread = threading.Thread(target=server.serve_forever, kwargs={"poll_interval": 0.05}, daemon=True)
            thread.start()
            ident = len(servers) + 1
            servers[ident] = (server, clock, thread)
            answer({"id": ident, "port": server.server_address[1]})
        elif op == "advance":
            servers[msg["id"]][1].advance(float(msg["seconds"]))
            answer({"ok": True})
        elif op == "settle":
            server = servers[msg["id"]][0]
            catalogs = [server.catalog, server.browses, server.searches, server.shelves, server.pages,
                        server.downloads_live, server.downloads_slow]
            limit = time.monotonic() + 70
            while any(c.flights for c in catalogs) and time.monotonic() < limit:
                time.sleep(0.005)
            answer({"ok": not any(c.flights for c in catalogs)})
        elif op == "logs":
            answer({"lines": rec.take()})
        elif op == "close":
            server, _, thread = servers.pop(msg["id"])
            server.shutdown()
            server.server_close()
            thread.join(5)
            answer({"ok": True})
        elif op == "quit":
            for server, _, thread in servers.values():
                server.shutdown()
                server.server_close()
                thread.join(5)
            answer({"ok": True})
            return 0
        else:
            answer({"error": "unknown op"})
    return 0


if __name__ == "__main__":
    sys.exit(main())
