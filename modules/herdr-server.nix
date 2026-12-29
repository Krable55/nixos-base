# Persistent Herdr server for kyle, started at boot (see also the Pi's own
# unit in pi4-remote-access.nix).
{ config, pkgs, lib, ... }:
{
  options.custom.herdr-server.enable =
    lib.mkEnableOption "a persistent Herdr server for kyle";

  config = lib.mkIf config.custom.herdr-server.enable {
    users.users.kyle.linger = true;

    systemd.user.services.herdr = {
      description = "Persistent Herdr default session";
      wantedBy = [ "default.target" ];
      # User units are installed globally, but only kyle owns this session.
      unitConfig.ConditionUser = "kyle";
      environment = {
        PATH = lib.mkForce "/run/wrappers/bin:/etc/profiles/per-user/kyle/bin:/run/current-system/sw/bin";
        SHELL = "${pkgs.bashInteractive}/bin/bash";
      };
      serviceConfig = {
        ExecStart = "${pkgs.herdr}/bin/herdr --session default server";
        WorkingDirectory = "%h";
        Restart = "on-failure";
        RestartSec = 5;
      };
    };
  };
}
