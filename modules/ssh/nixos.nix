{ config, lib, ... }:

let
  cfg = config.vex.ssh;
in
{
  options.vex.ssh = {
    enable = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = ''
        Whether to run the SSH server, keys only. Every fleet machine runs it:
        vex join installs over it and admins reach machines with it.
      '';
    };

    passwordLogin = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = ''
        Whether SSH accepts passwords (and keyboard-interactive logins). Off:
        a machine on the internet gets password guesses all day.
      '';
    };

    rootLogin = lib.mkOption {
      type = lib.types.enum [
        "keys"
        "no"
      ];
      default = "keys";
      description = ''
        Whether root may log in over SSH: "keys" (by key only; vex join and
        admins use it) or "no".
      '';
    };

    openFirewall = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Whether to open the SSH port to every network, not just the tailnet.";
    };
  };

  config = lib.mkIf cfg.enable {
    services.openssh = {
      enable = true;
      inherit (cfg) openFirewall;
      settings = {
        PasswordAuthentication = cfg.passwordLogin;
        KbdInteractiveAuthentication = cfg.passwordLogin;
        PermitRootLogin = if cfg.rootLogin == "keys" then "prohibit-password" else "no";
      };
    };
  };
}
