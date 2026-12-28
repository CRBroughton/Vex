# Free games that only need installing: one switch each. Games that need more
# than that have a module of their own (see modules/unciv).
{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.vex.games;

  # Option names, and the package each installs.
  games = {
    endlessSky = {
      package = pkgs.endless-sky;
      description = "Endless Sky, space trading and combat";
    };
    mindustry = {
      package = pkgs.mindustry;
      description = "Mindustry, factory building and tower defence";
    };
    openttd = {
      package = pkgs.openttd;
      description = "OpenTTD, a transport company game";
    };
    shatteredPixelDungeon = {
      package = pkgs.shattered-pixel-dungeon;
      description = "Shattered Pixel Dungeon, a roguelike of short runs";
    };
  };
in
{
  options.vex.games = {
    enable = lib.mkEnableOption "the free games switched on below";
  }
  // lib.mapAttrs (_: game: lib.mkEnableOption game.description) games;

  config = lib.mkIf cfg.enable {
    environment.systemPackages = lib.mapAttrsToList (_: game: game.package) (
      lib.filterAttrs (name: _: cfg.${name}) games
    );
  };
}
