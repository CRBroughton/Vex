{ config, lib, ... }:

let
  cfg = config.vex.desktop;
in
{
  imports = [
    ./niri.nix
    ./noctalia.nix
  ];

  options.vex.desktop = {
    enable = lib.mkEnableOption "the Vex desktop session (niri + noctalia)";

    wallpaper = lib.mkOption {
      type = lib.types.path;
      default = ./niri-assets/wallpaper.jpg;
      description = "Wallpaper shown by Noctalia. If you change it, consider setting vex.desktop.niri.accentColor to match.";
    };
  };

  config = lib.mkIf cfg.enable {
    vex.desktop.niri.enable = true;
    vex.desktop.noctalia.enable = true;
  };
}
