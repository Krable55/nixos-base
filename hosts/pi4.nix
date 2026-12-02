{ pkgs, lib, ... }:
{
  imports = [
    ../modules/common.nix
    ../hardware/pi4.nix
    ../modules/pi4-remote-access.nix
    ../modules/pi4-zeroclaw-account.nix
    ../modules/pi4-couch-tv.nix
    ../modules/pi4-syslog-receiver.nix
  ];

  # NAS A1: receive tower (192.168.50.154) syslog over UDP 514.
  services.syslogReceiver = { enable = true; allowedSource = "192.168.50.154"; name = "tower"; };

  networking.hostName = "pi4";
  nixpkgs.config.allowUnfreePredicate = pkg: lib.getName pkg == "claude-code";
  environment.systemPackages = [ pkgs.bun pkgs.claude-code pkgs.codex ];
  # NetworkManager supplies Ethernet DHCP; no Wi-Fi credentials in the image.
  networking.networkmanager.enable = true;

  # Fresh installation, not a migration of a fleet VM's stateful services.
  system.stateVersion = "26.05";
}
