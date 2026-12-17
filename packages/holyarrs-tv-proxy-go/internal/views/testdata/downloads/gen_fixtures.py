"""Live-shape fixtures for the downloads.v2 Go tests, written from the protected Python test support (read only).

Run:  python3 -I -B gen_fixtures.py   (from any directory; writes next to this file)
"""
import json
import os
import sys

sys.dont_write_bytecode = True
HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.abspath(os.path.join(HERE, "..", "..", "..", "..", "..", ".."))
sys.path.insert(0, os.path.join(ROOT, "packages", "holyarrs-tv-proxy"))
sys.path.insert(0, os.path.join(ROOT, "tests", "holyarrs-tv-proxy"))
import downloads_support as s  # noqa: E402


def write(name, value):
    with open(os.path.join(HERE, name), "w", encoding="utf-8") as out:
        json.dump(value, out, ensure_ascii=False, indent=1, sort_keys=True)
        out.write("\n")


for name in ("mixed", "active", "queued", "completed", "failed", "empty"):
    rows = s.scenario(name)
    write("view_%s.json" % name, s.view(rows))
    write("titles_%s.json" % name, s.titles(rows))
write("clients.json", s.clients())
write("clients_zero.json", s.clients(free=(0,)))
