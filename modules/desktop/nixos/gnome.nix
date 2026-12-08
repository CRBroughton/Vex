{ config, lib, ... }:

let
  cfg = config.vex.desktop.gnome;
in
{
  options.vex.desktop.gnome = {
    enable = lib.mkEnableOption "GNOME as the desktop session, with GDM to log in";
  };

  config = lib.mkIf cfg.enable {
    services.desktopManager.gnome.enable = true;
    services.displayManager.gdm.enable = true;
    environment.sessionVariables.NIXOS_OZONE_WL = "1";
  };
}
