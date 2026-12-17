#!/usr/bin/env bash
# T7: run Nix evaluation gates with ONLY the files the flake needs temporarily staged.
# Git flakes read tracked files only. Untracked inputs needed by the evaluation:
#   T7/Go:    packages/holyarrs-tv-proxy-go.nix, packages/holyarrs-tv-proxy-go/**
#   Python package (read-only, untracked by an earlier task): packages/holyarrs-tv-proxy/{downloads,title}.py
# The exact pre-existing index is copied first and restored on every exit path; its sha256 is checked.
#   staged-eval.sh OUTDIR CMD...    (CMD runs from the repository root with $OUT set)
set -u
cd "$(dirname "$0")/../../.." || exit 1
OUT=$1; shift
mkdir -p "$OUT"
backup=$(mktemp -d)
cp -p .git/index "$backup/index"
before=$(shasum -a 256 < .git/index | cut -d' ' -f1)
git status --porcelain=v1 > "$backup/status"
restore() {
  cp -p "$backup/index" .git/index
  after=$(shasum -a 256 < .git/index | cut -d' ' -f1)
  git status --porcelain=v1 > "$backup/status-after"
  if [ "$before" = "$after" ] && cmp -s "$backup/status" "$backup/status-after"; then
    echo "index restored: sha256 $after, status identical" | tee -a "$OUT/index-restore.txt"
  else
    echo "INDEX RESTORE MISMATCH before=$before after=$after" | tee -a "$OUT/index-restore.txt"
  fi
  rm -rf "$backup"
}
trap restore EXIT
trap 'exit 130' INT TERM
echo "index before: sha256 $before" | tee -a "$OUT/index-restore.txt"
git add -- packages/holyarrs-tv-proxy-go.nix packages/holyarrs-tv-proxy-go \
  packages/holyarrs-tv-proxy/downloads.py packages/holyarrs-tv-proxy/title.py
git diff --cached --name-only --diff-filter=A | grep -c '' | sed 's/^/files staged-as-added (incl. pre-existing newpop + tests): /' | tee -a "$OUT/index-restore.txt"
export OUT
"$@"
