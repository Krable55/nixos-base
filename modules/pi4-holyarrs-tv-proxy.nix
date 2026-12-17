# HolyArrs TV proxy. Setup steps: docs/pi4-holyarrs-tv-proxy.md.
# Imported by the Colmena pi4 node only, never by the SD image.
# Agenix delivers the API key: only its ciphertext belongs in Git or the Nix store.
# Runs the Go proxy, the only one deployed. writes.enable (option default off) lets it
# offer TV writes; this Pi turns it on: see "Pi deployment choice" below.
{ config, lib, pkgs, ... }:
let
  name = "holyarrs-tv-proxy";
  writes = config.services.${name}.writes.enable;
  goPackage = pkgs.callPackage ../packages/holyarrs-tv-proxy-go.nix { };
  goBin = "${goPackage}/bin/holyarrs-tv-proxy-go";
  keyFile = config.age.secrets.holyarrs-tv-api-key.path;
  upstream = "http://192.168.50.154:6262";
  port = 5410;
  # Host headers LAN clients may send. Add one here if the Pi's address changes.
  hosts = [ "${config.networking.hostName}.local" "192.168.50.238" ];
  # The key never appears in the arguments.
  arguments = [
    "--upstream ${upstream}"
    "--listen 0.0.0.0 --port ${toString port}"
  ] ++ map (host: "--allow-host ${host}:${toString port}") hosts;

  runtimeCheck = pkgs.writeShellScriptBin "holyarrs-tv-runtime-check" ''
    export PATH=${lib.makeBinPath (with pkgs; [ coreutils curl gnugrep gnused ])}
    export HOLYARRS_TV_IMPL=go
    export HOLYARRS_TV_BIN=${goBin}
    exec ${pkgs.bash}/bin/bash ${../tests/pi4-holyarrs-tv-proxy-runtime.sh} "$@"
  '';
in {
  options.services.${name} = {
    writes.enable = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = ''
        Let the Go proxy offer the TV write actions (downloads, request, releases, follow, hide,
        delete) to paired TVs. Off: no capability probe runs and every write route looks absent.
        On: the API key must allow every action in the set, Hide (admin) included, or none is
        offered.
      '';
    };
  };

  config = {
    # Pi deployment choice: writes on. mkDefault, so a plain
    # `services.holyarrs-tv-proxy.writes.enable = false;` on the pi4 node turns them off without
    # editing this file.
    services.${name}.writes.enable = lib.mkDefault true;

    environment.systemPackages = [ runtimeCheck ];

    age.secrets.holyarrs-tv-api-key = {
      file = ../secrets/pi4/holyarrs-tv/api-key.age;
      owner = "root";
      group = "root";
      mode = "0400";
    };

    systemd.services.${name} = {
      description = "HolyArrs TV proxy";
      wantedBy = [ "multi-user.target" ];
      wants = [ "network-online.target" ];
      after = [ "network-online.target" ];
      # Skipped, not failed, if the decrypted secret is missing or empty.
      unitConfig.ConditionFileNotEmpty = keyFile;
      # writes.enable; it holds no secret.
      environment = lib.optionalAttrs writes { HOLYARRS_TV_WRITES = "1"; };
      serviceConfig = {
        ExecStart = lib.concatStringsSep " " ([ goBin ] ++ arguments);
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
  };
}
