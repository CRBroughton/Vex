# vex.gog and vex.openmw on plain NixOS machines (vex.lib.machine, no
# fleet): vex-gog lists the user's library, downloads, unpacks, and sets up
# games that have an engine module. GOG, the installer, the menu, DevilutionX,
# Paragon, OpenLoco, OpenRCT2 and Augustus are stand-ins;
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
    # The real one needs it for older installers.
    command -v unar > /dev/null || exit 1
    while [ $# -gt 1 ]; do
      [ "$1" != --output-dir ] || out=$2
      shift
    done
    [ -f "$1" ] || exit 1
    mkdir -p "$out/app/Data Files"
    touch "$out/app/Data Files/"{Morrowind,Tribunal,Bloodmoon}.{esm,bsa}
    printf '{"gameId":"2","rootGameId":"1","name":"A DLC","playTasks":[]}' > "$out/goggame-2.info"
    cat > "$out/goggame-1.info" <<'INFO'
    {"gameId":"1","rootGameId":"1","name":"The Game","playTasks":[
      {"type":"URLTask","link":"x"},
      {"type":"FileTask","category":"game","isPrimary":true,"path":"BIN dir\\game.exe","workingDir":"APP","arguments":"-conf \"..\\a b.conf\" -x"},
      {"type":"FileTask","category":"launcher","path":"no.exe"},
      {"type":"FileTask","category":"game","isHidden":true,"path":"no.exe"},
      {"type":"FileTask","name":"The Expansion","path":"More\\more.exe","workingDir":""}]}
    INFO
    mkdir -p "$out/__redist/ISI"
    touch "$out/__redist/ISI/scriptinterpreter.exe" "$out/goggame-1.script"
    mkdir -p "$out/Bin Dir"
    touch "$out/Bin Dir/dxcfg.exe"
    touch "$out/Bin Dir/Game.exe"
    mkdir -p "$out/more"
    touch "$out/more/More.exe"
    # The empty one is a link GOG's installer would make.
    mkdir -p "$out/a" "$out/hellfire"
    touch "$out/a/diabdat.mpq"
    echo data > "$out/DIABDAT.MPQ"
    echo data > "$out/hellfire/hellfire.mpq"
    printf '[Archives]\r\nArchive 0=Tribunal.bsa\r\nArchive 1=Bloodmoon.bsa\r\n[Weather]\r\nSunrise Time=6\r\n' \
      > "$out/app/Morrowind.ini"
  '';

  # Chooses the line that has $PICK in it.
  fzf = pkgs.writeShellScriptBin "fzf" ''grep -- "$PICK"'';

  devilutionx = pkgs.writeShellScriptBin "devilutionx" ''echo "$*" > "$HOME/devilution-played"'';

  paragon = pkgs.writeShellScriptBin "paragon" ''echo "$PARAGON_GAME" > "$HOME/paragon-played"'';

  openloco = pkgs.writeShellScriptBin "OpenLoco" ''touch "$HOME/openloco-played"'';

  openrct2 = pkgs.writeShellScriptBin "openrct2" ''touch "$HOME/openrct2-played"'';

  augustus = pkgs.writeShellScriptBin "augustus" ''touch "$HOME/augustus-played"'';

  # Says what Proton was asked to do.
  steam.buildRuntimeEnv =
    args:
    pkgs.writeShellScriptBin args.executableName ''
      case "$2" in
        *scriptinterpreter.exe)
          echo "$*" >> "$HOME/steps"
          exit
          ;;
      esac
      printf '%s\n' "$PWD" "$UMU_ID $WINEDLLOVERRIDES" "$STEAM_COMPAT_DATA_PATH" "$@" > "$HOME/played"
      echo "opengl=$PROTON_USE_WINED3D" > "$HOME/drawn"
    '';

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
                inherit
                  innoextract
                  fzf
                  steam
                  devilutionx
                  ;
                lgogdownloader = lgogdownloader // {
                  version = "3.21";
                };
              })
            ];
            system.stateVersion = "25.05";
            vex = {
              paragon.package = paragon;
              augustus.package = augustus;
              openloco.package = openloco;
              openrct2.package = openrct2;
            };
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
  withProton = vexGog { gog.proton = true; };
  withDevilutionx = vexGog {
    gog.proton = true;
    devilutionx = { };
  };
  withParagon = vexGog {
    gog.proton = true;
    paragon = { };
  };
  withOpenloco = vexGog {
    gog.proton = true;
    openloco = { };
  };
  withOpenrct2 = vexGog {
    gog.proton = true;
    openrct2 = { };
  };
  withAugustus = vexGog {
    gog.proton = true;
    augustus = { };
  };
  withOpengl = vexGog {
    gog.proton = true;
    gog.opengl = [ "fallout_game" ];
  };
