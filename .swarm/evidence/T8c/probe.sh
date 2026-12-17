#!/usr/bin/env bash
# T8c adversarial raw TCP probe against the static binary (dual-stack bind), plus process cleanup.
set -u
here=$(cd "$(dirname "$0")" && pwd); cd "$here/../../../packages/holyarrs-tv-proxy-go" || exit 1
S=$(mktemp -d); trap 'rm -rf "$S"' EXIT
out=$here/raw/probe.txt; : > "$out"
CGO_ENABLED=0 go build -trimpath -o "$S/hap" ./cmd/holyarrs-tv-proxy-go || { echo build-failed >> "$out"; exit 1; }
mkdir "$S/cred" && printf 'synthetic-t8c-key' > "$S/cred/api-key"
port=18761
env -i CREDENTIALS_DIRECTORY="$S/cred" "$S/hap" --upstream http://127.0.0.1:18760 --listen 127.0.0.1 --port $port 2> "$S/stderr" &
pid=$!
for i in $(seq 50); do nc -z 127.0.0.1 $port 2>/dev/null && break; sleep 0.1; done
python3 -I -B "$here/tools/p_cap_sources.py" $port >> "$out" 2>&1
kill -TERM $pid; wait $pid; echo "exit=$?" >> "$out"
kill -0 $pid 2>/dev/null && echo "pid $pid STILL RUNNING" >> "$out" || echo "pid $pid gone" >> "$out"
echo "--- stderr" >> "$out"; cat "$S/stderr" >> "$out"
