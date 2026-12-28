# OpenLoco, and how vex-gog sets Chris Sawyer's Locomotion up for it (when
# vex.gog is on too). Without vex.gog, it finds Steam's and Heroic's copies
# itself, and asks for the directory of any other.
{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.vex.openloco;
in
{
  options.vex.openloco = {
    enable = lib.mkEnableOption "OpenLoco, an open-source engine for Chris Sawyer's Locomotion (you need the game's files)";
    package = lib.mkOption {
      type = lib.types.package;
      # Older ones are 32-bit, and crash on GNOME.
      default =
        if lib.versionAtLeast (lib.getVersion pkgs.openloco) "26.12" then
          pkgs.openloco
        else
          pkgs.callPackage ../../pkgs/openloco { };
      defaultText = lib.literalExpression "pkgs.openloco, or 26.12 where that is older";
      description = "The openloco package to use.";
    };
  };

  config = {
    environment.systemPackages = lib.mkIf cfg.enable [ cfg.package ];

    # Also while off, so vex-gog can say the game has this module.
    vex.contrib.gog.games.chris_sawyers_locomotion = {
      inherit (cfg) enable;
      module = "openloco";
      play = lib.getExe' cfg.package "OpenLoco";
      id = "chris_sawyers_locomotion";
      setup = ''
        if [ -z "$(find "$1" -ipath "$1/data/g1.dat" -print -quit)" ]; then
          echo "Data/g1.DAT not found in $1" >&2
          exit 1
        fi

        # OpenLoco writes the setting empty when it has not found a game yet.
        conf="''${XDG_CONFIG_HOME:-$HOME/.config}/OpenLoco/openloco.yml"
        if grep -qsE "^loco_install_path: *[^ \"']|^loco_install_path: *[\"'][^\"']" "$conf"; then
          echo "Keeping the game directory set in $conf"
        else
          mkdir -p "$(dirname "$conf")"
          touch "$conf"
          others=$(sed '/^loco_install_path:/d' "$conf")
          {
            [ -z "$others" ] || printf '%s\n' "$others"
            printf "loco_install_path: '%s'\n" "$(printf %s "$1" | sed "s/'/'''/g")"
          } > "$conf"
        fi
        echo "OpenLoco is set up; it keeps its saves and settings in $(dirname "$conf")"
      '';
    };
  };
}
