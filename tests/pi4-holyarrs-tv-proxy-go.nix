# Evaluation only: the Go-only holyarrs-tv-proxy deployment and writes.enable. Never contacts the
# Pi or HolyArrs, builds nothing and reads no secret. Passes before the ciphertext exists;
# pi4-holyarrs-tv-proxy-deploy.nix needs it.
#   nix eval --impure --no-write-lock-file --json --file tests/pi4-holyarrs-tv-proxy-go.nix
# The flake sees tracked files only: stage the Go package files before running it.
# The pi4 node deploys Go with writes on (the module's Pi choice). There is no implementation
# switch and no Python rollback.
let
  f = builtins.getFlake ("git+file://" + toString ../.);
  h = f.colmenaHive;
  lib = f.inputs.nixpkgs.lib;
  name = "holyarrs-tv-proxy";
  secret = "holyarrs-tv-api-key";
  node = h.nodes.pi4;
  set = attrs: node.extendModules { modules = [ { services.${name} = attrs; } ]; };
  pi = node.config; # what colmena deploys: writes on
  off = (set { writes.enable = false; }).config; # writes off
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
  names = c: map (p: p.pname or p.name or "") c.environment.systemPackages;
  pkgNamed = c: n: lib.findFirst (p: (p.name or "") == n) (throw "missing package ${n}")
    c.environment.systemPackages;
  check = c: (pkgNamed c "holyarrs-tv-runtime-check").text;
  env = c: (svc c).environment;
  # A host or image that must not know about this service at all.
  absent = c:
    !(c.systemd.services ? ${name})
    && !((c.age.secrets or { }) ? ${secret})
    && !(builtins.any (has name) c.systemd.tmpfiles.rules)
    && !(builtins.any (n: n == "holyarrs-tv-runtime-check") (names c))
    && !(builtins.elem 5410 c.networking.firewall.allowedTCPPorts)
    && builtins.all (i: !(builtins.elem 5410 (ports c i)))
      (builtins.attrNames c.networking.firewall.interfaces);

  # The package exactly as the module builds it: the flake copy, the Pi's nixpkgs.
  goPkg = node.pkgs.callPackage (f.outPath + "/packages/holyarrs-tv-proxy-go.nix") { };
  bin = "${goPkg}/bin/holyarrs-tv-proxy-go";
  args = "--upstream http://192.168.50.154:6262 --listen 0.0.0.0 --port 5410"
    + " --allow-host pi4.local:5410 --allow-host 192.168.50.238:5410";
  opts = node.options.services.${name};
  wopt = opts.writes.enable;
  # The removed switch: setting it is now an undefined-option error.
  removed = builtins.tryEval
    (exec (set { implementation = "python"; }).config);
  srcEntries = builtins.attrNames (builtins.readDir goPkg.src);
  goText = builtins.readFile (f.outPath + "/packages/holyarrs-tv-proxy-go.nix");
  moduleText = builtins.readFile ../modules/pi4-holyarrs-tv-proxy.nix;
  docs = builtins.readFile ../docs/pi4-holyarrs-tv-proxy.md;
  script = builtins.readFile ../tests/pi4-holyarrs-tv-proxy-runtime.sh;
  secretWords = [ "api-key" "hak_" "/run/agenix" "CREDENTIALS_DIRECTORY" "age.secrets" ];

  # Repository paths, read from the checkout rather than from evaluated config.
  cipher = "secrets/pi4/holyarrs-tv/api-key.age";
  rules = import ../secrets.nix;
  kyleKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMh4QcZWNLqRMaj0D5iKH3FDZ8n/rKJR6XFLNQs7bWsa my key for nixos";
  pi4Key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJrBCu6ZBe+t+JiZiKusb/DAmH3waSn+KoexDTTN9h3G root@pi4";

  # systemd's address filter (systemd.resource-control): an IPAddressAllow match grants access,
  # otherwise an IPAddressDeny match refuses it, otherwise access is granted.
  # IPv6 is compared on the first group only, which covers every IPv6 prefix used here.
  pow2 = n: if n == 0 then 1 else 2 * pow2 (n - 1);
  isSix = lib.hasInfix ":";
  number = a:
    if isSix a then
      let group = builtins.head (lib.splitString ":" a);
      in if group == "" then 0 else lib.fromHexString group
    else lib.foldl' (sum: octet: sum * 256 + lib.toInt octet) 0 (lib.splitString "." a);
  within = address: range:
    let
      parts = lib.splitString "/" range;
      base = builtins.head parts;
      bits = lib.toInt (lib.last parts);
      host = pow2 ((if isSix base then 16 else 32) - bits);
    in
    isSix address == isSix base
    && (if bits == 128 then address == base
        else assert !(isSix base) || bits <= 16; number address / host == number base / host);
  special = {
    localhost = [ "127.0.0.0/8" "::1/128" ];
    any = [ "0.0.0.0/0" "::/0" ];
  };
  matches = list: address:
    builtins.any (within address) (lib.concatMap (r: special.${r} or [ r ]) (lib.toList list));
  permitted = address: matches (sc pi).IPAddressAllow address || !(matches (sc pi).IPAddressDeny address);
