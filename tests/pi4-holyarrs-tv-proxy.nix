# Evaluation only: never contacts the Pi or HolyArrs, and reads no secret.
# Passes before the ciphertext exists. pi4-holyarrs-tv-proxy-deploy.nix needs it.
let
  f = builtins.getFlake ("git+file://" + toString ../.);
  h = f.colmenaHive;
  lib = f.inputs.nixpkgs.lib;
  name = "holyarrs-tv-proxy";
  secret = "holyarrs-tv-api-key";
  c = h.nodes.pi4.config;
  s = c.systemd.services.${name};
  sc = s.serviceConfig;
  names = cfg: map (p: p.pname or p.name or "") cfg.environment.systemPackages;
  package = n: lib.findFirst (p: (p.name or "") == n) (throw "missing package ${n}")
    c.environment.systemPackages;
  has = needle: text: lib.hasInfix needle text;
  ports = cfg: i: cfg.networking.firewall.interfaces.${i}.allowedTCPPorts or [ ];
  # A host or image that must not know about this service at all.
  absent = cfg:
    !(cfg.systemd.services ? ${name})
    && !((cfg.age.secrets or { }) ? ${secret})
    && !(builtins.any (has name) cfg.systemd.tmpfiles.rules)
    && !(builtins.any (n: n == "holyarrs-tv-runtime-check") (names cfg))
    && !(builtins.elem 5410 cfg.networking.firewall.allowedTCPPorts)
    && builtins.all (i: !(builtins.elem 5410 (ports cfg i)))
      (builtins.attrNames cfg.networking.firewall.interfaces);

  exec = toString sc.ExecStart;
  # Repository paths, read from the checkout rather than from evaluated config.
  cipher = "secrets/pi4/holyarrs-tv/api-key.age";
  rules = import ../secrets.nix;
  kyleKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMh4QcZWNLqRMaj0D5iKH3FDZ8n/rKJR6XFLNQs7bWsa my key for nixos";
  pi4Key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJrBCu6ZBe+t+JiZiKusb/DAmH3waSn+KoexDTTN9h3G root@pi4";
  runtimeCheck = (package "holyarrs-tv-runtime-check").text;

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
  permitted = address: matches sc.IPAddressAllow address || !(matches sc.IPAddressDeny address);
  # The packaged source, built from the same file the module uses.
  proxyPackage = (import f.inputs.nixpkgs { system = builtins.currentSystem; }).callPackage
    ../packages/holyarrs-tv-proxy.nix { };
in
# Tracked files only; pi4-tracked-source.sh plants this untracked one.
assert !(builtins.pathExists "${f.outPath}/tests/untracked-sentinel");
assert rules.${cipher}.publicKeys == [ kyleKey pi4Key ];
# pi4 can decrypt this secret only.
assert builtins.all (n: n == cipher || !(builtins.elem pi4Key rules.${n}.publicKeys))
  (builtins.attrNames rules);
assert builtins.elem "multi-user.target" s.wantedBy;
assert builtins.elem "network-online.target" s.wants;
assert builtins.elem "network-online.target" s.after;
# Ciphertext: a path in this repository, never a literal store path in the source.
assert !(lib.hasPrefix builtins.storeDir (toString ../secrets));
assert has "file = ../${cipher};" (builtins.readFile ../modules/pi4-holyarrs-tv-proxy.nix);
assert builtins.isPath c.age.secrets.${secret}.file;
assert toString c.age.secrets.${secret}.file == "${f.outPath}/${cipher}";
# Plaintext: runtime only, root only.
assert c.age.secrets.${secret}.path == "/run/agenix/${secret}";
assert c.age.secrets.${secret}.owner == "root";
assert c.age.secrets.${secret}.group == "root";
assert c.age.secrets.${secret}.mode == "0400";
assert c.age.identityPaths == [ "/etc/ssh/ssh_host_ed25519_key" ];
assert s.unitConfig.ConditionFileNotEmpty == "/run/agenix/${secret}";
assert sc.LoadCredential == "api-key:/run/agenix/${secret}";
assert !(s.environment ? CREDENTIALS_DIRECTORY);
assert !(sc ? Environment) && !(sc ? EnvironmentFile);

