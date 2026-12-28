# OpenRCT2, and how vex-gog sets RollerCoaster Tycoon 1 and 2 up for it (when
# vex.gog is on too). Without vex.gog, it finds Steam's copy itself, and asks
# where any other is.
{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.vex.openrct2;

  # Both games run in the one engine: it needs RCT2's files, and adds RCT1's
  # parks and scenery to them.
  game =
    {
      id,
      key,
      file,
      note ? "",
    }:
    {
      inherit (cfg) enable;
      inherit id;
      module = "openrct2";
      play = lib.getExe' cfg.package "openrct2";
      setup = ''
        if [ -z "$(find "$1" -ipath "$1/data/${file}" -print -quit)" ]; then
          echo "Data/${file} not found in $1" >&2
          exit 1
        fi

        # OpenRCT2 writes the setting empty when it has no such game yet.
        ini="''${XDG_CONFIG_HOME:-$HOME/.config}/OpenRCT2/config.ini"
        if grep -qsE '^${key} *= *("[^"]|[^" ])' "$ini"; then
          echo "Keeping the ${key} set in $ini"
        else
          mkdir -p "$(dirname "$ini")"
          touch "$ini"
          grep -q '^\[general\]' "$ini" || printf '[general]\n' >> "$ini"
          # Once for the ini file's quotes, once for sed's.
          value=$(printf %s "$1" | sed 's/[\\"]/\\&/g' | sed 's/[\\&/]/\\&/g')
          sed -i -e '/^${key} *=/d' -e "s/^\[general\].*/&\n${key} = \"$value\"/" "$ini"
        fi
        echo "OpenRCT2 is set up; it keeps its saves and settings in $(dirname "$ini")"
        ${note}
      '';
    };
in
{
  options.vex.openrct2 = {
    enable = lib.mkEnableOption "OpenRCT2, an open-source engine for RollerCoaster Tycoon 1 and 2 (you need RCT2's files)";
    package = lib.mkPackageOption pkgs "openrct2" { };
  };

  config = {
    environment.systemPackages = lib.mkIf cfg.enable [ cfg.package ];

    # Also while off, so vex-gog can say the games have this module.
    vex.contrib.gog.games = {
      rollercoaster_tycoon_2 = game {
        id = "rollercoaster_tycoon_2";
        key = "game_path";
        file = "g1.dat";
      };
      rollercoaster_tycoon_deluxe = game {
        id = "rollercoaster_tycoon_deluxe";
        key = "rct1_path";
        file = "csg1.dat";
        note = ''echo "Its parks are in OpenRCT2's list of scenarios, which needs RollerCoaster Tycoon 2 as well"'';
      };
    };
  };
}
