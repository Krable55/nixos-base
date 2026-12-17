"""Compare the protected Python tree with the baseline manifest (path -> sha256). Read only."""
import hashlib, json, os, sys
ROOT = sys.argv[1]
m = json.load(open("/Users/kyle/.hermes/cache/scratch/holyarrs-old-proxy-baseline.json"))
bad = []
for path, want in m.items():
    want = want if isinstance(want, str) else want.get("sha256")
    full = os.path.join(ROOT, path)
    got = hashlib.sha256(open(full, "rb").read()).hexdigest() if os.path.exists(full) else None
    if got != want:
        bad.append(path)
seen = set()
for top in ("packages/holyarrs-tv-proxy", "tests/holyarrs-tv-proxy"):
    for d, _, fs in os.walk(os.path.join(ROOT, top)):
        for f in fs:
            seen.add(os.path.relpath(os.path.join(d, f), ROOT))
seen.add("packages/holyarrs-tv-proxy.nix")
extra = sorted(seen - set(m))
print("manifest files:", len(m), "mismatched:", len(bad), bad[:10], "extra files:", len(extra), extra[:10])
