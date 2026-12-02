# HolyArrs TV proxy. Setup steps: docs/pi4-holyarrs-tv-proxy.md.
# Imported by the Colmena pi4 node only, never by the SD image.
# Agenix delivers the API key: only its ciphertext belongs in Git or the Nix store.
{ config, lib, pkgs, ... }:
let
  name = "holyarrs-tv-proxy";
  package = pkgs.callPackage ../packages/holyarrs-tv-proxy.nix { };
  python = "${package.python}/bin/python3";
  source = "${package}/share/${name}";
  keyFile = config.age.secrets.holyarrs-tv-api-key.path;
  upstream = "http://192.168.50.154:6262";
  port = 5410;
  # Host headers LAN clients may send. Add one here if the Pi's address changes.
  hosts = [ "${config.networking.hostName}.local" "192.168.50.238" ];

  runtimeCheck = pkgs.writeShellScriptBin "holyarrs-tv-runtime-check" ''
    export PATH=${lib.makeBinPath (with pkgs; [ coreutils curl gnugrep gnused ])}
    export HOLYARRS_TV_SERVE=${source}/serve.py
    export PYTHON=${python}
    exec ${pkgs.bash}/bin/bash ${../tests/pi4-holyarrs-tv-proxy-runtime.sh} "$@"
  '';
in {
  environment.systemPackages = [ runtimeCheck ];

  age.secrets.holyarrs-tv-api-key = {
    file = ../secrets/pi4/holyarrs-tv/api-key.age;
    owner = "root";
    group = "root";
    mode = "0400";
  };

  systemd.services.${name} = {
    description = "HolyArrs TV read-only proxy";
    wantedBy = [ "multi-user.target" ];
    wants = [ "network-online.target" ];
    after = [ "network-online.target" ];
    # Skipped, not failed, if the decrypted secret is missing or empty.
    unitConfig.ConditionFileNotEmpty = keyFile;
    serviceConfig = {
      ExecStart = lib.concatStringsSep " " ([
        "${python} -s -E -B ${source}/serve.py"
        "--upstream ${upstream}"
        "--listen 0.0.0.0 --port ${toString port}"
      ] ++ map (host: "--allow-host ${host}:${toString port}") hosts);
      LoadCredential = "api-key:${keyFile}";
      Restart = "on-failure";
      RestartSec = 5;

      DynamicUser = true;
      NoNewPrivileges = true;
      CapabilityBoundingSet = "";
      AmbientCapabilities = "";
      ProtectSystem = "strict";
      ProtectHome = true;
      PrivateTmp = true;
      PrivateDevices = true;
      PrivateUsers = true;
      ProtectClock = true;
      ProtectControlGroups = true;
      ProtectHostname = true;
      ProtectKernelLogs = true;
      ProtectKernelModules = true;
      ProtectKernelTunables = true;
      ProtectProc = "invisible";
      ProcSubset = "pid";
      LockPersonality = true;
      MemoryDenyWriteExecute = true;
      RemoveIPC = true;
      RestrictNamespaces = true;
      RestrictRealtime = true;
      RestrictSUIDSGID = true;
      RestrictAddressFamilies = [ "AF_UNIX" "AF_INET" "AF_INET6" ];
      # Public egress is open: trailer video comes from googlevideo.com. An Allow match wins over
      # Deny, so loopback and the home LAN (HolyArrs) pass although 192.168.0.0/16 is denied.
      IPAddressDeny = [
        "10.0.0.0/8"
        "172.16.0.0/12"
        "192.168.0.0/16"
        "100.64.0.0/10" # Tailscale and carrier-grade NAT
        "169.254.0.0/16"
        "fc00::/7"
        "fe80::/10"
      ];
      IPAddressAllow = [ "localhost" "192.168.50.0/24" ];
      SystemCallArchitectures = "native";
      SystemCallFilter = [ "@system-service" "~@privileged @resources" ];
      SystemCallErrorNumber = "EPERM";
      LimitCORE = 0; # a core dump would hold the key
      UMask = "0077";

      MemoryMax = "128M";
      CPUQuota = "50%";
      TasksMax = 128;
      LimitNOFILE = 256;
    };
  };

  # Home LAN only: not global, Tailscale or container interfaces.
  networking.firewall.interfaces.end0.allowedTCPPorts = [ port ];
  networking.firewall.interfaces.wlan0.allowedTCPPorts = [ port ];
}
