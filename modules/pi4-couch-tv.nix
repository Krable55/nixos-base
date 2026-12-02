# Couch TV bridge for the LG TV. Setup steps: docs/pi4-couch-tv.md.
# Pairing key, TV client key and Developer Mode SSH key are all created at
# runtime under /var/lib/couch-tv; none belongs in Git or the Nix store.
{ config, pkgs, ... }:
let
  couchTv = pkgs.callPackage ../packages/couch-tv.nix { };
  source = "${couchTv}/share/couch-tv";
  stateDir = "/var/lib/couch-tv";
  port = 5400;

  configFile = (pkgs.formats.json { }).generate "couch-tv-config.json" {
    bridge = { host = "${config.networking.hostName}.local"; inherit port; };
    default_tv = "lounge";
    tvs = [{
      id = "lounge"; # also the ares device name
      name = "Lounge";
      kind = "lg";
      ip = "192.168.50.102";
      back_to_couch = true;
    }];
    ask.enabled = false;
    weather = {
      place = "Vancouver, WA";
      lat = 45.6773236;
      lon = -122.5747926;
      timezone = config.time.timeZone;
    };
    country = "US";
  };

  environment = {
    HOME = stateDir; # ares tools keep ~/.webos and ~/.ssh here
    COUCH_CONFIG = "${configFile}";
    COUCH_DATA = "${stateDir}/data";
  };

  start = pkgs.writeShellScript "couch-tv-bridge-start" ''
    set -eu
    umask 077
    ${pkgs.coreutils}/bin/mkdir -p ${stateDir}/data ${stateDir}/.ssh
    key=${stateDir}/bridge.key
    if [ ! -s "$key" ]; then
      ${couchTv.python}/bin/python -c 'import secrets; print(secrets.token_urlsafe(24))' > "$key.tmp"
      ${pkgs.coreutils}/bin/mv "$key.tmp" "$key"
    fi
    BRIDGE_KEY=$(< "$key")
    export BRIDGE_KEY
    exec ${couchTv.python}/bin/python ${source}/bridge/server.py
  '';

  # Run a command as the service user, with the bridge's environment.
  run = pkgs.writeShellScriptBin "couch-tv-run" ''
    set -eu
    if [ "$(${pkgs.coreutils}/bin/id -un)" != couch-tv ]; then
      exec /run/wrappers/bin/sudo -u couch-tv "$0" "$@"
    fi
    ${pkgs.lib.toShellVars environment}
    export ${toString (builtins.attrNames environment)}
    export PATH=${pkgs.lib.makeBinPath [ pkgs.ares-cli pkgs.coreutils ]}:$PATH
    umask 077
    cd "$HOME"
    mkdir -p .ssh data
    # ares copies its default device list from the Nix store, read-only mode
    # included, and then cannot add the TV. Create it first and make it writable.
    devices=.webos/tv/novacom-devices.json
    [ -e "$devices" ] || ares-setup-device -l >/dev/null
    chmod u+w "$devices"
    exec "$@"
  '';

  # lg/build.py writes next to its sources, so build from a private writable copy.
  buildScript = pkgs.writeShellScript "couch-tv-build-ipk-inner" ''
    set -eu
    BRIDGE_KEY=$(< ${stateDir}/bridge.key)
    export BRIDGE_KEY
    work=$(mktemp -d "$HOME/build.XXXXXX")
    trap 'rm -rf "$work"' EXIT
    cp -r --no-preserve=mode ${source}/. "$work"
    ${couchTv.python}/bin/python "$work/lg/build.py" --tv lounge "$@"
    mkdir -p "$HOME/ipk"
    cp "$work"/build/lg/*.ipk "$HOME/ipk/"
    ls "$HOME"/ipk/*.ipk
  '';
  buildIpk = pkgs.writeShellScriptBin "couch-tv-build-ipk" ''
    exec ${run}/bin/couch-tv-run ${buildScript} "$@"
  '';
in {
  users.groups.couch-tv = { };
  users.users.couch-tv = {
    description = "Couch TV bridge";
    isSystemUser = true;
    group = "couch-tv";
    home = stateDir;
    createHome = true;
    homeMode = "0700";
  };

  environment.systemPackages = [ pkgs.ares-cli run buildIpk ];

  systemd.services.couch-tv-bridge = {
    description = "Couch TV bridge (LG webOS)";
    wantedBy = [ "multi-user.target" ];
    wants = [ "network-online.target" ];
    after = [ "network-online.target" ];
    inherit environment;
    path = [ pkgs.ares-cli ]; # daily Developer Mode Extend uses ares-launch
    serviceConfig = {
      ExecStart = start;
      User = "couch-tv";
      Group = "couch-tv";
      StateDirectory = "couch-tv";
      StateDirectoryMode = "0700";
      WorkingDirectory = stateDir;
      UMask = "0077";
      Restart = "always";
      RestartSec = 5;
      TimeoutStopSec = 10;
      NoNewPrivileges = true;
      PrivateTmp = true;
      ProtectHome = true;
      ProtectSystem = "strict";
    };
  };

  # The TV app reaches the bridge over the home LAN. Do not expose its
  # plain-HTTP API on Tailscale or container interfaces.
  networking.firewall.interfaces.wlan0.allowedTCPPorts = [ port ];
  networking.firewall.interfaces.end0.allowedTCPPorts = [ port ];
}
