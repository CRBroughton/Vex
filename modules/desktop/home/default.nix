{
  config,
  lib,
  osConfig ? null,
  ...
}:

let
  cfg = config.vex.desktop;
  # On VexOS the machine picks the desktop; Home Manager on its own has niri.
  environment = if osConfig == null then "niri" else osConfig.vex.desktop.environment or "niri";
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
    # niri and noctalia's settings; Plasma and GNOME keep their own.
    vex.desktop.niri.enable = environment == "niri";
    vex.desktop.noctalia.enable = environment == "niri";
  };
}
