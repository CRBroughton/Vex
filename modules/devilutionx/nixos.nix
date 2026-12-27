# DevilutionX, and how vex-gog sets Diablo up for it (when vex.gog is on too).
# Without vex.gog, it takes the .mpq files of a CD or another shop's copy from
# ~/.local/share/diasurgical/devilution.
{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.vex.devilutionx;
in
{
  options.vex.devilutionx = {
    enable = lib.mkEnableOption "DevilutionX, an engine for Diablo and Hellfire (you need the game's files)";
    package = lib.mkPackageOption pkgs "devilutionx" { };
  };

  config = {
    environment.systemPackages = lib.mkIf cfg.enable [ cfg.package ];

    # Its licence forbids selling it.
    vex.contrib.unfree.packages = lib.mkIf cfg.enable [ "devilutionx" ];

    # Also while off, so vex-gog can say Diablo has this module.
    vex.contrib.gog.games.diablo = {
      inherit (cfg) enable;
      module = "devilutionx";
      # Asks which of the two to play, when Hellfire is there.
      play = lib.getExe' cfg.package "devilutionx";
      id = "diablo";
      setup = ''
        data="''${XDG_DATA_HOME:-$HOME/.local/share}/diasurgical/devilution"
        mkdir -p "$data"

        # Hellfire's are in a directory of their own, but have to be with
        # Diablo's.
        for name in diabdat hellfire hfmonk hfmusic hfvoice; do
          file=$(find "$1" -type f -iname "$name.mpq" -size +0 -print -quit)
          if [ -z "$file" ]; then
            [ "$name" != diabdat ] || {
              echo "diabdat.mpq not found in $1" >&2
              exit 1
            }
          elif [ -e "$data/$name.mpq" ] && [ ! -L "$data/$name.mpq" ]; then
            echo "Keeping your own $data/$name.mpq"
          else
            ln -sfn "$file" "$data/$name.mpq"
          fi
        done
        echo "DevilutionX is set up; it keeps its saves and settings in $data"
      '';
    };
  };
}
