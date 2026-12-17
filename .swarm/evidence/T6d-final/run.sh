. /Users/kyle/Desktop/nixos-base/.swarm/evidence/T6d-final/env.sh
R=$TF/raw; S=$R/steps.txt; : > $S
step(){ n=$1; shift; "$@" > $R/$n.txt 2>&1; echo "rc=$? $n" >> $S; }
step replay-crasher go test -count=1 -v -run 'FuzzBnewPopularPlain/eda1660dae78302c' ./internal/views
grep views ../../../.swarm/evidence/T6d/raw/fuzz-targets.txt >/dev/null
: > $R/fuzz-summary.txt
grep '^internal/views ' $TF/../T6d/raw/fuzz-targets.txt | while read pkg tgt; do
  go test -run '^$' -fuzz "^${tgt}\$" -fuzztime 20s -parallel 4 ./$pkg > $R/fuzz-$tgt.txt 2>&1
  echo "rc=$? $tgt $(grep -o 'execs: [0-9]*' $R/fuzz-$tgt.txt | tail -1)" >> $R/fuzz-summary.txt
done
for i in 1 2; do
  go test -run '^$' -fuzz '^FuzzPreviewBody$' -fuzztime 20s -parallel 4 ./internal/media/relay > $R/fuzz-iso-FuzzPreviewBody-$i.txt 2>&1; echo "rc=$? iso FuzzPreviewBody $i" >> $R/fuzz-summary.txt
  go test -run '^$' -fuzz '^FuzzViews$' -fuzztime 20s -parallel 4 ./internal/views > $R/fuzz-iso-FuzzViews-$i.txt 2>&1; echo "rc=$? iso FuzzViews $i" >> $R/fuzz-summary.txt
done
step full-module go test -count=1 ./...
for s in 20261204 7 424242 99991; do DIFFTEST_SEEDS=$s step t6c-seed-$s go test -count=1 -v -run 'TestDifferential' ./difftest; done
step vet go vet ./...
step gofmt sh -c 'gofmt -l .; echo gofmt-done'
step build sh -c 'CGO_ENABLED=0 go build ./... && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o $TMPDIR/hl-arm64 ./cmd/holyarrs-tv-proxy-go && file $TMPDIR/hl-arm64 && rm -f $TMPDIR/hl-arm64'
step race-views go test -race -count=3 -timeout 1500s -run 'Popular|Control' ./internal/views
step race-conc go test -race -count=2 -timeout 1500s ./internal/cache ./internal/catalog ./internal/media/token ./internal/media/transport ./internal/media/source ./internal/media/stream ./internal/media/relay ./internal/server ./cmd/holyarrs-tv-proxy-go
step race-difftest go test -race -count=1 -timeout 1500s ./difftest
echo ALLDONE >> $S
