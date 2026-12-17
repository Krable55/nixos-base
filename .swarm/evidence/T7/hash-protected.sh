#!/usr/bin/env bash
# Hashes protected paths (read-only) and checks the frozen 73-file baseline manifest.
cd "$(dirname "$0")/../../.." || exit 1
find packages/holyarrs-tv-proxy packages/holyarrs-tv-proxy.nix tests/holyarrs-tv-proxy -type f ! -path '*/__pycache__/*' -print0 | sort -z | xargs -0 shasum -a 256
m=$HOME/.hermes/cache/scratch/holyarrs-old-proxy-baseline.json
echo "manifest $(shasum -a 256 < "$m" | cut -d' ' -f1)"
python3 -I -c '
import hashlib, json, sys
files = json.load(open(sys.argv[1]))
bad = [r for r, h in files.items() if hashlib.sha256(open(r, "rb").read()).hexdigest() != h]
print("baseline files", len(files), "changed", len(bad), bad)' "$m"
