# HolyArrs TV proxy. Setup steps: docs/pi4-holyarrs-tv-proxy.md.
# Imported by the Colmena pi4 node only, never by the SD image.
# Agenix delivers the API key: only its ciphertext belongs in Git or the Nix store.
# services.holyarrs-tv-proxy.implementation picks Python (option default, the rollback) or Go;
# only the command line, the runtime check's target and the writes switch change, never the
# hardening or the firewall. writes.enable (default off) lets the Go proxy offer TV writes.
# This Pi deploys Go with writes on: see "Pi deployment choice" below.
{ config, lib, pkgs, ... }:
let
  name = "holyarrs-tv-proxy";
  implementation = config.services.${name}.implementation;
  # Python has no write route, so the switch reaches the Go binary only.
  writes = implementation == "go" && config.services.${name}.writes.enable;
  package = pkgs.callPackage ../packages/holyarrs-tv-proxy.nix { };
  goPackage = pkgs.callPackage ../packages/holyarrs-tv-proxy-go.nix { };
  python = "${package.python}/bin/python3";
  source = "${package}/share/${name}";
  goBin = "${goPackage}/bin/holyarrs-tv-proxy-go";
  keyFile = config.age.secrets.holyarrs-tv-api-key.path;
  upstream = "http://192.168.50.154:6262";
  port = 5410;
  # Host headers LAN clients may send. Add one here if the Pi's address changes.
  hosts = [ "${config.networking.hostName}.local" "192.168.50.238" ];
  # Both implementations take the same arguments; the key never appears in them.
  arguments = [
    "--upstream ${upstream}"
    "--listen 0.0.0.0 --port ${toString port}"
  ] ++ map (host: "--allow-host ${host}:${toString port}") hosts;
  command = {
    python = "${python} -s -E -B ${source}/serve.py";
    go = goBin;
  }.${implementation};
  target = {
    python = ''
      export HOLYARRS_TV_SERVE=${source}/serve.py
      export PYTHON=${python}
    '';
    go = ''
      export HOLYARRS_TV_BIN=${goBin}
    '';
  }.${implementation};

  runtimeCheck = pkgs.writeShellScriptBin "holyarrs-tv-runtime-check" ''
    export PATH=${lib.makeBinPath (with pkgs; [ coreutils curl gnugrep gnused ])}
    export HOLYARRS_TV_IMPL=${implementation}
    ${target}
    exec ${pkgs.bash}/bin/bash ${../tests/pi4-holyarrs-tv-proxy-runtime.sh} "$@"
  '';
in {
  options.services.${name} = {
    implementation = lib.mkOption {
      type = lib.types.enum [ "python" "go" ];
      default = "python";
      description = "Which proxy runs: python (option default, the rollback) or go. Hardening is the same.";
    };
    writes.enable = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = ''
        Let the Go proxy offer the TV write actions (downloads, request, releases, follow, hide,
        delete) to paired TVs. Off: no capability probe runs and every write route looks absent.
        On: the API key must allow every action in the set, Hide (admin) included, or none is
        offered. Ignored by the Python proxy, which has no write route.
      '';
    };
  };

  config = {
    # Pi deployment choice: the Go proxy with writes on. mkDefault, so a plain
    # `services.holyarrs-tv-proxy.implementation = "python";` (or writes.enable = false) on the
    # pi4 node rolls back without editing this file.
    services.${name} = {
      implementation = lib.mkDefault "go";
      writes.enable = lib.mkDefault true;
    };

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
      # writes.enable for the Go binary; it holds no secret.
      environment = lib.optionalAttrs writes { HOLYARRS_TV_WRITES = "1"; };
      serviceConfig = {
        ExecStart = lib.concatStringsSep " " ([ command ] ++ arguments);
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
