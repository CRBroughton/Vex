# Augustus, and how vex-gog sets Caesar III up for it (when vex.gog is on
# too). Without vex.gog, it asks where the game is.
{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.vex.augustus;
in
{
  options.vex.augustus = {
    enable = lib.mkEnableOption "Augustus, an open-source engine for Caesar III (you need the game's files)";
    package = lib.mkPackageOption pkgs "augustus" { };
  };

  config = {
    environment.systemPackages = lib.mkIf cfg.enable [ cfg.package ];

    # Also while off, so vex-gog can say the game has this module.
    vex.contrib.gog.games.caesar_3 = {
      inherit (cfg) enable;
      module = "augustus";
      play = lib.getExe' cfg.package "augustus";
      id = "caesar_3";
      setup = ''
        if [ -z "$(find "$1" -maxdepth 1 -iname c3.eng -print -quit)" ]; then
          echo "c3.eng not found in $1" >&2
          exit 1
        fi

        # Only the directory, with no newline: Augustus takes the file as it is.
        file="''${XDG_DATA_HOME:-$HOME/.local/share}/augustus/augustus/data_dir.txt"
        if [ -s "$file" ]; then
          echo "Keeping the game directory set in $file"
        else
          mkdir -p "$(dirname "$file")"
          printf %s "$1" > "$file"
        fi
        echo "Augustus is set up; it keeps its saves with the game's files, in $(cat "$file")"
      '';
    };
  };
}
