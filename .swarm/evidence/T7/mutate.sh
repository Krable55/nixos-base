#!/usr/bin/env bash
# Mutation checks for tests/pi4-holyarrs-tv-proxy-go.nix; run through staged-eval.sh ($OUT set).
# Each mutation edits one T7 file, runs the Go gate, and restores the file byte for byte.
set -u
M=$OUT/mutations.txt; : > "$M"
mutate() { id=$1 file=$2 old=$3 new=$4
  cp -p "$file" "$OUT/orig"
  python3 -I -c 'import sys; p,o,n=sys.argv[1:4]; s=open(p).read(); assert s.count(o)==1, o; open(p,"w").write(s.replace(o,n))' "$file" "$old" "$new" || { echo "$id SETUP-FAILED" >> "$M"; return; }
  nix eval --impure --no-write-lock-file --json --file tests/pi4-holyarrs-tv-proxy-go.nix > "$OUT/$id.txt" 2>&1; rc=$?
  cp -p "$OUT/orig" "$file"; rm -f "$OUT/orig"
  why=$(grep -oE "assertion '.{0,110}" "$OUT/$id.txt" | head -1)
  if [ "$rc" -ne 0 ]; then echo "$id KILLED rc=$rc $why" >> "$M"; else echo "$id SURVIVED" >> "$M"; fi
}
mod=modules/pi4-holyarrs-tv-proxy.nix pkg=packages/holyarrs-tv-proxy-go.nix
mutate M1-default-go "$mod" 'default = "python";' 'default = "go";'
mutate M2-go-hardening-drift "$mod" 'LimitCORE = 0;' 'LimitCORE = if implementation == "go" then 1 else 0;'
mutate M3-key-in-argv "$mod" 'go = goBin;' 'go = "${goBin} --key-file ${keyFile}";'
mutate M4-cgo-on "$pkg" 'env.CGO_ENABLED = "0";' 'env.CGO_ENABLED = "1";'
mutate M5-no-checkphase "$pkg" 'doCheck = true;' 'doCheck = false;'
mutate M6-go-arg-drift "$mod" 'go = goBin;' 'go = "${goBin} --port 5411";'
mutate M7-check-runs-python "$mod" 'export HOLYARRS_TV_BIN=${goBin}' 'export HOLYARRS_TV_SERVE=${source}/serve.py'
mutate M8-difftest-in-store "$pkg" './holyarrs-tv-proxy-go/internal' './holyarrs-tv-proxy-go/internal ./holyarrs-tv-proxy-go/difftest'
cat "$M"