assert builtins.attrNames (builtins.readDir proxyPackage.src) == [ "explore.py" "hls.py" "media.py" "proxy.py" "search.py" "serve.py" ];
assert has "install -Dm444 -t $out/share/${name} explore.py hls.py media.py proxy.py search.py serve.py" proxyPackage.installPhase;
assert has "/share/${name}/serve.py" exec;
assert has "--upstream http://192.168.50.154:6262" exec;
assert has "--listen 0.0.0.0 --port 5410" exec;
assert has "--allow-host pi4.local:5410" exec;
assert has "--allow-host 192.168.50.238:5410" exec;
assert !(has "192.168.50.237" exec);
assert !(has "api-key" exec) && !(has "hak_" exec);

assert sc.DynamicUser;
assert !(sc ? User) && !(sc ? Group);
assert sc.Restart == "on-failure";
assert sc.RestartSec == 5;
assert builtins.all (k: sc.${k} == true) [
  "NoNewPrivileges" "PrivateTmp" "PrivateDevices" "PrivateUsers" "ProtectHome"
  "ProtectClock" "ProtectControlGroups" "ProtectHostname" "ProtectKernelLogs"
  "ProtectKernelModules" "ProtectKernelTunables" "LockPersonality"
  "MemoryDenyWriteExecute" "RemoveIPC" "RestrictNamespaces" "RestrictRealtime"
  "RestrictSUIDSGID"
];
assert sc.ProtectSystem == "strict";
assert sc.ProtectProc == "invisible";
assert sc.ProcSubset == "pid";
# An empty string renders "CapabilityBoundingSet=", which drops everything.
# An empty list would render no line and keep the default set.
assert sc.CapabilityBoundingSet == "";
assert sc.AmbientCapabilities == "";
assert has "CapabilityBoundingSet=\n" c.systemd.units."${name}.service".text;
assert sc.RestrictAddressFamilies == [ "AF_UNIX" "AF_INET" "AF_INET6" ];
# Trailer video is fetched from public addresses, so only private and special ranges are denied.
assert sc.IPAddressDeny == [
  "10.0.0.0/8" "172.16.0.0/12" "192.168.0.0/16" "100.64.0.0/10" "169.254.0.0/16" "fc00::/7" "fe80::/10"
];
assert sc.IPAddressAllow == [ "localhost" "192.168.50.0/24" ];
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
assert c.services.nscd.enable;
# systemd renders one line per range.
assert has "IPAddressDeny=10.0.0.0/8\n" c.systemd.units."${name}.service".text;
assert has "IPAddressDeny=fe80::/10\n" c.systemd.units."${name}.service".text;
assert sc.SystemCallArchitectures == "native";
assert sc.SystemCallFilter == [ "@system-service" "~@privileged @resources" ];
assert sc.UMask == "0077";
assert sc.MemoryMax == "128M";
assert sc.CPUQuota == "50%";
assert sc.TasksMax == 128;
assert sc.LimitNOFILE == 256;
# No core dump may hold the key; a filtered system call fails instead of killing the process.
assert sc.LimitCORE == 0;
assert sc.SystemCallErrorNumber == "EPERM";

# Home LAN interfaces only: never global, Tailscale or container interfaces.
assert builtins.elem 5410 (ports c "end0");
assert builtins.elem 5410 (ports c "wlan0");
assert !(builtins.elem 5410 c.networking.firewall.allowedTCPPorts);
assert builtins.all (r: !(r.from <= 5410 && 5410 <= r.to)) c.networking.firewall.allowedTCPPortRanges;
assert builtins.all (i: i == "end0" || i == "wlan0" || !(builtins.elem 5410 (ports c i)))
  (builtins.attrNames c.networking.firewall.interfaces);
assert builtins.all (i: i == "lo") c.networking.firewall.trustedInterfaces;

# Agenix is the only delivery path: no key helper or hand-made secret directory.
assert builtins.elem "holyarrs-tv-runtime-check" (names c);
assert !(builtins.elem "holyarrs-tv-set-key" (names c));
assert !(builtins.any (has name) c.systemd.tmpfiles.rules);
assert !(builtins.pathExists ../packages/holyarrs-tv-proxy/set_key.py);
assert builtins.all (text: !(has "set-key" text) && !(has "set_key" text) && !(has "/var/lib/${name}" text))
  (map builtins.readFile [
    ../modules/pi4-holyarrs-tv-proxy.nix
    ../packages/holyarrs-tv-proxy.nix
    ../docs/pi4-holyarrs-tv-proxy.md
  ]);
