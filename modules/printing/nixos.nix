{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.vex.printing;
  drivers = {
    gutenprint = pkgs.gutenprint; # many Canon, Epson, HP, …
    hplip = pkgs.hplip; # HP
    brlaser = pkgs.brlaser; # Brother lasers
    epson-escpr = pkgs.epson-escpr; # Epson inkjets
    epson-escpr2 = pkgs.epson-escpr2; # newer Epson inkjets
    cnijfilter2 = pkgs.cnijfilter2; # Canon PIXMA
    splix = pkgs.splix; # Samsung lasers
  };
in
{
  options.vex.printing = {
    enable = lib.mkEnableOption "printing (CUPS)";

    drivers = lib.mkOption {
      type = lib.types.listOf (lib.types.enum (builtins.attrNames drivers));
      default = [ ];
      example = [ "brlaser" ];
      description = ''
        Printer drivers, for printers that do not print driverless (most
        network printers from the last ten years do): gutenprint, hplip,
        brlaser, epson-escpr, epson-escpr2, cnijfilter2, splix.
      '';
    };

    discover = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Whether to find printers on the local network by themselves (mDNS).";
    };
  };

  config = lib.mkIf cfg.enable {
    services.printing = {
      enable = true;
      drivers = map (d: drivers.${d}) cfg.drivers;
    };
    services.avahi = lib.mkIf cfg.discover {
      enable = true;
      nssmdns4 = true;
      openFirewall = true;
    };
  };
}
