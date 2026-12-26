# vex.gog and vex.openmw on plain NixOS machines (vex.lib.machine, no
# fleet): vex-gog lists the user's library, downloads, unpacks, and sets up
# Morrowind. GOG, the installer and the menu are stand-ins;
# openmw-iniimporter is the real one.
#
#   nix build .#checks.x86_64-linux.gog -L
{ pkgs, self }:

let
  # An account with three games. Downloads leave what GOG's installer comes
  # as, or nothing for a game not owned.
  lgogdownloader = pkgs.writeShellScriptBin "lgogdownloader" ''
    printf '%s\n' "$@" > "$HOME/args"
    case "$1" in
      --check-login-status) [ ! -e "$HOME/signed-out" ]; exit ;;
      --list)
        echo x >> "$HOME/lists"
        echo "the_elder_scrolls_iii_morrowind_goty_edition_game [2]"
        echo "+> morrowind_dlc"
        echo "fallout_game"
        echo "stardew_valley"
        exit
        ;;
      --download) [ ! -e "$HOME/not-owned" ] || exit 0 ;;
      *) exit 0 ;;
    esac
    while [ $# -gt 1 ]; do
      [ "$1" != --directory ] || dir=$2
      shift
    done
    mkdir -p "$dir/game"
    touch "$dir/game/setup_game.exe" "$dir/game/setup_game-1.bin"
  '';

  innoextract = pkgs.writeShellScriptBin "innoextract" ''
    [ ! -e "$HOME/broken-installer" ] || exit 1
    while [ $# -gt 1 ]; do
      [ "$1" != --output-dir ] || out=$2
      shift
    done
    [ -f "$1" ] || exit 1
    mkdir -p "$out/app/Data Files"
    touch "$out/app/Data Files/"{Morrowind,Tribunal,Bloodmoon}.{esm,bsa}
    printf '[Archives]\r\nArchive 0=Tribunal.bsa\r\nArchive 1=Bloodmoon.bsa\r\n[Weather]\r\nSunrise Time=6\r\n' \
      > "$out/app/Morrowind.ini"
  '';

  # Chooses the line that has $PICK in it.
  fzf = pkgs.writeShellScriptBin "fzf" ''grep -- "$PICK"'';

  # The vex-gog of a machine with these modules.
  vexGog =
    modules:
    let
      machine = self.inputs.nixpkgs.lib.nixosSystem {
        modules = [
          {
            nixpkgs.hostPlatform = pkgs.stdenv.hostPlatform.system;
            nixpkgs.overlays = [
              (_: _: {
                inherit innoextract fzf;
                lgogdownloader = lgogdownloader // {
                  version = "3.21";
                };
              })
            ];
            system.stateVersion = "25.05";
          }
          (self.lib.machine (builtins.toFile "vex.json" (builtins.toJSON { inherit modules; })))
        ];
      };
    in
    pkgs.lib.findFirst (
      p: (p.name or "") == "vex-gog"
    ) (throw "vex-gog is not installed") machine.config.environment.systemPackages;

  withOpenmw = vexGog {
    gog.language = "de,en";
    openmw = { };
  };
  withoutOpenmw = vexGog { gog = { }; };
in
pkgs.runCommand "vex-gog-test"
  {
    nativeBuildInputs = [
      withOpenmw
      pkgs.fish
      pkgs.util-linux
    ];
  }
  ''
    fail() { echo "FAILED: $*" >&2; exit 1; }
    refuses() { ! "$@" || fail "should be refused: $*"; }
    fresh() { export HOME=$TMPDIR/$1; mkdir -p "$HOME"; }
    has() { grep -qE -- "$1" <<< "$2" || fail "no \"$1\" in: $2"; }
    games=.local/share/gog
    game=$games/morrowind
    conf=.config/openmw/openmw.cfg

    echo "== login, in the browser"
    fresh login
    mkdir -p "$HOME/.cache/vex-gog"
    touch "$HOME/.cache/vex-gog/library"
    vex-gog login
    grep -qx -e --browser-login "$HOME/args" || fail "not the browser login"
    [ ! -e "$HOME/.cache/vex-gog/library" ] || fail "kept another account's library"

    echo "== list: what Vex can set up, no DLC, and kept for a day"
    fresh list
    list=$(vex-gog list)
    has '^morrowind +ready to play with openmw$' "$list"
    has '^fallout_game *$' "$list"
    [ "$(wc -l <<< "$list")" = 3 ] || fail "not three games: $list"
    vex-gog list > /dev/null
    [ "$(wc -l < "$HOME/lists")" = 1 ] || fail "asked GOG again"
    vex-gog list --refresh > /dev/null
    touch -d "2 days ago" "$HOME/.cache/vex-gog/library"
    vex-gog list > /dev/null
    [ "$(wc -l < "$HOME/lists")" = 3 ] || fail "did not ask GOG again"

    echo "== signed out"
    fresh signed-out
    touch "$HOME/signed-out"
    refuses vex-gog list

    echo "== tab completion does not ask GOG"
    fresh complete
    [ "$(vex-gog _names)" = morrowind ] || fail "names without a library"
    [ ! -e "$HOME/args" ] || fail "asked GOG"
    vex-gog list > /dev/null
    [ "$(vex-gog _names | tr '\n' ' ')" = "fallout_game morrowind stardew_valley " ] || fail "names"
    done=$(fish -c 'source ${withOpenmw}/share/fish/vendor_completions.d/vex-gog.fish; complete -C "vex-gog install st"')
    [ "$done" = stardew_valley ] || fail "fish: $done"
    done=$(${pkgs.lib.getExe pkgs.bashInteractive} -c '
      source ${withOpenmw}/share/bash-completion/completions/vex-gog
      COMP_WORDS=(vex-gog install fa) COMP_CWORD=2
      _vex_gog
      echo "''${COMPREPLY[*]}"')
    [ "$done" = fallout_game ] || fail "bash: $done"

    echo "== choose from the menu"
    fresh menu
    PICK=morrowind script -qec "vex-gog install" /dev/null
    [ -s "$HOME/$conf" ] || fail "not set up"
    has '^morrowind +installed, ready' "$(vex-gog list)"
    PICK=nothing-chosen refuses script -qec "vex-gog install" /dev/null

    echo "== install"
    fresh install
    mkdir -p "$HOME/.config/openmw"
    echo mine > "$HOME/$conf"
    vex-gog install morrowind
    grep -qxF 'data="'"$HOME/$game/app/Data Files"'"' "$HOME/$conf" || fail "data path"
    [ "$(grep ^content= "$HOME/$conf" | tr '\n' ' ')" = "content=Morrowind.esm content=Tribunal.esm content=Bloodmoon.esm " ] || fail "load order"
    for a in Morrowind Tribunal Bloodmoon; do
      grep -qx "fallback-archive=$a.bsa" "$HOME/$conf" || fail "archive $a"
    done
    grep -qx "fallback=Weather_Sunrise_Time,6" "$HOME/$conf" || fail "ini settings"
    [ "$(cat "$HOME/$conf.bak")" = mine ] || fail "old config not kept"
    grep -qx firstrun=false "$HOME/.config/openmw/launcher.cfg" || fail "the launcher would offer its wizard"
    grep -qx "de,en" "$HOME/args" || fail "language"
    [ ! -e "$HOME/.cache/vex-gog/downloads/morrowind" ] || fail "download not cleaned up"

    echo "== again: refused, under GOG's name too; setup is not"
    refuses vex-gog install morrowind
    refuses vex-gog install the_elder_scrolls_iii_morrowind_goty_edition_game
    rm "$HOME/$conf"
    printf '[General]\nfirstrun=true\n[Settings]\nlanguage=English\n' > "$HOME/.config/openmw/launcher.cfg"
    vex-gog setup morrowind
    [ -s "$HOME/$conf" ] || fail "setup wrote no config"
    grep -qx firstrun=false "$HOME/.config/openmw/launcher.cfg" || fail "the launcher would offer its wizard"
    grep -qx language=English "$HOME/.config/openmw/launcher.cfg" || fail "launcher settings lost"

    echo "== a game Vex does not know is unpacked"
    said=$(vex-gog install fallout_game)
    has "no setup for this game" "$said"
    [ -d "$HOME/$games/fallout_game/app" ] || fail "not unpacked"
    grep -qxF '^fallout_game$' "$HOME/args" || fail "asked for another game"

    echo "== openmw off: unpacked, and set up once it is on"
    fresh off
    has "needs Vex's openmw module" "$(${withoutOpenmw}/bin/vex-gog list)"
    has "switch on Vex's openmw module" "$(${withoutOpenmw}/bin/vex-gog install morrowind)"
    [ ! -e "$HOME/$conf" ] || fail "set up anyway"
    vex-gog setup morrowind
    [ -s "$HOME/$conf" ] || fail "setup wrote no config"

    echo "== from an installer the user has, which stays"
    fresh from
    touch "$HOME/my setup.exe"
    vex-gog install morrowind --from "$HOME/my setup.exe"
    [ -s "$HOME/$conf" ] || fail "no config"
    [ -e "$HOME/my setup.exe" ] || fail "installer removed"
    [ ! -e "$HOME/args" ] || fail "asked GOG anyway"

    echo "== not owned"
    fresh not-owned
    touch "$HOME/not-owned"
    refuses vex-gog install morrowind
    [ ! -e "$HOME/$game" ] || fail "left a game directory"

    echo "== broken installer: nothing half unpacked, download kept"
    fresh broken
    touch "$HOME/broken-installer"
    refuses vex-gog install morrowind
    [ -z "$(ls -A "$HOME/$games")" ] || fail "left files behind"
    [ -e "$HOME/.cache/vex-gog/downloads/morrowind/game/setup_game.exe" ] || fail "download lost"

    echo "== bad usage"
    refuses vex-gog
    refuses vex-gog install < /dev/null
    refuses vex-gog install ../up
    refuses vex-gog install '.*'
    refuses vex-gog setup morrowind

    touch $out
  ''
