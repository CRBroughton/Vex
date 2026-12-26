{ config, lib, ... }:

let
  cfg = config.vex.tailscale;
in
{
  options.vex.tailscale = {
    enable = lib.mkEnableOption "Tailscale, the private network the fleet's machines and the Vex server talk over";

    authKeyFile = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "/run/agenix/tailscale-auth-key";
      description = ''
        Absolute path to a Tailscale auth key (e.g. an agenix secret), so the
        machine joins the tailnet on first boot without an interactive login.
        Kept out of the Nix store. Leave null to run `tailscale up` by hand.
      '';
    };

    extraUpFlags = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      example = [ "--advertise-tags=tag:fleet" ];
      description = "Extra flags passed to `tailscale up`.";
    };
  };

  config = lib.mkIf cfg.enable {
    services.tailscale = {
      enable = true;
      # Lets direct (peer-to-peer) connections through instead of relaying.
      openFirewall = true;
      authKeyFile = lib.mkIf (cfg.authKeyFile != null) cfg.authKeyFile;
      inherit (cfg) extraUpFlags;
    };
  };
}