in
# Tracked files only; pi4-tracked-source.sh plants this untracked one.
assert !(builtins.pathExists "${f.outPath}/tests/untracked-sentinel");

# Go only: no implementation option, no Python package or command line anywhere in the deployment.
assert builtins.attrNames opts == [ "writes" ];
assert !removed.success;
assert !(has "implementation" moduleText);
assert !(has "packages/holyarrs-tv-proxy.nix" moduleText);
assert builtins.all (c: !(has "python" (exec c)) && !(has "serve.py" (exec c))
  && !(has "python" (check c)) && !(has "HOLYARRS_TV_SERVE" (check c))
  && !(has "python" (unit c))) [ pi off ];

# The Go binary with the upstream, listen address, port and allowed hosts; nothing else on the line.
assert exec pi == "${bin} ${args}";
assert exec off == exec pi;
assert !(has "192.168.50.237" (exec pi));
assert has "HOLYARRS_TV_IMPL=go" (check pi) && has "HOLYARRS_TV_BIN=${bin}" (check pi);
assert check off == check pi;

# writes.enable: off unless set; the Pi sets it on deliberately.
assert wopt.type.name == "bool";
assert wopt.default == false;
assert pi.services.${name}.writes.enable;
assert !off.services.${name}.writes.enable;
assert has "writes.enable = lib.mkDefault true;" moduleText;
assert env pi ? HOLYARRS_TV_WRITES && (env pi).HOLYARRS_TV_WRITES == "1";
assert has "Environment=\"HOLYARRS_TV_WRITES=1\"\n" (unit pi);
assert !(env off ? HOLYARRS_TV_WRITES) && !(has "HOLYARRS_TV_WRITES" (unit off));
# Writes on adds only its Environment line: every other unit line, hardening and limit is the same.
assert lib.remove "Environment=\"HOLYARRS_TV_WRITES=1\"" (lib.splitString "\n" (rest pi))
  == lib.splitString "\n" (rest off);
assert sc pi == sc off;
assert (svc pi).unitConfig == (svc off).unitConfig;
assert pi.age.secrets.${secret} == off.age.secrets.${secret};
assert ports pi "end0" == ports off "end0" && ports pi "wlan0" == ports off "wlan0";

# Ordering.
assert builtins.elem "multi-user.target" (svc pi).wantedBy;
assert builtins.elem "network-online.target" (svc pi).wants;
assert builtins.elem "network-online.target" (svc pi).after;

# Ciphertext: recipients kyle and pi4, a path in this repository, never a literal store path.
assert rules.${cipher}.publicKeys == [ kyleKey pi4Key ];
# pi4 can decrypt this secret only.
assert builtins.all (n: n == cipher || !(builtins.elem pi4Key rules.${n}.publicKeys))
  (builtins.attrNames rules);
assert !(lib.hasPrefix builtins.storeDir (toString ../secrets));
assert has "file = ../${cipher};" moduleText;
assert builtins.isPath pi.age.secrets.${secret}.file;
assert toString pi.age.secrets.${secret}.file == "${f.outPath}/${cipher}";
# Plaintext: runtime only, root only.
assert pi.age.secrets.${secret}.path == "/run/agenix/${secret}";
assert pi.age.secrets.${secret}.owner == "root";
assert pi.age.secrets.${secret}.group == "root";
assert pi.age.secrets.${secret}.mode == "0400";
assert pi.age.identityPaths == [ "/etc/ssh/ssh_host_ed25519_key" ];
assert (svc pi).unitConfig.ConditionFileNotEmpty == "/run/agenix/${secret}";

