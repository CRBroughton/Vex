{ config, lib, ... }:

let
  cfg = config.vex.desktop.plasma;
in
{
  options.vex.desktop.plasma = {
    enable = lib.mkEnableOption "KDE Plasma 6 as the desktop session, with SDDM to log in";
  };

  config = lib.mkIf cfg.enable {
    services.desktopManager.plasma6.enable = true;
    services.displayManager.sddm = {
      enable = true;
      wayland.enable = true;
    };
    environment.sessionVariables.NIXOS_OZONE_WL = "1";
  };
}
