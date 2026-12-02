# Evaluation only: never contacts the Pi or the TV.
let
  f = builtins.getFlake ("git+file://" + toString ../.);
  h = f.colmenaHive;
  check = c:
    let
      s = c.systemd.services.couch-tv-bridge;
      names = map (p: p.pname or p.name or "") c.environment.systemPackages;
      settings = s.environment;
    in
    assert builtins.elem "multi-user.target" s.wantedBy;
    assert s.serviceConfig.Restart == "always";
    assert s.serviceConfig.User == "couch-tv";
    assert s.serviceConfig.StateDirectory == "couch-tv";
    assert s.serviceConfig.StateDirectoryMode == "0700";
    assert settings.HOME == "/var/lib/couch-tv";
    assert settings.COUCH_DATA == "/var/lib/couch-tv/data";
    # Secrets are runtime only.
    assert !(settings ? BRIDGE_KEY);
    assert builtins.any (p: (p.pname or "") == "ares-cli") s.path;
    assert builtins.elem "ares-cli" names;
    assert builtins.elem "couch-tv-run" names;
    assert builtins.elem "couch-tv-build-ipk" names;

    assert c.users.users.couch-tv.isSystemUser;
    assert c.users.users.couch-tv.homeMode == "0700";
    assert builtins.elem 5400 c.networking.firewall.interfaces.wlan0.allowedTCPPorts;
    assert builtins.elem 5400 c.networking.firewall.interfaces.end0.allowedTCPPorts;
    assert !(builtins.elem 5400 c.networking.firewall.allowedTCPPorts);
    assert s.serviceConfig.NoNewPrivileges;
    assert s.serviceConfig.PrivateTmp;
    assert s.serviceConfig.ProtectHome;
    assert s.serviceConfig.ProtectSystem == "strict";
    assert builtins.isString s.serviceConfig.ExecStart.drvPath;
    true;
  module = builtins.readFile ../modules/pi4-couch-tv.nix;
  has = needle: builtins.length (builtins.split needle module) > 1;
in
# Tracked files only; pi4-tracked-source.sh plants this untracked one.
assert !(builtins.pathExists "${f.outPath}/tests/untracked-sentinel");
assert has ''ip = "192\.168\.50\.102";'';
assert has ''kind = "lg";'';
assert has ''back_to_couch = true;'';
assert has ''place = "Vancouver, WA";'';
assert has ''lat = 45\.6773236;'';
assert has ''lon = -122\.5747926;'';
assert !(has "pairing_key");
# Only the Pi gets the service.
assert builtins.all
  (n: n == "pi4" || !(h.nodes.${n}.config.systemd.services ? couch-tv-bridge))
  (builtins.attrNames h.nodes);
{
  image =
    let c = f.nixosConfigurations.pi4-image.config; in
    assert builtins.isString c.system.build.toplevel.drvPath;
    check c;
  # No toplevel here: the full pi4 build needs the encrypted HolyArrs key.
  runtime = check h.nodes.pi4.config;
}
