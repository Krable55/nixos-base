#!/usr/bin/env bash
# Local gate: the Pi runtime check validates either implementation in its keyless mode.
# Builds the Go CLI for this host into a temporary directory, runs no-key against Go and
# against the unchanged Python serve.py, and checks that an unknown implementation is refused.
# Reads no secret, binds loopback only, and leaves no process or file behind.
#   PYTHON=/path/to/python3 tests/pi4-holyarrs-tv-proxy-go-runtime.sh
set -u
cd "$(dirname "$0")/.." || exit 1
check=tests/pi4-holyarrs-tv-proxy-runtime.sh
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
failed=0

( cd packages/holyarrs-tv-proxy-go && CGO_ENABLED=0 go build -trimpath -o "$work/holyarrs-tv-proxy-go" ./cmd/holyarrs-tv-proxy-go ) \
  || { echo "FAIL go build"; exit 1; }

echo "== go"
env -u HOLYARRS_TV_SERVE HOLYARRS_TV_IMPL=go HOLYARRS_TV_BIN="$work/holyarrs-tv-proxy-go" \
  bash "$check" no-key || failed=1

echo "== python"
env -u HOLYARRS_TV_BIN HOLYARRS_TV_IMPL=python HOLYARRS_TV_SERVE="$PWD/packages/holyarrs-tv-proxy/serve.py" \
  PYTHON="${PYTHON:-python3}" bash "$check" no-key || failed=1

echo "== unknown implementation"
env HOLYARRS_TV_IMPL=rust bash "$check" no-key > "$work/out" 2>&1
rc=$?
if [ "$rc" -eq 2 ]; then echo "ok   refused (2)"; else echo "FAIL unknown implementation: rc $rc"; failed=1; fi

echo "== go without a binary"
env -u HOLYARRS_TV_BIN HOLYARRS_TV_IMPL=go bash "$check" no-key > "$work/out" 2>&1
rc=$?
if [ "$rc" -ne 0 ]; then echo "ok   refused ($rc)"; else echo "FAIL go without a binary passed"; failed=1; fi

[ "$failed" -eq 0 ] || { echo "FAIL"; exit 1; }
echo "PASS go and python"
