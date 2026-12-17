#!/usr/bin/env bash
# T7 evaluation gates; run through staged-eval.sh, which sets $OUT. Builds nothing for aarch64-linux.
set -u
step() { n=$1; shift; { echo "\$ $*"; "$@"; echo "rc=$?"; } > "$OUT/$n.txt" 2>&1; echo "$(tail -1 "$OUT/$n.txt") $n" | tee -a "$OUT/steps.txt"; }
q() { echo "let n = (builtins.getFlake \"git+file://$PWD\").colmenaHive.nodes.pi4; c = n.config; $1"; }
S=$(mktemp -d)
# Python default before (original module from HEAD) and after (T7 module): unit, serviceConfig, firewall.
P='in { unit = c.systemd.units."holyarrs-tv-proxy.service".text; sc = c.systemd.services.holyarrs-tv-proxy.serviceConfig; fw = c.networking.firewall.interfaces; check = (builtins.head (builtins.filter (p: (p.name or "") == "holyarrs-tv-runtime-check") c.environment.systemPackages)).text; }'
nix eval --impure --json --expr "$(q "$P")" > "$S/after.json" 2> "$OUT/py-after.err"
cp modules/pi4-holyarrs-tv-proxy.nix "$S/module"
git show HEAD:modules/pi4-holyarrs-tv-proxy.nix > modules/pi4-holyarrs-tv-proxy.nix
nix eval --impure --json --expr "$(q "$P")" > "$S/before.json" 2> "$OUT/py-before.err"
cp "$S/module" modules/pi4-holyarrs-tv-proxy.nix
cmp -s "$S/module" modules/pi4-holyarrs-tv-proxy.nix || echo "MODULE NOT RESTORED" | tee -a "$OUT/steps.txt"
python3 -I - "$S/before.json" "$S/after.json" > "$OUT/python-default-compare.txt" <<'PY'
import json, sys
b, a = (json.load(open(p)) for p in sys.argv[1:3])
print("bytes", [len(json.dumps(x)) for x in (b, a)])
for k in ("unit", "sc", "fw"):
    print(k, "IDENTICAL" if b[k] == a[k] else "DIFFERENT")
bl, al = b["check"].splitlines(), a["check"].splitlines()
print("runtime-check removed:", [l for l in bl if l not in al])
print("runtime-check added:", [l for l in al if l not in bl])
PY
cat "$OUT/python-default-compare.txt" | tee -a "$OUT/steps.txt"
step existing-proxy-gate nix eval --impure --no-write-lock-file --json --file tests/pi4-holyarrs-tv-proxy.nix
step go-gate nix eval --impure --no-write-lock-file --json --file tests/pi4-holyarrs-tv-proxy-go.nix
D='go = (n.extendModules { modules = [ { services.holyarrs-tv-proxy.implementation = "go"; } ]; }).config;
  g = n.pkgs.callPackage ((builtins.getFlake "git+file://'$PWD'").outPath + "/packages/holyarrs-tv-proxy-go.nix") { };
in { goPkg = g.drvPath; goPkgOut = g.outPath; goModules = g.goModules.drvPath; system = g.system;
     go = g.go.version; vendorHash = g.vendorHash; pyToplevel = c.system.build.toplevel.drvPath;
     goToplevel = go.system.build.toplevel.drvPath; goExec = go.systemd.services.holyarrs-tv-proxy.serviceConfig.ExecStart; }'
step aarch64-drv nix eval --impure --json --expr "$(q "$D")"
step tracked-source tests/pi4-tracked-source.sh
rm -rf "$S"