assert has "HOLYARRS_TV_SERVE=" runtimeCheck;
# T4 (fake-googlevideo VM) is waived only while the T6 live gate and the port tradeoff stay documented.
assert builtins.all (line: has line (builtins.readFile ../docs/pi4-holyarrs-tv-proxy.md)) [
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
assert builtins.all (line: has line (builtins.readFile ../docs/pi4-holyarrs-tv-proxy.md)) [
  "## HLS deployment gate: PENDING"
  "## T7: live Pi HLS probe"
  "holyarrs-tv-runtime-check hls"
  "grep -ciE 'hak_|/tv/v1/(media|hls)/|https?://|googlevideo|videoplayback|api/v1/trailer/stream|[A-Za-z0-9_-]{32}'"
];

# home.v2: both routes are smoke-checked on the Pi and documented.
assert builtins.all (line: has line (builtins.readFile ../tests/pi4-holyarrs-tv-proxy-runtime.sh)) [
  "'/tv/v2/home?type=all'"
  "'/tv/v2/home/rows?type=all&page=1'"
];
assert builtins.all (line: has line (builtins.readFile ../docs/pi4-holyarrs-tv-proxy.md)) [
  "## Explore home (home.v2)"
  "`GET /tv/v2/home?type={all\\|movies\\|shows}`"
  "`GET /tv/v2/home/rows?type={all\\|movies\\|shows}&page={1..5}`"
];

# search.v2: smoke-checked on the Pi, and its limits and privacy rules are documented.
assert builtins.all (line: has line (builtins.readFile ../tests/pi4-holyarrs-tv-proxy-runtime.sh)) [
  "'/tv/v2/search?type=all&q=ab'"
  "'/tv/v2/search?type=all&q=a'"
  "'/tv/v2/search?type=all&q=ab&x=1'"
  "'/tv/v2/search?q=ab&type=all'"
  "search status"
];
assert builtins.all (line: has line (builtins.readFile ../docs/pi4-holyarrs-tv-proxy.md)) [
  "## Search (search.v2)"
  "`GET /tv/v2/search?type={all\\|movies\\|shows}&q={encodeURIComponent term}`"
  "Too many searches. Try again shortly."
  "The term is never logged"
  "journalctl -u holyarrs-tv-proxy | grep -ci"
];

# browse.v2 and the strip target: smoke-checked on the Pi and documented.
assert builtins.all (line: has line (builtins.readFile ../tests/pi4-holyarrs-tv-proxy-runtime.sh)) [
  "'/tv/v2/browse?type=movies&genre=28'"
  "'/tv/v2/browse?type=all&cat=a&x=1'"
  "'/tv/v2/browse?cat=a&type=all'"
  "'/tv/v2/browse?type=all&cat=a&genre=28'"
  "'/tv/v2/browse?type=all&cat=A'"
  "browse envelope"
];
assert builtins.all (line: has line (builtins.readFile ../docs/pi4-holyarrs-tv-proxy.md)) [
  "## Browse (browse.v2)"
  "`GET /tv/v2/browse?type={all\\|movies\\|shows}&cat={id}`"
  "`GET /tv/v2/browse?type={all\\|movies\\|shows}&genre={id}`"
  "`to`"
  "not derived from the tile `id`"
];

# browse.v2 sections: smoke-checked on the Pi and documented.
assert builtins.all (line: has line (builtins.readFile ../tests/pi4-holyarrs-tv-proxy-runtime.sh)) [
  "'/tv/v2/browse/section?type=all&section=genres'"
  "'/tv/v2/browse/section?type=all&section=nosuch'"
  "'/tv/v2/browse/section?section=genres&type=all'"
  "'/tv/v2/browse/section?type=all&section=genres&x=1'"
  "'/tv/v2/browse/section?type=all&section=Genres'"
  "browse section envelope"
  "browse section without query"
];
assert builtins.all (line: has line (builtins.readFile ../docs/pi4-holyarrs-tv-proxy.md)) [
  "### Sections (browse.v2)"
  "`GET /tv/v2/browse/section?type={all\\|movies\\|shows}&section={genres\\|moods\\|stories\\|worlds\\|eras\\|world\\|collections}`"
  "`building`"
  "never kept"
  "`browse section movies genres`"
];

# Only the deployed Pi gets it; the SD image and every other host stay clean.
assert builtins.all (n: n == "pi4" || absent h.nodes.${n}.config) (builtins.attrNames h.nodes);
assert absent f.nixosConfigurations.pi4-image.config;
assert absent f.nixosConfigurations.nixos-builder.config;
true
