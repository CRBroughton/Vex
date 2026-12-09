{ config, lib, ... }:

let
  cfg = config.vex.calendar;
in
{
  options.vex.calendar = {
    enable = lib.mkEnableOption "a calendar and contacts server (Radicale, CalDAV and CardDAV)";

    usersFile = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "/run/agenix/calendar-users";
      description = ''
        Absolute path to who may sign in: htpasswd lines with bcrypt
        passwords (htpasswd -nB craig), an agenix secret owned by the
        radicale user. Kept out of the Nix store.
      '';
    };

    port = lib.mkOption {
      type = lib.types.port;
      default = 5232;
      description = "The port it serves on. Calendars are at http://<host>:<port>/.";
    };

    open = lib.mkOption {
      type = lib.types.enum [
        "tailnet"
        "everywhere"
      ];
      default = "tailnet";
      description = ''
        Who may reach it: "tailnet" (your devices on Tailscale) or
        "everywhere" (the local network too). Plain HTTP: "everywhere" sends
        passwords unencrypted on your network.
      '';
    };
  };

  config = lib.mkIf cfg.enable {
    assertions = [
      {
        assertion = cfg.usersFile != null;
        message = "vex.calendar needs a usersFile: who may sign in.";
      }
    ];

    services.radicale = {
      enable = true;
      settings = {
        server.hosts = [
          "0.0.0.0:${toString cfg.port}"
          "[::]:${toString cfg.port}"
        ];
        auth = {
          type = "htpasswd";
          htpasswd_filename = cfg.usersFile;
          htpasswd_encryption = "bcrypt";
        };
        # Each person sees only their own calendars.
        rights.type = "owner_only";
        # Back this up (vex.backups.paths) to keep your calendars.
        storage.filesystem_folder = "/var/lib/radicale/collections";
      };
    };

    vex.contrib.firewall =
      let
        ports.tcp = [ cfg.port ];
      in
      if cfg.open == "everywhere" then ports else { interfaces.tailscale0 = ports; };
  };
}