# The key arrives only through LoadCredential: never argv, environment or the runtime check.
assert builtins.all (c: (sc c).LoadCredential == "api-key:/run/agenix/${secret}"
  && !((sc c) ? Environment) && !((sc c) ? EnvironmentFile)
  && !((svc c).environment ? CREDENTIALS_DIRECTORY)
  && builtins.all (n: !(builtins.match ".*(KEY|TOKEN|SECRET|CREDENTIAL).*" n != null))
    (builtins.attrNames (svc c).environment)
  && builtins.length (lib.filter (l: lib.hasPrefix "LoadCredential=" l) (lib.splitString "\n" (unit c))) == 1)
  [ pi off ];
assert builtins.all (w: !(has w (exec pi)) && !(has w (check pi))
  && !(has w (builtins.toJSON (env pi)))) secretWords;

# Hardening and limits.
assert (sc pi).DynamicUser;
assert !((sc pi) ? User) && !((sc pi) ? Group);
assert (sc pi).Restart == "on-failure";
assert (sc pi).RestartSec == 5;
assert builtins.all (k: (sc pi).${k} == true) [
  "NoNewPrivileges" "PrivateTmp" "PrivateDevices" "PrivateUsers" "ProtectHome"
  "ProtectClock" "ProtectControlGroups" "ProtectHostname" "ProtectKernelLogs"
  "ProtectKernelModules" "ProtectKernelTunables" "LockPersonality"
  "MemoryDenyWriteExecute" "RemoveIPC" "RestrictNamespaces" "RestrictRealtime"
  "RestrictSUIDSGID"
];
assert (sc pi).ProtectSystem == "strict";
assert (sc pi).ProtectProc == "invisible";
assert (sc pi).ProcSubset == "pid";
# An empty string renders "CapabilityBoundingSet=", which drops everything.
# An empty list would render no line and keep the default set.
assert (sc pi).CapabilityBoundingSet == "";
assert (sc pi).AmbientCapabilities == "";
assert has "CapabilityBoundingSet=\n" (unit pi);
assert (sc pi).RestrictAddressFamilies == [ "AF_UNIX" "AF_INET" "AF_INET6" ];
# Trailer video is fetched from public addresses, so only private and special ranges are denied.
assert (sc pi).IPAddressDeny == [
  "10.0.0.0/8" "172.16.0.0/12" "192.168.0.0/16" "100.64.0.0/10" "169.254.0.0/16" "fc00::/7" "fe80::/10"
];
assert (sc pi).IPAddressAllow == [ "localhost" "192.168.50.0/24" ];
assert builtins.all permitted [
  # localhost
  "127.0.0.1" "127.0.0.53" "::1"
  # home LAN, HolyArrs included
  "192.168.50.1" "192.168.50.154" "192.168.50.255"
  # public, as googlevideo is
  "142.250.1.1" "172.217.0.1" "100.128.0.1" "2607:f8b0::1" "2a00:1450::1"
];
assert !(builtins.any permitted [
  # Tailscale
  "100.64.0.1" "100.100.100.100" "100.127.255.254" "fd7a:115c:a1e0::1"
  # containers: Docker and Podman
  "172.17.0.2" "172.31.255.254" "10.88.0.2"
  # other private and link-local
  "10.0.0.1" "192.168.1.1" "192.168.49.255" "192.168.51.1" "169.254.169.254" "fc00::1" "fe80::1" "febf::1"
]);
# Name lookups go over nscd's Unix socket, so a resolver in a denied range still works.
assert pi.services.nscd.enable;
# systemd renders one line per range.
assert has "IPAddressDeny=10.0.0.0/8\n" (unit pi);
assert has "IPAddressDeny=fe80::/10\n" (unit pi);
assert (sc pi).SystemCallArchitectures == "native";
assert (sc pi).SystemCallFilter == [ "@system-service" "~@privileged @resources" ];
assert (sc pi).UMask == "0077";
assert (sc pi).MemoryMax == "128M";
assert (sc pi).CPUQuota == "50%";
assert (sc pi).TasksMax == 128;
assert (sc pi).LimitNOFILE == 256;
# No core dump may hold the key; a filtered system call fails instead of killing the process.
assert (sc pi).LimitCORE == 0 && has "LimitCORE=0\n" (unit pi);
assert (sc pi).SystemCallErrorNumber == "EPERM" && has "SystemCallErrorNumber=EPERM\n" (unit pi);

