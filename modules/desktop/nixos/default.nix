{ config, lib, ... }:

let
  cfg = config.vex.desktop;
in
{
  imports = [
    ./niri.nix
    ./noctalia.nix
  ];

  options.vex.desktop.enable = lib.mkEnableOption "the Vex desktop session (niri + noctalia)";

  config = lib.mkIf cfg.enable {
    vex.desktop.niri.enable = true;
    vex.desktop.noctalia.enable = true;
  };
}
