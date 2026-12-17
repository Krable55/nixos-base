"""Argv oracle: run serve.main's real parser (read-only import of the Python package) on each argv.

Usage: python3 -I -B argv_oracle.py PYTHON_PACKAGE_DIR < cases.json > results.json
cases.json is a JSON list of argv lists. Each result is
{"code": 0|2|null, "stdout": str, "stderr": str, "upstream", "listen", "port", "hosts"};
code null means the parser accepted the argv and serve.main reached make_server.
Nothing binds: make_server, logging and serve are replaced before any case runs.
"""
import io
import json
import logging
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, sys.argv[1])
sys.argv[0] = "holyarrs-tv-proxy-go"  # argparse's prog, as the Go binary prints it

import proxy  # noqa: E402
import serve  # noqa: E402


class FakeServer:
    def __init__(self, address, upstream):
        self.address, self.upstream, self.hosts = address, upstream, None
        self.server_address = address

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False

    @property
    def allowed_hosts(self):
        return self

    def update(self, hosts):
        self.hosts = list(hosts)


def main():
    cases = json.load(sys.stdin)
    made = []

    def make_server(address, upstream, **_):
        made.append(FakeServer(address, upstream))
        return made[-1]

    serve.proxy.make_server = make_server
    proxy.LOG.info = lambda *a, **k: None
    logging.basicConfig = lambda *a, **k: None
    real_out, real_err = sys.stdout, sys.stderr
    results = []
    for argv in cases:
        made.clear()
        out, err = io.StringIO(), io.StringIO()
        sys.stdout, sys.stderr = out, err
        code = None
        try:
            serve.main(argv, environ={}, serve=lambda s: None)
        except SystemExit as e:
            code = e.code
        finally:
            sys.stdout, sys.stderr = real_out, real_err
        r = {"code": code, "stdout": out.getvalue(), "stderr": err.getvalue()}
        if code is None:
            s = made[0]
            r.update(upstream=s.upstream, listen=s.address[0], port=s.address[1], hosts=s.hosts)
        results.append(r)
    json.dump(results, real_out)


main()
