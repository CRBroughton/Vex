{ config, lib, ... }:

let
  cfg = config.vex.desktop;
in
{
  imports = [
    ./niri.nix
    ./noctalia.nix
    ./plasma.nix
    ./gnome.nix
  ];

  options.vex.desktop = {
    enable = lib.mkEnableOption "a desktop session (niri + noctalia unless environment says otherwise)";

    environment = lib.mkOption {
      type = lib.types.enum [
        "niri"
        "plasma"
        "gnome"
      ];
      default = "niri";
      description = ''
        Which desktop: "niri" (Vex's own: the niri tiling compositor with the
        noctalia shell), "plasma" (KDE Plasma 6) or "gnome" (GNOME). Each
        user's Home Manager desktop settings follow the machine's choice.
      '';
    };
  };

  config = lib.mkIf cfg.enable {
    vex.desktop.niri.enable = cfg.environment == "niri";
    vex.desktop.noctalia.enable = cfg.environment == "niri";
    vex.desktop.plasma.enable = cfg.environment == "plasma";
    vex.desktop.gnome.enable = cfg.environment == "gnome";
  };
}
