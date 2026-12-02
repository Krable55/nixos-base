# Source-restricted UDP syslog receiver (reusable).
# Accepts syslog only from `allowedSource`, writes one rotated file per module
# instance. pi4's own logs stay in journald.
{ config, lib, pkgs, ... }:
let
  cfg = config.services.syslogReceiver;
in
{
  options.services.syslogReceiver = {
    enable = lib.mkEnableOption "source-restricted UDP syslog receiver";
    allowedSource = lib.mkOption {
      type = lib.types.str;
      example = "192.168.50.154";
      description = "Only this IPv4 address may send syslog (firewall + rsyslog filter).";
    };
    name = lib.mkOption {
      type = lib.types.str;
      default = "remote";
      description = "Log subdirectory name under logRoot.";
    };
    port = lib.mkOption { type = lib.types.port; default = 514; };
    logRoot = lib.mkOption { type = lib.types.path; default = "/var/log/remote"; };
    maxSize = lib.mkOption { type = lib.types.str; default = "50M"; };
    rotate = lib.mkOption { type = lib.types.int; default = 14; };
  };

  config = lib.mkIf cfg.enable (
    let
      logDir = "${cfg.logRoot}/${cfg.name}";
      rule = "-p udp -s ${cfg.allowedSource} --dport ${toString cfg.port} -j nixos-fw-accept";
    in
    {
      services.rsyslogd = {
        enable = true;
        # No /var/log/{messages,warn,...}; local logs stay in journald.
        defaultConfig = "";
        extraConfig = ''
          module(load="imudp")
          ruleset(name="${cfg.name}") {
            if $fromhost-ip == "${cfg.allowedSource}" then {
              action(type="omfile" file="${logDir}/syslog.log"
                     template="RSYSLOG_FileFormat"
                     dirCreateMode="0750" fileCreateMode="0640")
            }
            stop
          }
          input(type="imudp" port="${toString cfg.port}" ruleset="${cfg.name}")
        '';
      };

      # Keep journald from copying pi4's own journal into rsyslog.
      services.journald.forwardToSyslog = lib.mkForce false;

      # Source-restricted; -I because nixos-fw ends in nixos-fw-log-refuse.
      networking.firewall.extraCommands = "iptables -w -I nixos-fw 1 ${rule}";
      networking.firewall.extraStopCommands = "iptables -w -D nixos-fw ${rule} || true";

      services.logrotate.settings."${cfg.name}-syslog" = {
        files = "${logDir}/*.log";
        frequency = "daily";
        maxsize = cfg.maxSize;
        rotate = cfg.rotate;
        compress = true;
        delaycompress = true;
        missingok = true;
        notifempty = true;
        postrotate = "${pkgs.systemd}/bin/systemctl kill -s HUP syslog.service";
      };
    }
  );
}