# Home LAN interfaces only: never global, Tailscale or container interfaces.
assert builtins.elem 5410 (ports pi "end0");
assert builtins.elem 5410 (ports pi "wlan0");
assert !(builtins.elem 5410 pi.networking.firewall.allowedTCPPorts);
assert builtins.all (r: !(r.from <= 5410 && 5410 <= r.to)) pi.networking.firewall.allowedTCPPortRanges;
assert builtins.all (i: i == "end0" || i == "wlan0" || !(builtins.elem 5410 (ports pi i)))
  (builtins.attrNames pi.networking.firewall.interfaces);
assert builtins.all (i: i == "lo") pi.networking.firewall.trustedInterfaces;

# Agenix is the only delivery path: no key helper or hand-made secret directory.
assert builtins.elem "holyarrs-tv-runtime-check" (names pi);
assert !(builtins.elem "holyarrs-tv-set-key" (names pi));
assert !(builtins.any (has name) pi.systemd.tmpfiles.rules);
assert builtins.all (text: !(has "set-key" text) && !(has "set_key" text) && !(has "/var/lib/${name}" text))
  [ moduleText goText docs ];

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

# The Go-only deployment, writes, the key's full action set and the LAN pairing risk are
# documented; the switch, the rollback and the old read-only claims are gone.
assert builtins.all (line: has line docs) [
  "## Go implementation\n"
  "There is no rollback to the Python proxy."
  "services.holyarrs-tv-proxy.writes.enable = false;"
  "## Writes (Go only)"
  "every action in the TV write set, Hide included"
  "Any device on the home LAN can pair itself"
  "holyarrs-tv-runtime-check no-key"
  "Replace `pi4Key` in `tests/pi4-holyarrs-tv-proxy-go.nix`"
];
assert builtins.all (line: !(has line docs)) [
  "services.holyarrs-tv-proxy.implementation"
  "(switch and rollback)"
  "tests/pi4-holyarrs-tv-proxy.nix"
  "The proxy has no write route"
  "Create a **read-only** key"
  "never use an\nadmin key"
  "Read-only proxy so the TV"
];
assert !(has "read-only" (lib.toLower goText)) && !(has "read-only proxy" (lib.toLower moduleText));
# The runtime check starts the Go binary only.
assert builtins.all (line: has line script) [
  "HOLYARRS_TV_IMPL"
  "\"$HOLYARRS_TV_BIN\" --upstream http://127.0.0.1:9 --listen 127.0.0.1 --port 0"
];
# The deployed unit starts the Go binary only: the module must carry no Python command line.
assert !(has "HOLYARRS_TV_SERVE" moduleText) && !(has "serve.py" moduleText);
# The script itself deliberately KEEPS its python mode. The frozen oracle suite in
# tests/holyarrs-tv-proxy drives this script directly (test_serve.py:14 and
# test_runtime_v2.py:11), and those files are in the protected manifest, so they cannot be
# edited to match. Removing the python branch here silently breaks them, so assert it stays.
assert has "HOLYARRS_TV_SERVE" script && has "python)" script;

# T4 (fake-googlevideo VM) is waived only while the T6 live gate and the port tradeoff stay documented.
assert builtins.all (line: has line docs) [
  "## T4 waiver (approved)"
  "plus** the mandatory T6 live Pi"
  "## T6: live Pi gate (mandatory, after deploy)"
  "| Resolve endpoint | `resolve 200` |"
  "| Media range | status `206` |"
  "| Media type | `Content-Type: video/mp4` |"
  "| CORS | no `Access-Control-Allow-Origin` on the media answer |"
  "### TV playback and rapid-focus cleanup"
  "or key. If the second is not `0`, T6 fails."
  "Do not forward port 5410 on the router."
];

