# Unciv, a free remake of Civilization V: it needs no other game's files.
{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.vex.unciv;

  # It keeps its saves in the directory it is started from, so they would
  # depend on where that is.
  unciv = pkgs.symlinkJoin {
    inherit (cfg.package) name;
    paths = [ cfg.package ];
    nativeBuildInputs = [ pkgs.makeWrapper ];
    postBuild = ''
      wrapProgram $out/bin/unciv \
        --run 'data="''${XDG_DATA_HOME:-$HOME/.local/share}/Unciv"; mkdir -p "$data"' \
        --add-flags '"--data-dir=$data"'
    '';
  };
in
{
  options.vex.unciv = {
    enable = lib.mkEnableOption "Unciv, a free remake of Civilization V";
    package = lib.mkPackageOption pkgs "unciv" { };
  };

  config = lib.mkIf cfg.enable {
    environment.systemPackages = [ unciv ];
  };
}
