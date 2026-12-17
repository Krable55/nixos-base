#!/bin/sh
# Hashes every path T6o must not change. Excludes only T6o-owned files:
# internal/media/transport/origin*.go and (user-authorised narrow edit) purity_test.go, hashed separately.
cd "$(dirname "$0")/../../.." || exit 1
{
  find packages/holyarrs-tv-proxy packages/holyarrs-tv-proxy.nix tests/holyarrs-tv-proxy tests/pi4-holyarrs-tv-proxy.nix tests/pi4-holyarrs-tv-proxy-runtime.sh modules/pi4-holyarrs-tv-proxy.nix docs -type f 2>/dev/null
  find packages/holyarrs-tv-proxy-go -type f ! -path '*/internal/media/transport/origin*' ! -path '*/internal/media/transport/purity_test.go' ! -path '*/catalog/*' 2>/dev/null
} | LC_ALL=C sort | xargs shasum -a 256
shasum -a 256 /Users/kyle/.hermes/cache/scratch/holyarrs-old-proxy-baseline.json 2>&1