in
pkgs.runCommand "vex-gog-test"
  {
    nativeBuildInputs = [
      withOpenmw
      pkgs.desktop-file-utils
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
    has '^fallout_game +needs vex.gog.proton' "$list"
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
    [ "$(vex-gog _names | tr '\n' ' ')" = "caesar_3 chris_sawyers_locomotion diablo dragon_age_origins morrowind rollercoaster_tycoon_2 rollercoaster_tycoon_deluxe " ] || fail "names without a library"
    [ ! -e "$HOME/args" ] || fail "asked GOG"
    vex-gog list > /dev/null
    [ "$(vex-gog _names | tr '\n' ' ')" = "caesar_3 chris_sawyers_locomotion diablo dragon_age_origins fallout_game morrowind rollercoaster_tycoon_2 rollercoaster_tycoon_deluxe stardew_valley " ] || fail "names"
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
    grep -qx 'Exec=vex-gog play morrowind' "$HOME/.local/share/applications/vex-gog-morrowind.desktop" || fail "not in the menu"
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
    has "set vex.gog.proton" "$said"
    [ -d "$HOME/$games/fallout_game/app" ] || fail "not unpacked"
    grep -qxF '^fallout_game$' "$HOME/args" || fail "asked for another game"

    echo "== and says so before downloading"
    fresh warned
    said=$(echo n | script -qec "vex-gog install fallout_game" /dev/null) && fail "downloaded after a no"
    has "Windows game" "$said"
    [ ! -e "$HOME/args" ] || fail "asked GOG after a no"
    echo y | script -qec "vex-gog install fallout_game" /dev/null
    [ -d "$HOME/$games/fallout_game/app" ] || fail "not unpacked after a yes"

    echo "== Windows games do not play without Proton"
    refuses vex-gog play fallout_game
    [ ! -e "$HOME/.local/share/applications/vex-gog-fallout_game.desktop" ] || fail "in the menu anyway"

    echo "== Proton: no warning, in the menu, and started as GOG says"
    fresh proton
    has '^fallout_game +runs with Proton$' "$(${withProton}/bin/vex-gog list)"
    said=$(${withProton}/bin/vex-gog install fallout_game 2>&1)
    has "To play: vex-gog play fallout_game" "$said"
    ! grep -q "Windows game" <<< "$said" || fail "warned anyway: $said"
    entry=$HOME/.local/share/applications/vex-gog-fallout_game.desktop
    desktop-file-validate "$entry"
    grep -qx "Name=The Game" "$entry" || fail "not the game's name"
    ${withProton}/bin/vex-gog play fallout_game
    dir=$HOME/$games/fallout_game
    printf '%s\n' "$dir/app" "umu-1 ddraw=n,b" "$HOME/.local/share/vex-gog/prefixes/fallout_game" waitforexitandrun "$dir/Bin Dir/Game.exe" -conf '..\a b.conf' -x > expected
    diff expected "$HOME/played" || fail "not started as GOG says"
    [ "$(wc -l < "$HOME/steps")" = 1 ] || fail "GOG's installer steps not run once"
    has '/ProductId=1 ' "$(cat "$HOME/steps")"
    grep -qF '/DIR=Z:\' "$HOME/steps" || fail "not a Windows path"
    ${withProton}/bin/vex-gog play fallout_game
    [ "$(wc -l < "$HOME/steps")" = 1 ] || fail "GOG's installer steps run again"
    refuses ${withProton}/bin/vex-gog play stardew_valley

    echo "== a game in several parts"
    grep -qx "Actions=part2;" "$entry" || fail "parts not in the menu"
    grep -qx "Name=The Expansion" "$entry" || fail "part not named"
    grep -qx "Exec=vex-gog play fallout_game 2" "$entry" || fail "part not started from the menu"
    ${withProton}/bin/vex-gog play fallout_game 2
    [ "$(head -1 "$HOME/played")" = "$dir/more" ] || fail "part not started in its own directory"
    grep -qxF "$dir/more/More.exe" "$HOME/played" || fail "wrong part"
    PICK=Expansion script -qec "${withProton}/bin/vex-gog play fallout_game" /dev/null
    grep -qxF "$dir/more/More.exe" "$HOME/played" || fail "chosen part not started"
    rm "$HOME/played"
    PICK=Expansion script -qec "${withProton}/bin/vex-gog play" /dev/null
    grep -qxF "$dir/more/More.exe" "$HOME/played" || fail "not started from the list of games"
    PICK="The Game" script -qec "${withProton}/bin/vex-gog play" /dev/null
    grep -qxF "$dir/Bin Dir/Game.exe" "$HOME/played" || fail "main part not started from the list"
    refuses ${withProton}/bin/vex-gog play < /dev/null
    refuses ${withProton}/bin/vex-gog play fallout_game 3
    refuses ${withProton}/bin/vex-gog play fallout_game x

    echo "== OpenGL, only for the games it is set for"
    grep -qx "opengl=" "$HOME/drawn" || fail "OpenGL without being asked"
    ${withOpengl}/bin/vex-gog play fallout_game
    grep -qx "opengl=1" "$HOME/drawn" || fail "not OpenGL"

    echo "== uninstall: asks, keeps the Windows drive and other games"
    gog=${withProton}/bin/vex-gog
    prefix=$HOME/.local/share/vex-gog/prefixes/fallout_game
    mkdir -p "$prefix"
    touch "$prefix/save"
    $gog install stardew_valley > /dev/null
    refuses $gog uninstall fallout_game < /dev/null
    echo n | script -qec "$gog uninstall fallout_game" /dev/null && fail "uninstalled after a no"
    [ -d "$dir" ] || fail "deleted without a yes"
    refuses $gog uninstall fallout_game --everything
    refuses $gog uninstall .. --yes
    [ "$($gog _installed | tr '\n' ' ')" = "fallout_game stardew_valley " ] || fail "installed games"
    echo y | script -qec "$gog uninstall fallout_game" /dev/null
    [ ! -e "$dir" ] && [ ! -e "$entry" ] || fail "not all deleted"
    [ -e "$prefix/save" ] || fail "saves deleted"
    $gog uninstall fallout_game --saves --yes
    [ ! -e "$prefix" ] || fail "saves kept"
    [ -d "$HOME/$games/stardew_valley" ] || fail "another game deleted"
    refuses $gog uninstall fallout_game --yes

    echo "== Diablo: on DevilutionX rather than Proton, with the files of both games"
    fresh diablo
    data=$HOME/.local/share/diasurgical/devilution
    mkdir -p "$data"
    echo mine > "$data/hellfire.mpq"
    ${withDevilutionx}/bin/vex-gog install diablo
    [ "$(readlink "$data/diabdat.mpq")" = "$HOME/$games/diablo/DIABDAT.MPQ" ] || fail "Diablo not linked"
    [ "$(cat "$data/hellfire.mpq")" = mine ] || fail "own file replaced"
    rm "$data/hellfire.mpq"
    ${withDevilutionx}/bin/vex-gog setup diablo
    [ "$(cat "$data/hellfire.mpq")" = data ] || fail "Hellfire not linked"
    [ ! -e "$data/hfmonk.mpq" ] || fail "a file that is not there"
    ! grep -q Actions "$HOME/.local/share/applications/vex-gog-diablo.desktop" || fail "Proton's parts in the menu"
    ${withDevilutionx}/bin/vex-gog play diablo
    [ -e "$HOME/devilution-played" ] && [ ! -e "$HOME/played" ] || fail "not DevilutionX"
    ${withProton}/bin/vex-gog play diablo
    [ -e "$HOME/played" ] || fail "not Proton with the module off"

    echo "== Dragon Age: on Paragon rather than Proton, from GOG's directory"
    fresh "dragon & age"
    ${withParagon}/bin/vex-gog install dragon_age_origins && fail "set up without the game's files"
    dir=$HOME/$games/dragon_age_origins
    mkdir -p "$dir/packages/core"
    ini=$HOME/.local/share/paragon/paragon.ini
    ${withParagon}/bin/vex-gog setup dragon_age_origins
    printf '[Launcher]\nGameDir = %s\n' "$dir" | diff - "$ini" || fail "paragon does not know where the game is"
    printf '[Launcher]\nBindless = Disabled\n' > "$ini"
    ${withParagon}/bin/vex-gog setup dragon_age_origins
    printf '[Launcher]\nGameDir = %s\nBindless = Disabled\n' "$dir" | diff - "$ini" || fail "settings lost"
    printf '[Launcher]\nGameDir = /mine\n' > "$ini"
    ${withParagon}/bin/vex-gog setup dragon_age_origins
    grep -qx "GameDir = /mine" "$ini" || fail "another copy's directory replaced"
    ${withParagon}/bin/vex-gog play dragon_age_origins
    [ "$(cat "$HOME/paragon-played")" = "$dir" ] && [ ! -e "$HOME/played" ] || fail "not Paragon with GOG's copy"
    ${withProton}/bin/vex-gog play dragon_age_origins
    [ -e "$HOME/played" ] || fail "not Proton with the module off"

    echo "== Locomotion: on OpenLoco rather than Proton, told where the game is"
    fresh "loco's & co"
    ${withOpenloco}/bin/vex-gog install chris_sawyers_locomotion && fail "set up without the game's files"
    dir=$HOME/$games/chris_sawyers_locomotion
    mkdir -p "$dir/Data"
    touch "$dir/Data/g1.DAT"
    yml=$HOME/.config/OpenLoco/openloco.yml
    line="loco_install_path: '$(sed "s/'/&&/g" <<< "$dir")'"
    ${withOpenloco}/bin/vex-gog setup chris_sawyers_locomotion
    diff - "$yml" <<< "$line" || fail "OpenLoco does not know where the game is"
    printf 'loco_install_path: ""\naudio:\n  masterVolume: 5' > "$yml"
    ${withOpenloco}/bin/vex-gog setup chris_sawyers_locomotion
    printf 'audio:\n  masterVolume: 5\n%s\n' "$line" | diff - "$yml" || fail "settings lost"
    for mine in /mine '"/my games"'; do
      echo "loco_install_path: $mine" > "$yml"
      ${withOpenloco}/bin/vex-gog setup chris_sawyers_locomotion
      [ "$(cat "$yml")" = "loco_install_path: $mine" ] || fail "another copy's directory replaced"
    done
    ${withOpenloco}/bin/vex-gog play chris_sawyers_locomotion
    [ -e "$HOME/openloco-played" ] && [ ! -e "$HOME/played" ] || fail "not OpenLoco"
    ${withProton}/bin/vex-gog play chris_sawyers_locomotion
    [ -e "$HOME/played" ] || fail "not Proton with the module off"

    echo "== RollerCoaster Tycoon 1 and 2: both on OpenRCT2, told where each is"
    fresh "rct's & co"
    ${withOpenrct2}/bin/vex-gog install rollercoaster_tycoon_2 && fail "set up without the game's files"
    ${withOpenrct2}/bin/vex-gog install rollercoaster_tycoon_deluxe && fail "set up without the game's files"
    two=$HOME/$games/rollercoaster_tycoon_2
    one=$HOME/$games/rollercoaster_tycoon_deluxe
    mkdir -p "$two/Data" "$one/Data"
    touch "$two/Data/g1.dat" "$one/Data/CSG1.DAT"
    ini=$HOME/.config/OpenRCT2/config.ini
    ${withOpenrct2}/bin/vex-gog setup rollercoaster_tycoon_2
    printf '[general]\ngame_path = "%s"\n' "$two" | diff - "$ini" || fail "OpenRCT2 does not know where RCT2 is"
    printf '[general]\nautosave = 3\nrct1_path = ""\ngame_path = "/mine"\n\n[interface]\nx = 1\n' > "$ini"
    ${withOpenrct2}/bin/vex-gog setup rollercoaster_tycoon_deluxe
    ${withOpenrct2}/bin/vex-gog setup rollercoaster_tycoon_2
    printf '[general]\nrct1_path = "%s"\nautosave = 3\ngame_path = "/mine"\n\n[interface]\nx = 1\n' "$one" | diff - "$ini" || fail "settings lost"
    for one in rollercoaster_tycoon_2 rollercoaster_tycoon_deluxe; do
      ${withOpenrct2}/bin/vex-gog play $one
      [ -e "$HOME/openrct2-played" ] && [ ! -e "$HOME/played" ] || fail "$one not on OpenRCT2"
      rm "$HOME/openrct2-played"
    done
    ${withProton}/bin/vex-gog play rollercoaster_tycoon_2
    [ -e "$HOME/played" ] || fail "not Proton with the module off"

    echo "== Caesar III: on Augustus rather than Proton, told where the game is"
    fresh "caesar's & co"
    ${withAugustus}/bin/vex-gog install caesar_3 && fail "set up without the game's files"
    dir=$HOME/$games/caesar_3
    touch "$dir/C3.eng"
    file=$HOME/.local/share/augustus/augustus/data_dir.txt
    ${withAugustus}/bin/vex-gog setup caesar_3
    printf %s "$dir" | cmp - "$file" || fail "Augustus does not know where the game is"
    printf /mine > "$file"
    ${withAugustus}/bin/vex-gog setup caesar_3
    [ "$(cat "$file")" = /mine ] || fail "another copy's directory replaced"
    ${withAugustus}/bin/vex-gog play caesar_3
    [ -e "$HOME/augustus-played" ] && [ ! -e "$HOME/played" ] || fail "not Augustus"
    ${withProton}/bin/vex-gog play caesar_3
    [ -e "$HOME/played" ] || fail "not Proton with the module off"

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
