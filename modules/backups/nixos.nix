{ config, lib, ... }:

let
  cfg = config.vex.backups;
in
{
  options.vex.backups = {
    enable = lib.mkEnableOption "backups with restic, on a schedule";

    repository = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "sftp:backup@nas:/srv/restic/laptop";
      description = ''
        Where the backups go, as restic names it: a path, sftp:host:/path,
        s3:…, b2:…, rest:…. Each machine wants its own.
      '';
    };

    passwordFile = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "/run/agenix/restic-password";
      description = "Absolute path to the repository's password (an agenix secret); kept out of the Nix store.";
    };

    environmentFile = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "/run/agenix/restic-env";
      description = "Absolute path to a file of KEY=value lines restic reads, e.g. AWS_ACCESS_KEY_ID for s3.";
    };

    rcloneConfigFile = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "/run/agenix/rclone-config";
      description = ''
        Absolute path to an rclone config (an agenix secret), for a
        repository of rclone:<remote>:<path>: Google Drive, Dropbox,
        OneDrive and the other places rclone reaches. Make it with
        rclone config on your own computer.
      '';
    };

    paths = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ "/home" ];
      description = "What to back up.";
    };

    exclude = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [
        "/home/*/.cache"
        "/home/*/.local/share/Trash"
        "**/node_modules"
        "**/target"
      ];
      description = "Patterns to leave out (restic --exclude).";
    };

    schedule = lib.mkOption {
      type = lib.types.str;
      default = "daily";
      example = "*-*-* 03:00:00";
      description = "When to back up (systemd OnCalendar). A missed run happens at next boot.";
    };

    keep = {
      daily = lib.mkOption {
        type = lib.types.ints.unsigned;
        default = 7;
        description = "Daily backups to keep.";
      };
      weekly = lib.mkOption {
        type = lib.types.ints.unsigned;
        default = 4;
        description = "Weekly backups to keep.";
      };
      monthly = lib.mkOption {
        type = lib.types.ints.unsigned;
        default = 6;
        description = "Monthly backups to keep.";
      };
    };
  };

  config = lib.mkIf cfg.enable {
    assertions = [
      {
        assertion = cfg.repository != null && cfg.passwordFile != null;
        message = "vex.backups needs a repository and a passwordFile.";
      }
      {
        assertion = lib.hasPrefix "rclone:" (toString cfg.repository) -> cfg.rcloneConfigFile != null;
        message = "vex.backups: an rclone: repository needs an rcloneConfigFile.";
      }
    ];

    services.restic.backups.vex = {
      inherit (cfg)
        repository
        passwordFile
        environmentFile
        paths
        exclude
        ;
      rcloneConfigFile = lib.mkIf (cfg.rcloneConfigFile != null) cfg.rcloneConfigFile;
      initialize = true;
      timerConfig = {
        OnCalendar = cfg.schedule;
        Persistent = true;
        RandomizedDelaySec = "30m";
      };
      pruneOpts = [
        "--keep-daily ${toString cfg.keep.daily}"
        "--keep-weekly ${toString cfg.keep.weekly}"
        "--keep-monthly ${toString cfg.keep.monthly}"
      ];
    };
  };
}
