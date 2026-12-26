{ config, lib, ... }:

let
  cfg = config.vex.syncthing;
  # Syncing (22000 TCP and QUIC) and local discovery (21027 UDP).
  ports = {
    tcp = [ 22000 ];
    udp = [
      22000
      21027
    ];
  };
in
{
  options.vex.syncthing = {
    enable = lib.mkEnableOption "Syncthing, keeping folders in sync between machines";

    user = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "craig";
      description = "Whose files: Syncthing runs as this user, in their home. Set its folders up at http://127.0.0.1:8384.";
    };

    open = lib.mkOption {
      type = lib.types.enum [
        "tailnet"
        "everywhere"
      ];
      default = "tailnet";
      description = ''
        Where other devices may reach it: "tailnet" (fleet machines; others
        go through Syncthing's relays) or "everywhere" (direct on the local
        network too).
      '';
    };
  };

  config = lib.mkIf cfg.enable {
    assertions = [
      {
        assertion = cfg.user != null;
        message = "vex.syncthing needs a user to run as.";
      }
    ];

    services.syncthing = {
      enable = true;
      user = lib.mkIf (cfg.user != null) cfg.user;
      group = "users";
      dataDir = lib.mkIf (cfg.user != null) "/home/${toString cfg.user}";
      # Folders and devices are set up in its web interface, not here.
      overrideFolders = false;
      overrideDevices = false;
    };

    vex.contrib.firewall =
      if cfg.open == "everywhere" then ports else { interfaces.tailscale0 = ports; };
  };
}
