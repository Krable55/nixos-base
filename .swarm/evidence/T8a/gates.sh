#!/usr/bin/env bash
# T8a gates. Writes .swarm/evidence/T8a/raw/gates/*.txt and steps.txt.
set -u
cd "$(dirname "$0")/../../../packages/holyarrs-tv-proxy-go" || exit 1
R=../../.swarm/evidence/T8a/raw/gates; mkdir -p "$R" "$R/tmp"; : > "$R/steps.txt"
export PYTHON=/nix/store/llk2h8rxqzv7zh53bi413ffibjrxskxw-python3-3.14.6/bin/python3 TMPDIR=$PWD/$R/tmp
step() { n=$1; shift; { echo "\$ $*"; "$@"; echo "rc=$?"; } > "$R/$n.txt" 2>&1; echo "$(tail -1 "$R/$n.txt") $n" >> "$R/steps.txt"; }
step version go version
step focused go test -count=1 -v -run 'TestKnownLength|TestDefaultImageBudget|TestImage|TestJSONIgnoresImageBudget|TestArtwork|FuzzReadBody' ./internal/upstream/ ./internal/server/
step race-upstream go test -race -count=1 ./internal/upstream/
step race-server go test -race -count=1 ./internal/server/
# Same, without the one test the parallel F-T8-03 per-source cap breaks (not T8a scope).
step race-server-skip-foreign go test -race -count=1 -skip '^TestGuardOrder$' ./internal/server/
step fuzz-readbody go test -run '^$' -fuzz '^FuzzReadBody$' -fuzztime 60s ./internal/upstream/
step fuzz-path go test -run '^$' -fuzz '^FuzzPathConfinement$' -fuzztime 30s ./internal/upstream/
step fuzz-base go test -run '^$' -fuzz '^FuzzBaseURL$' -fuzztime 30s ./internal/upstream/
step full-module go test -count=1 ./...
# Same, without tests owned by parallel F-T8-02 (internal/text longtoken) and F-T8-03 work.
step full-module-skip-foreign go test -count=1 -skip '^(TestGuardOrder|TestLongTokenMatchesPythonGoldens|TestLongTokenIsLinear)$' ./...
step vet go vet ./...
step gofmt sh -c 'out=$(gofmt -l .); echo "gofmt -l: [$out]"; [ -z "$out" ]'
step cgo0-build sh -c 'CGO_ENABLED=0 go build ./...'
step static-arm64 sh -c 'CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o "$TMPDIR/hl-arm64" ./cmd/holyarrs-tv-proxy-go && file "$TMPDIR/hl-arm64" && file "$TMPDIR/hl-arm64" | grep -q "ARM aarch64.*statically linked"; rc=$?; rm -f "$TMPDIR/hl-arm64"; exit $rc'
rmdir "$R/tmp" 2>/dev/null
echo ALLDONE >> "$R/steps.txt"
