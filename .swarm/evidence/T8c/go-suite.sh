#!/usr/bin/env bash
# T8c: focused race x20, server (+race), cmd, difftest, full module with the pinned Python oracle, static gates. Writes raw/go/*.
set -u
cd "$(dirname "$0")/../../../packages/holyarrs-tv-proxy-go" || exit 1
R=../../.swarm/evidence/T8c/raw/go; mkdir -p "$R" "$R/tmp"; : > "$R/steps.txt"
export PYTHON=/nix/store/llk2h8rxqzv7zh53bi413ffibjrxskxw-python3-3.14.6/bin/python3 TMPDIR=$PWD/$R/tmp
step() { n=$1; shift; { echo "\$ $*"; "$@"; echo "rc=$?"; } > "$R/$n.txt" 2>&1; echo "$(tail -1 "$R/$n.txt") $n" >> "$R/steps.txt"; }
step version go version
step race-cap go test -race -count=20 -timeout 600s -run 'PerSourceCap|ConnectionCap' ./internal/server/
step server go test -count=1 ./internal/server/
step server-race go test -race -count=1 -timeout 900s ./internal/server/
step cmd go test -count=1 ./cmd/...
step difftest go test -count=1 ./difftest/...
step full-module go test -count=1 ./...
step vet go vet ./...
step gofmt sh -c 'out=$(gofmt -l .); echo "gofmt -l: [$out]"; [ -z "$out" ]'
step cgo0-build sh -c 'CGO_ENABLED=0 go build ./...'
step static-arm64 sh -c 'CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o "$TMPDIR/hl-arm64" ./cmd/holyarrs-tv-proxy-go && file "$TMPDIR/hl-arm64" && file "$TMPDIR/hl-arm64" | grep -q "ARM aarch64.*statically linked" && go version -m "$TMPDIR/hl-arm64" | grep -E "CGO_ENABLED|GOARCH|GOOS|golang.org/x/text"; rc=$?; rm -f "$TMPDIR/hl-arm64"; exit $rc'
rmdir "$R/tmp" 2>/dev/null
echo "strays: $(pgrep -fl '\.test' | grep -c holyarrs || true)" >> "$R/steps.txt"
echo ALLDONE >> "$R/steps.txt"
