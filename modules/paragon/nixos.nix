# DAOParagonEngine, and how vex-gog sets Dragon Age: Origins up for it (when
# vex.gog is on too). Without vex.gog, it finds Steam's and Heroic's copies
# itself; paragon-launcher chooses any other.
{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.vex.paragon;
in
{
  options.vex.paragon = {
    enable = lib.mkEnableOption "Paragon, a young open-source engine for Dragon Age: Origins (you need the game's files)";
    package = lib.mkOption {
      type = lib.types.package;
      default = pkgs.callPackage ../../pkgs/paragon { };
      defaultText = lib.literalExpression "pkgs.callPackage ../../pkgs/paragon { }";
      description = "The paragon package to use.";
    };
  };

  config = {
    environment.systemPackages = lib.mkIf cfg.enable [ cfg.package ];

    assertions = [
      {
        assertion = cfg.enable -> pkgs.stdenv.hostPlatform.isx86_64;
        message = "vex.paragon: there is only an x86_64 build of it.";
      }
    ];

    # Also while off, so vex-gog can say the game has this module.
    vex.contrib.gog.games.dragon_age_origins = {
      inherit (cfg) enable;
      module = "paragon";
      # GOG's copy, whatever other one paragon would find.
      play = toString (
        pkgs.writeShellScript "play-dragon-age-origins" ''
          export PARAGON_GAME="''${XDG_DATA_HOME:-$HOME/.local/share}/gog/dragon_age_origins"
          exec ${lib.getExe' cfg.package "paragon"}
        ''
      );
      id = "dragon_age_origins";
      setup = ''
        if [ ! -d "$1/packages/core" ]; then
          echo "packages/core not found in $1" >&2
          exit 1
        fi

        # For paragon and paragon-launcher started on their own.
        ini="''${XDG_DATA_HOME:-$HOME/.local/share}/paragon/paragon.ini"
        if ! grep -qsE '^[[:space:]]*GameDir[[:space:]]*=' "$ini"; then
          mkdir -p "$(dirname "$ini")"
          if grep -qs '^\[Launcher\]' "$ini"; then
            sed -i "/^\[Launcher\]/a GameDir = $(printf %s "$1" | sed 's/[\\&/]/\\&/g')" "$ini"
          else
            printf '[Launcher]\nGameDir = %s\n' "$1" >> "$ini"
          fi
        fi
        echo "Paragon is set up; for display settings: paragon-launcher"
        echo "It is young: save often. Saves are in ~/Documents/BioWare/Dragon Age"
      '';
    };
  };
}
