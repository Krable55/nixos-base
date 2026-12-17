. /Users/kyle/Desktop/nixos-base/.swarm/evidence/T6d/env.sh
R=$T6D/raw
run(){ n=$1; shift; echo "=== $n: go test -race $*"; go test -race -timeout 1500s "$@" > $R/race-$n.txt 2>&1; echo "rc=$? $n"; }
run A-pure -count=2 ./internal/route ./internal/text ./internal/contract ./internal/hls ./internal/ssrf ./internal/ratelimit ./internal/upstream ./internal/views
run B-cache-catalog -count=3 ./internal/cache ./internal/catalog
run C-media -count=3 ./internal/media/token ./internal/media/transport ./internal/media/source ./internal/media/stream
run D-relay -count=3 ./internal/media/relay
run E-server -count=3 ./internal/server
run F-cmd -count=2 ./cmd/holyarrs-tv-proxy-go
run G-difftest -count=1 ./difftest
echo ALLDONE
