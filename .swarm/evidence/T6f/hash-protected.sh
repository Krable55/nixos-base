#!/bin/sh
# Protected paths for T6f: everything outside internal/server/**, internal/media/relay/** and difftest/**.
cd "$(dirname "$0")/../../.." || exit 1
{
  find packages/holyarrs-tv-proxy tests/holyarrs-tv-proxy -type f -not -path '*/__pycache__/*'
  ls packages/holyarrs-tv-proxy.nix tests/pi4-holyarrs-tv-proxy.nix tests/pi4-holyarrs-tv-proxy-runtime.sh modules/pi4-holyarrs-tv-proxy.nix docs/pi4-holyarrs-tv-proxy.md 2>/dev/null
  find packages/holyarrs-tv-proxy-go -type f -not -path '*/difftest/*' -not -path '*/internal/server/*' -not -path '*/internal/media/relay/*'
} | LC_ALL=C sort | xargs shasum -a 256
shasum -a 256 "$HOME/.hermes/cache/scratch/holyarrs-old-proxy-baseline.json"
