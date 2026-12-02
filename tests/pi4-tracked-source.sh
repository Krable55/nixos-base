#!/usr/bin/env bash
# Runs the proxy, deploy and Couch gates with an untracked file planted in the checkout.
# Each gate fails if that file reaches the flake source.
set -eu
cd "$(dirname "$0")/.."
sentinel=tests/untracked-sentinel
if [ -e "$sentinel" ] || [ -L "$sentinel" ]; then echo "FAIL $sentinel already exists" >&2; exit 1; fi
trap 'rm -f "$sentinel"' EXIT
echo "Not a secret. Planted by pi4-tracked-source.sh." > "$sentinel"
if [ "$(git ls-files --others --exclude-standard -- "$sentinel")" != "$sentinel" ]; then
  echo "FAIL $sentinel is not an untracked file" >&2
  exit 1
fi
for gate in pi4-holyarrs-tv-proxy pi4-holyarrs-tv-proxy-deploy pi4-couch-tv; do
  echo "== $gate"
  nix eval --impure --no-write-lock-file --json --file "tests/$gate.nix"
  echo
done
echo "PASS untracked sentinel excluded"
