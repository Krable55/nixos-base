# Deployment gate: fails until the encrypted API key exists. Reads no plaintext.
let
  f = builtins.getFlake ("git+file://" + toString ../.);
  c = f.colmenaHive.nodes.pi4.config;
in
# Tracked files only; pi4-tracked-source.sh plants this untracked one.
assert !(builtins.pathExists "${f.outPath}/tests/untracked-sentinel");
# Look inside the flake source: an untracked ciphertext must not pass.
assert builtins.pathExists "${f.outPath}/secrets/pi4/holyarrs-tv/api-key.age";
assert builtins.isString c.system.build.toplevel.drvPath;
true
