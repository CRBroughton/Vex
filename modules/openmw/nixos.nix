# OpenMW, and how vex-gog sets Morrowind up for it (when vex.gog is on too).
# Without vex.gog, openmw-wizard imports the game from anywhere else.
{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.vex.openmw;
in
{
  options.vex.openmw = {
    enable = lib.mkEnableOption "OpenMW, an open-source engine for Morrowind (you need the game's files)";
    package = lib.mkPackageOption pkgs "openmw" { };
  };

  config = {
    environment.systemPackages = lib.mkIf cfg.enable [ cfg.package ];

    # Also while off, so vex-gog can say Morrowind needs this module.
    vex.contrib.gog.games.morrowind = {
      inherit (cfg) enable;
      module = "openmw";
      play = lib.getExe' cfg.package "openmw";
      # GOG's own name ends in _game; its older one did not.
      id = "the_elder_scrolls_iii_morrowind_goty_edition(_game)?";
      setup = ''
        conf="''${XDG_CONFIG_HOME:-$HOME/.config}/openmw/openmw.cfg"

        # Where the files are differs between GOG's installers.
        esm=$(find "$1" -type f -iname Morrowind.esm -print -quit)
        ini=$(find "$1" -type f -iname Morrowind.ini -print -quit)
        if [ -z "$esm" ] || [ -z "$ini" ]; then
          echo "Morrowind.esm or Morrowind.ini not found in $1" >&2
          exit 1
        fi
        data=$(dirname "$esm")

        new=$(mktemp)
        trap 'rm -f "$new"' EXIT
        {
          echo "data=\"$data\""
          for name in Morrowind Tribunal Bloodmoon; do
            file=$(find "$data" -maxdepth 1 -iname "$name.esm" -print -quit)
            [ -z "$file" ] || echo "content=$(basename "$file")"
          done
        } > "$new"

        # Adds the settings and archives OpenMW needs from Morrowind.ini.
        ${lib.getExe' cfg.package "openmw-iniimporter"} --ini "$ini" --cfg "$new" --output "$new"

        mkdir -p "$(dirname "$conf")"
        if [ -e "$conf" ]; then
          cp --backup=numbered "$conf" "$conf.bak"
          echo "Your old openmw.cfg is now $conf.bak"
        fi
        install -m 644 "$new" "$conf"
        # Or the launcher starts by offering its installation wizard.
        launcher="$(dirname "$conf")/launcher.cfg"
        if [ ! -e "$launcher" ]; then
          printf '[General]\nfirstrun=false\n' > "$launcher"
        else
          sed -i 's/^firstrun=true$/firstrun=false/' "$launcher"
        fi
        echo "OpenMW is set up; for settings and mods: openmw-launcher"
      '';
    };
  };
}
