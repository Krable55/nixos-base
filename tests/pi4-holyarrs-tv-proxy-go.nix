# Evaluation only: the Go implementation switch and writes.enable for holyarrs-tv-proxy. Never
# contacts the Pi or HolyArrs, builds nothing and reads no secret. Run beside
# pi4-holyarrs-tv-proxy.nix:
#   nix eval --impure --no-write-lock-file --json --file tests/pi4-holyarrs-tv-proxy-go.nix
# The flake sees tracked files only: stage the Go package files before running it.
# The pi4 node deploys Go with writes on (the module's Pi choice); Python stays the option
# default and the rollback.
let
  f = builtins.getFlake ("git+file://" + toString ../.);
  h = f.colmenaHive;
  lib = f.inputs.nixpkgs.lib;
  name = "holyarrs-tv-proxy";
  node = h.nodes.pi4;
  set = attrs: node.extendModules { modules = [ { services.${name} = attrs; } ]; };
  with' = implementation: set { inherit implementation; };
  pi = node.config; # what colmena deploys
  py = (with' "python").config; # the rollback
  go = (set { implementation = "go"; writes.enable = false; }).config; # Go, writes off
  goW = (with' "go").config; # Go with the Pi's writes choice
  back = (set { implementation = "python"; writes.enable = false; }).config;
  pyW = (set { implementation = "python"; writes.enable = true; }).config;
  # Text comparison only: store-path context would make hasInfix refuse the needle.
  has = needle: text: lib.hasInfix (builtins.unsafeDiscardStringContext needle)
    (builtins.unsafeDiscardStringContext text);
  svc = c: c.systemd.services.${name};
  sc = c: (svc c).serviceConfig;
  exec = c: toString (sc c).ExecStart;
  unit = c: c.systemd.units."${name}.service".text;
  # The unit file without its ExecStart line.
  rest = c: lib.concatStringsSep "\n"
    (builtins.filter (l: !(lib.hasPrefix "ExecStart=" l)) (lib.splitString "\n" (unit c)));
  ports = c: i: c.networking.firewall.interfaces.${i}.allowedTCPPorts or [ ];
  pkgNamed = c: n: lib.findFirst (p: (p.name or "") == n) (throw "missing package ${n}")
    c.environment.systemPackages;
  check = c: (pkgNamed c "holyarrs-tv-runtime-check").text;

  # The packages exactly as the module builds them: the flake copy, the Pi's nixpkgs.
  goPkg = node.pkgs.callPackage (f.outPath + "/packages/holyarrs-tv-proxy-go.nix") { };
  pyPkg = node.pkgs.callPackage (f.outPath + "/packages/holyarrs-tv-proxy.nix") { };
  bin = "${goPkg}/bin/holyarrs-tv-proxy-go";
  args = "--upstream http://192.168.50.154:6262 --listen 0.0.0.0 --port 5410"
    + " --allow-host pi4.local:5410 --allow-host 192.168.50.238:5410";
  opt = node.options.services.${name}.implementation;
  wopt = node.options.services.${name}.writes.enable;
  env = c: (svc c).environment;
  invalid = builtins.tryEval (with' "rust").config.services.${name}.implementation;
  srcEntries = builtins.attrNames (builtins.readDir goPkg.src);
  goText = builtins.readFile (f.outPath + "/packages/holyarrs-tv-proxy-go.nix");
  moduleText = builtins.readFile ../modules/pi4-holyarrs-tv-proxy.nix;
  docs = builtins.readFile ../docs/pi4-holyarrs-tv-proxy.md;
  script = builtins.readFile ../tests/pi4-holyarrs-tv-proxy-runtime.sh;
  secretWords = [ "api-key" "hak_" "/run/agenix" "CREDENTIALS_DIRECTORY" "age.secrets" ];
in
# Tracked files only; pi4-tracked-source.sh plants this untracked one.
assert !(builtins.pathExists "${f.outPath}/tests/untracked-sentinel");

# A typed, reversible switch whose option default stays Python; the Pi deploys Go.
assert opt.type.name == "enum";
assert opt.default == "python";
assert pi.services.${name}.implementation == "go";
assert py.services.${name}.implementation == "python";
assert go.services.${name}.implementation == "go";
assert !invalid.success;

# writes.enable: off unless set; the Pi sets it on deliberately, for Go only.
assert wopt.type.name == "bool";
assert wopt.default == false;
assert pi.services.${name}.writes.enable;
assert has "writes.enable = lib.mkDefault true;" moduleText;
assert env pi ? HOLYARRS_TV_WRITES && (env pi).HOLYARRS_TV_WRITES == "1";
assert exec pi == exec go && exec goW == exec go;
assert has "Environment=\"HOLYARRS_TV_WRITES=1\"\n" (unit pi);
# Off, or under Python (which has no write route), nothing is passed.
assert !(env go ? HOLYARRS_TV_WRITES) && !(has "HOLYARRS_TV_WRITES" (unit go));
assert !(env py ? HOLYARRS_TV_WRITES) && !(env pyW ? HOLYARRS_TV_WRITES);
assert unit pyW == unit back;

# Python (default and explicit rollback): the unchanged package and command line.
assert exec py == "${pyPkg.python}/bin/python3 -s -E -B ${pyPkg}/share/${name}/serve.py ${args}";
assert exec back == exec py;
assert unit back == unit py;
assert !(has "holyarrs-tv-proxy-go" (exec py));
assert has "pkgs.callPackage ../packages/holyarrs-tv-proxy.nix { }" moduleText;
assert has "HOLYARRS_TV_IMPL=python" (check py) && has "HOLYARRS_TV_SERVE=" (check py);
assert !(has "holyarrs-tv-proxy-go" (check py));

# Go: the same upstream, listen address, port and allowed hosts; nothing else on the line.
assert exec go == "${bin} ${args}";
assert has "HOLYARRS_TV_IMPL=go" (check go) && has "HOLYARRS_TV_BIN=${bin}" (check go);
assert !(has "HOLYARRS_TV_SERVE=" (check go)) && !(has "python3" (check go));

# Every other unit line, hardening and limit is identical between the two; writes on adds only
# its Environment line.
assert rest go == rest py;
assert lib.remove "Environment=\"HOLYARRS_TV_WRITES=1\"" (lib.splitString "\n" (rest pi))
  == lib.splitString "\n" (rest go);
assert builtins.removeAttrs (sc pi) [ "ExecStart" ] == builtins.removeAttrs (sc py) [ "ExecStart" ];
assert builtins.removeAttrs (sc go) [ "ExecStart" ] == builtins.removeAttrs (sc py) [ "ExecStart" ];
assert (svc go).unitConfig == (svc py).unitConfig;
assert (svc go).wantedBy == (svc py).wantedBy && (svc go).after == (svc py).after;
assert (sc go).LimitCORE == 0 && has "LimitCORE=0\n" (unit go);
assert (sc go).SystemCallErrorNumber == "EPERM" && has "SystemCallErrorNumber=EPERM\n" (unit go);
assert (sc go).MemoryDenyWriteExecute && (sc go).DynamicUser && (sc go).NoNewPrivileges;
assert (sc go).IPAddressAllow == [ "localhost" "192.168.50.0/24" ];
assert has "CapabilityBoundingSet=\n" (unit go);
assert ports go "end0" == ports py "end0" && ports go "wlan0" == ports py "wlan0";
assert builtins.elem 5410 (ports go "end0") && builtins.elem 5410 (ports go "wlan0");
assert go.networking.firewall.allowedTCPPorts == py.networking.firewall.allowedTCPPorts;
assert go.age.secrets.holyarrs-tv-api-key == py.age.secrets.holyarrs-tv-api-key;

# The key arrives only through LoadCredential: never argv, environment or the runtime check.
assert builtins.all (c: (sc c).LoadCredential == "api-key:/run/agenix/holyarrs-tv-api-key"
  && !((sc c) ? Environment) && !((sc c) ? EnvironmentFile)
  && !((svc c).environment ? CREDENTIALS_DIRECTORY)
  && builtins.all (n: !(builtins.match ".*(KEY|TOKEN|SECRET|CREDENTIAL).*" n != null))
    (builtins.attrNames (svc c).environment)
  && builtins.length (lib.filter (l: lib.hasPrefix "LoadCredential=" l) (lib.splitString "\n" (unit c))) == 1)
  [ pi go py ];
assert builtins.all (w: !(has w (exec go)) && !(has w (check go)) && !(has w (check py))
  && !(has w (builtins.toJSON (env pi)))) secretWords;

# The Go package: pure Go, fixed dependency hash, checked, static, aarch64-linux.
assert goPkg.pname == "holyarrs-tv-proxy-go";
assert goPkg.stdenv.hostPlatform.system == "aarch64-linux";
assert builtins.isString goPkg.drvPath;
assert goPkg.CGO_ENABLED == "0";
assert lib.hasPrefix "sha256-" goPkg.vendorHash && goPkg.vendorHash != lib.fakeHash;
assert goPkg.goModules.outputHash == goPkg.vendorHash;
assert goPkg.subPackages == [ "cmd/holyarrs-tv-proxy-go" ];
assert goPkg.meta.mainProgram == "holyarrs-tv-proxy-go";
assert goPkg.doCheck && has "go test" goPkg.checkPhase;
assert goPkg.doInstallCheck && has "statically linked" goPkg.installCheckPhase;
assert has "-s" (toString goPkg.ldflags) && has "-w" (toString goPkg.ldflags);
# Sources only: the Python-oracle tree (difftest) needs a host manifest and stays out of the store.
assert srcEntries == [ "cmd" "go.mod" "go.sum" "internal" ];
assert !(has "../holyarrs-tv-proxy/" goText) && !(has "holyarrs-tv-proxy.nix" goText);

# The switch, writes, the key's full action set, the LAN pairing risk and the rollback are
# documented; the old read-only claims are gone.
assert builtins.all (line: has line docs) [
  "## Go implementation (switch and rollback)"
  "services.holyarrs-tv-proxy.implementation = \"python\";"
  "services.holyarrs-tv-proxy.writes.enable = false;"
  "## Writes (Go only)"
  "every action in the TV write set, Hide included"
  "Any device on the home LAN can pair itself"
  "holyarrs-tv-runtime-check no-key"
];
assert builtins.all (line: !(has line docs)) [
  "The proxy has no write route"
  "Create a **read-only** key"
  "never use an\nadmin key"
  "Read-only proxy so the TV"
];
assert !(has "read-only" (lib.toLower goText)) && !(has "read-only proxy" (lib.toLower moduleText));
assert builtins.all (line: has line script) [
  "HOLYARRS_TV_IMPL"
  "\"$HOLYARRS_TV_BIN\" --upstream http://127.0.0.1:9 --listen 127.0.0.1 --port 0"
];
true
