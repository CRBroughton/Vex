{ config, lib, ... }:

let
  cfg = config.vex.gaming;
in
{
  options.vex.gaming = {
    enable = lib.mkEnableOption "gaming: Steam, GameMode and gamescope";

    steam = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Whether to install Steam (with Proton for Windows games).";
    };

    remotePlay = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Whether to open the firewall for Steam Remote Play (streaming to another device).";
    };
  };

  config = lib.mkIf cfg.enable {
    programs = {
      steam = lib.mkIf cfg.steam {
        enable = true;
        remotePlay.openFirewall = cfg.remotePlay;
      };
      gamemode.enable = true;
      gamescope.enable = true;
    };
    # Steam is unfree: say so, for when only listed unfree packages are allowed.
    vex.contrib.unfree.packages = lib.optionals cfg.steam [
      "steam"
      "steam-unwrapped"
    ];
  };
}