# HLS stays unaccepted until native playback is proven on the TV.
assert builtins.all (line: has line docs) [
  "## HLS deployment gate: PENDING"
  "## T7: live Pi HLS probe"
  "holyarrs-tv-runtime-check hls"
  "grep -ciE 'hak_|/tv/v1/(media|hls)/|https?://|googlevideo|videoplayback|api/v1/trailer/stream|[A-Za-z0-9_-]{32}'"
];

# Every route is smoke-checked on the Pi by the runtime check, and documented.
assert builtins.all (line: has line script) [
  # home.v2
  "'/tv/v2/home?type=all'"
  "'/tv/v2/home/rows?type=all&page=1'"
  # search.v2
  "'/tv/v2/search?type=all&q=ab'"
  "'/tv/v2/search?type=all&q=a'"
  "'/tv/v2/search?type=all&q=ab&x=1'"
  "'/tv/v2/search?q=ab&type=all'"
  "search status"
  # browse.v2
  "'/tv/v2/browse?type=movies&genre=28'"
  "'/tv/v2/browse?type=all&cat=a&x=1'"
  "'/tv/v2/browse?cat=a&type=all'"
  "'/tv/v2/browse?type=all&cat=a&genre=28'"
  "'/tv/v2/browse?type=all&cat=A'"
  "browse envelope"
  # browse.v2 sections
  "'/tv/v2/browse/section?type=all&section=genres'"
  "'/tv/v2/browse/section?type=all&section=nosuch'"
  "'/tv/v2/browse/section?section=genres&type=all'"
  "'/tv/v2/browse/section?type=all&section=genres&x=1'"
  "'/tv/v2/browse/section?type=all&section=Genres'"
  "browse section envelope"
  "browse section without query"
  # title.v2
  "/tv/v2/title/movie:603"
  "/tv/v2/title/show:1399/season/1"
  "'/tv/v2/title/movie:603?x=1'"
  "title movie envelope"
  # downloads.v2
  "'/tv/v2/downloads?type=all'"
  "'/tv/v2/downloads?type=all&x=1'"
  "'/tv/v2/downloads?type=music'"
  "downloads envelope"
  "downloads without query"
  "FAIL downloads: not no-store"
];
assert builtins.all (line: has line docs) [
  "## Explore home (home.v2)"
  "`GET /tv/v2/home?type={all\\|movies\\|shows}`"
  "`GET /tv/v2/home/rows?type={all\\|movies\\|shows}&page={1..5}`"
  "## Search (search.v2)"
  "`GET /tv/v2/search?type={all\\|movies\\|shows}&q={encodeURIComponent term}`"
  "Too many searches. Try again shortly."
  "The term is never logged"
  "journalctl -u holyarrs-tv-proxy | grep -ci"
  "## Browse (browse.v2)"
  "`GET /tv/v2/browse?type={all\\|movies\\|shows}&cat={id}`"
  "`GET /tv/v2/browse?type={all\\|movies\\|shows}&genre={id}`"
  "`to`"
  "not derived from the tile `id`"
  "### Sections (browse.v2)"
  "`GET /tv/v2/browse/section?type={all\\|movies\\|shows}&section={genres\\|moods\\|stories\\|worlds\\|eras\\|world\\|collections}`"
  "`building`"
  "never kept"
  "`browse section movies genres`"
  "## Title pages (title.v2)"
  "`GET /tv/v2/title/{movie\\|show}:{tmdb_id}`"
  "`GET /tv/v2/title/show:{tmdb_id}/season/{0..999}`"
  "Too many titles. Try again shortly."
  "## Downloads (downloads.v2)"
  "`GET /tv/v2/downloads?type={all\\|movies\\|shows}`"
  "**Never sent**: release names, save paths, hashes, trackers"
  "`downloads/view?limit=100&outside_limit=1`"
  "Music (kind `artist`) is dropped before anything is counted."
];

# Only the deployed Pi gets it; the SD image and every other host stay clean.
assert builtins.all (n: n == "pi4" || absent h.nodes.${n}.config) (builtins.attrNames h.nodes);
assert absent f.nixosConfigurations.pi4-image.config;
assert absent f.nixosConfigurations.nixos-builder.config;
true
