# vex-gog: downloads and unpacks games the user owns on GOG, into their home.
#
# Which games there are comes from the user's GOG account when they run it,
# never from Nix: a build can't sign in, and a library is a person's, not a
# machine's. Modules for a game's engine say how to set that game up, through
# vex.contrib.gog.games (see modules/openmw); any other game is only unpacked.
# Game files never go into the Nix store: every local user could read them
# there, and a fleet cache would hand them out.
{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.vex.gog;
  inherit (config.vex.contrib.gog) games;

  # Older ones can't sign in to GOG any more.
  lgogdownloader =
    if lib.versionAtLeast (lib.getVersion pkgs.lgogdownloader) "3.21" then
      pkgs.lgogdownloader
    else
      pkgs.callPackage ../../pkgs/lgogdownloader { };

  proton = pkgs.callPackage ../../pkgs/vex-proton { };

  setupScript =
    name: game:
    lib.getExe (
      pkgs.writeShellApplication {
        name = "gog-setup-${name}";
        runtimeInputs = [
          pkgs.coreutils
          pkgs.findutils
          pkgs.gnugrep
          pkgs.gnused
        ];
        text = game.setup;
      }
    );

  # Bash associative array entries: one per game.
  table =
    value: attrs:
    lib.concatStringsSep " " (
      lib.mapAttrsToList (
        name: game: "[${lib.escapeShellArg name}]=${lib.escapeShellArg (value name game)}"
      ) attrs
    );

  script = pkgs.writeShellApplication {
    name = "vex-gog";
    runtimeInputs = [
      pkgs.coreutils
      pkgs.findutils
      pkgs.fzf
      pkgs.gnused
      pkgs.innoextract
      pkgs.jq
      # For innoextract: older GOG installers have a RAR archive inside.
      pkgs.unar
      lgogdownloader
    ]
    ++ lib.optional cfg.proton proton;
    text = ''
      # Games Vex knows, by its own short name for them. Those whose module is
      # off have no entry in setups.
      declare -A ids=(${table (_: game: game.id) games})
      declare -A modules=(${table (_: game: game.module) games})
      declare -A setups=(${table setupScript (lib.filterAttrs (_: game: game.enable) games)})
      declare -A plays=(${table (_: game: game.play) (lib.filterAttrs (_: game: game.enable) games)})
      proton=${lib.boolToString cfg.proton}
      declare -A opengl=(${table (_: _: "1") (lib.genAttrs cfg.opengl lib.id)})

      root="''${XDG_DATA_HOME:-$HOME/.local/share}/gog"
      cache="''${XDG_CACHE_HOME:-$HOME/.cache}/vex-gog"
      library="$cache/library"
      # Each Windows game's own C: drive: its saves are in there, so it is not
      # kept with the game's files.
      prefixes="''${XDG_DATA_HOME:-$HOME/.local/share}/vex-gog/prefixes"
      applications="''${XDG_DATA_HOME:-$HOME/.local/share}/applications"

      fail() {
        echo "vex-gog: $*" >&2
        exit 1
      }

      usage() {
        cat >&2 <<'USAGE'
      usage: vex-gog login                              sign in to GOG, in your browser
             vex-gog list [--refresh]                   games you own (kept for a day)
             vex-gog install                            choose one of them
             vex-gog install <game>                     download and unpack it, and set it up if Vex can
             vex-gog install <game> --from <setup.exe>  the same, from an installer you have
             vex-gog play                               choose an installed game, and start it
             vex-gog play <game> [<number>]             start it; the number is for a game that is several
             vex-gog uninstall <game> [--saves] [--yes] delete it; --saves deletes its Windows drive too
             vex-gog setup <game>                       set up an unpacked game again
      USAGE
        exit 1
      }

      # Vex's name for a game, given that or GOG's name.
      short_name() {
        local name
        for name in "''${!ids[@]}"; do
          if [[ "$1" = "$name" || "$1" =~ ^(''${ids[$name]})$ ]]; then
            echo "$name"
            return
          fi
        done
        echo "$1"
      }

      # Gets the user's library from GOG, when there is none or it is a day old.
      fetch_library() {
        if [ "''${1:-}" != --refresh ] && [ -n "$(find "$library" -mmin -1440 2>/dev/null)" ]; then
          return
        fi
        lgogdownloader --check-login-status >/dev/null ||
          fail "not signed in to GOG (or it can't be reached); run: vex-gog login"
        mkdir -p "$cache"
        # One name per line; "[2]" after it counts updates, "+>" lines are DLC.
        lgogdownloader --list --platform w --no-color > "$library.new" ||
          fail "GOG did not give the list of your games"
        sed -n -E 's/^([A-Za-z0-9_-]+)( \[[0-9]+\])?$/\1/p' "$library.new" > "$library.names"
        rm "$library.new"
        mv "$library.names" "$library"
      }

      print_library() {
        local slug name note
        while read -r slug; do
          name=$(short_name "$slug")
          note=""
          if [ -n "''${setups[$name]:-}" ]; then
            note="ready to play with ''${modules[$name]}"
          elif [ "$proton" = true ]; then
            note="runs with Proton"
          elif [ -n "''${ids[$name]:-}" ]; then
            note="needs Vex's ''${modules[$name]} module, which is off"
          else
            note="needs vex.gog.proton (or Heroic, Lutris)"
          fi
          [ ! -d "$root/$name" ] || note="installed''${note:+, $note}"
          printf '%-50s %s\n' "$name" "$note"
        done < "$library" | sort -u
      }

      # Most games have one part. A launcher GOG made its main one stays that,
      # and what GOG hides (what that launcher starts) counts only without one.
      # shellcheck disable=SC2016 # jq's variables
      jq_parts='
        def parts:
          [.playTasks[]? | select(.type == "FileTask")]
          | map(select(.isPrimary)) as $main
          | map(select((.isPrimary | not) and (.category // "game") == "game")) as $rest
          | ($main + ($rest | map(select(.isHidden | not))))
          | if . == [] then $rest[:1] else . end;
      '

      # GOG's own description of an installed game, which says how to start it.
      # DLC has one too: the game is its own root.
      game_info() {
        local info
        while IFS= read -r -d "" info; do
          if jq -e '(.rootGameId // .gameId) == .gameId' "$info" > /dev/null 2>&1; then
            echo "$info"
            return
          fi
        done < <(find "$root/$1" -maxdepth 2 -name 'goggame-*.info' -print0)
        return 1
      }

      # The programs a game has, its main one first: an expansion is often its
      # own. As "number, tab, name".
      parts() {
        jq -r "$jq_parts"'
          (.name // "") as $game | parts | to_entries[]
          | "\(.key + 1)\t\(.value.name // $game)"
        ' "$1" | tr -d '\r\134'
      }

      installed() {
        [ ! -d "$root" ] || find "$root" -mindepth 1 -maxdepth 1 -type d -not -name '.*' -printf '%f\n' | sort
      }

      # Everything that can be started, as "game, tab, number, tab, name".
      playable() {
        local game info name
        while read -r game; do
          info=$(game_info "$game") || info=""
          if [ -n "''${plays[$game]:-}" ]; then
            name=""
            [ -z "$info" ] || name=$(jq -r '.name // empty' "$info" | tr -d '\r')
            printf '%s\t\t%s\n' "$game" "''${name:-$game}"
          elif [ "$proton" = true ] && [ -n "$info" ]; then
            parts "$info" | while read -r name; do printf '%s\t%s\n' "$game" "$name"; done
          fi
        done < <(installed)
      }

      # A path from Windows, which does not care about upper and lower case.
      resolve() {
        local path="''${2//\\//}"
        if [ -e "$1/$path" ]; then
          echo "$1/$path"
        else
          find "$1" -ipath "$(printf %s "$1/$path" | sed 's/[][*?\\]/\\&/g')" -print -quit
        fi
      }

      # What GOG's installer would do besides unpacking: registry settings (the
      # "CD" of an old game, say) and links between files. GOG ships those
      # steps with the game, and the tool that runs them. Needs play's
      # environment.
      run_installer_steps() {
        local dir="$1" info="$2" tool windir id steps language code
        steps=$(find "$dir" -maxdepth 1 -name 'goggame-*.script' -print -quit)
        tool=$(resolve "$dir" __redist/ISI/scriptinterpreter.exe)
        [ -n "$steps" ] && [ -n "$tool" ] || return 0

        windir="Z:''${dir//\//\\}"
        language=$(jq -r '.language // "English"' "$info")
        code=$(jq -r '.languages[0] // "en-US"' "$info")
        for steps in "$dir"/goggame-*.script; do
          id="''${steps##*/goggame-}"
          id="''${id%.script}"
          vex-proton waitforexitandrun "$tool" /VERYSILENT "/DIR=$windir" \
            "/Language=$language" "/LANG=$language" "/lang-code=$code" \
            "/ProductId=$id" "/buildId=$(jq -r '.buildId // ""' "$info")" /versionName=1 \
            /galaxyclient "/supportDir=$windir\\__support" \
            /nodesktopshorctut /nodesktopshortcut > /dev/null 2>&1 || return 1
        done
      }

      play() {
        local info dir exe work marker part="$2"
        if [ -n "''${plays[$1]:-}" ]; then
          exec "''${plays[$1]}"
        fi
        if [ "$proton" = false ]; then
          [ -z "''${ids[$1]:-}" ] || fail "$1 needs Vex's ''${modules[$1]} module, which is off"
          fail "$1 is a Windows game: to play it, set vex.gog.proton, or use Heroic or Lutris"
        fi

        info=$(game_info "$1") || fail "GOG's files don't say how to start $1; try Heroic or Lutris"
        dir=$(dirname "$info")
        # From the menu there is nobody to ask: that has an entry for each.
        if [ -z "$part" ] && [ -t 0 ] && [ -t 1 ] && [ "$(parts "$info" | wc -l)" -gt 1 ]; then
          part=$(parts "$info" | fzf --height 40% --reverse --prompt "Play: " --delimiter "\t" --with-nth 2) || exit 1
          part="''${part%%$'\t'*}"
        fi
        # The program, its directory, then its arguments, one to a line.
        mapfile -t task < <(jq -r --argjson part "''${part:-1}" "$jq_parts"'
          parts[$part - 1] // empty
          | .path, (.workingDir // ""),
            ((.arguments // "") | scan("(?:[^\\s\"]|\"[^\"]*\")+") | gsub("\""; ""))
        ' "$info" | tr -d '\r')
        if [ ''${#task[@]} -lt 2 ]; then
          [ -z "$part" ] || fail "$1 has no number $part"
          fail "GOG's files don't say how to start $1; try Heroic or Lutris"
        fi
        exe=$(resolve "$dir" "''${task[0]}")
        [ -f "$exe" ] || fail "''${task[0]} is not in $dir; to get it back, install $1 again"
        if [ -n "''${task[1]}" ]; then
          work=$(resolve "$dir" "''${task[1]}")
        else
          work=$(dirname "$exe")
        fi

        export STEAM_COMPAT_DATA_PATH="$prefixes/$1"
        mkdir -p "$STEAM_COMPAT_DATA_PATH"
        export STEAM_COMPAT_CLIENT_INSTALL_PATH="$STEAM_COMPAT_DATA_PATH"
        export STEAM_COMPAT_INSTALL_PATH="$dir"
        export SteamAppId=0 SteamGameId=0
        # Proton comes with fixes for some games, by their id on GOG.
        UMU_ID="''${UMU_ID:-umu-$(jq -r .gameId "$info")}"
        export UMU_ID STORE=gog
        if [ -n "''${opengl[$1]:-}" ]; then
          export PROTON_USE_WINED3D="''${PROTON_USE_WINED3D:-1}"
        fi
        # GOG's own DirectDraw, in many of its old games: Proton would use
        # Wine's instead, which draws some of them all white.
        if [ -n "$(find "$dir" -maxdepth 2 -iname dxcfg.exe -print -quit)" ]; then
          export WINEDLLOVERRIDES="ddraw=n,b''${WINEDLLOVERRIDES:+;$WINEDLLOVERRIDES}"
        fi

        # Again when either half is new: the game's files or its Windows drive.
        marker=.vex-gog-installed
        if [ ! -e "$dir/$marker" ] || [ ! -e "$STEAM_COMPAT_DATA_PATH/$marker" ]; then
          echo "Doing what GOG's installer would, this once..."
          if run_installer_steps "$dir" "$info"; then
            touch "$dir/$marker" "$STEAM_COMPAT_DATA_PATH/$marker"
          else
            echo "vex-gog: some of it failed; $1 may not start" >&2
          fi
        fi

        cd "''${work:-$dir}"
        exec vex-proton waitforexitandrun "$exe" "''${task[@]:2}"
      }

      uninstall() {
        local game="$1" saves=false yes=false answer paths=() path
        shift
        for option in "$@"; do
          case "$option" in
            --saves) saves=true ;;
            --yes) yes=true ;;
            *) usage ;;
          esac
        done

        for path in "$root/$game" "$cache/downloads/$game" "$applications/vex-gog-$game.desktop"; do
          [ ! -e "$path" ] || paths+=("$path")
        done
        if [ "$saves" = true ] && [ -d "$prefixes/$game" ]; then
          paths+=("$prefixes/$game")
        fi
        [ ''${#paths[@]} -gt 0 ] || fail "$game is not installed"

        echo "This deletes:"
        printf '  %s\n' "''${paths[@]}"
        [ ! -d "$root/$game" ] || echo "Some games keep saves among their own files: those go too."
        if [ "$yes" = false ]; then
          [ -t 0 ] || fail "nothing deleted; to go ahead without being asked, add --yes"
          read -r -p "Uninstall $game? [y/N] " answer || answer=""
          [[ "$answer" = [yY]* ]] || exit 1
        fi
        rm -rf -- "''${paths[@]}"
        echo "Uninstalled $game"
        if [ -d "$prefixes/$game" ]; then
          echo "Its Windows drive, with any saves in it, is still in $prefixes/$game"
          echo "To delete that too: vex-gog uninstall $game --saves"
        fi
      }

      # An entry in the desktop's menu.
      menu_entry() {
        local info="" name="$1" icon=applications-games number part
        local others=()
        if info=$(game_info "$1"); then
          name=$(jq -r '.name // empty' "$info" | tr -d '\r\n\134')
          icon=$(find "$root/$1" -maxdepth 2 -name "goggame-$(jq -r .gameId "$info").ico" -print -quit)
          # Without Proton, the game runs on its engine: there is one of it.
          [ -n "''${plays[$1]:-}" ] || mapfile -t others < <(parts "$info" | tail -n +2)
        fi
        mkdir -p "$applications"
        cat > "$applications/vex-gog-$1.desktop" <<ENTRY
      [Desktop Entry]
      Type=Application
      Name=''${name:-$1}
      Exec=vex-gog play $1
      TryExec=vex-gog
      Icon=''${icon:-applications-games}
      Categories=Game;
      ENTRY
        # Its other parts, in the entry's own menu (a right click).
        [ ''${#others[@]} -gt 0 ] || return 0
        {
          printf 'Actions='
          for part in "''${others[@]}"; do printf 'part%s;' "''${part%%$'\t'*}"; done
          echo
          for part in "''${others[@]}"; do
            number="''${part%%$'\t'*}"
            printf '\n[Desktop Action part%s]\nName=%s\nExec=vex-gog play %s %s\n' \
              "$number" "''${part#*$'\t'}" "$1" "$number"
          done
        } >> "$applications/vex-gog-$1.desktop"
      }

      set_up() {
        if [ -n "''${setups[$1]:-}" ]; then
          "''${setups[$1]}" "$root/$1" ||
            fail "setting up $1 failed; to try again: vex-gog setup $1"
        elif [ "$proton" = false ]; then
          if [ -n "''${ids[$1]:-}" ]; then
            echo "To play it, switch on Vex's ''${modules[$1]} module, then run: vex-gog setup $1"
          else
            echo "This is a Windows game: to play it, set vex.gog.proton and run: vex-gog setup $1"
            echo "Or import that directory in Heroic or Lutris."
          fi
          return
        fi
        menu_entry "$1"
        echo "To play: vex-gog play $1 (it is in your desktop's menu too)"
      }

      command="''${1:-}"
      case "$command" in
        login)
          [ $# -eq 1 ] || usage
          rm -f "$library" # may be another account's
          # In the browser: GOG often refuses a password typed here (captcha).
          exec lgogdownloader --browser-login
          ;;
        list)
          [ $# -eq 1 ] || [ "$*" = "list --refresh" ] || usage
          fetch_library "''${2:-}"
          print_library
          exit
          ;;
        # For tab completion.
        _installed)
          installed
          exit
          ;;
        # For tab completion: only what is known without asking GOG.
        _names)
          {
            printf '%s\n' "''${!ids[@]}"
            [ ! -f "$library" ] || while read -r slug; do short_name "$slug"; done < "$library"
          } | sort -u
          exit
          ;;
        install | setup | play | uninstall) ;;
        *) usage ;;
      esac

      from=""
      part="''${3:-}"
      if [ "$command" = play ] && [ $# -eq 1 ]; then
        [ -t 0 ] || fail "say which game: vex-gog play <game>"
        choices=$(playable)
        [ -n "$choices" ] || fail "no installed game can be played; to get one: vex-gog install"
        choice=$(fzf --height 40% --reverse --prompt "Play: " --delimiter "\t" --with-nth 3 <<< "$choices") || exit 1
        game="''${choice%%$'\t'*}"
        part="''${choice#*$'\t'}"
        part="''${part%%$'\t'*}"
      elif [ "$command" = install ] && [ $# -eq 1 ]; then
        [ -t 0 ] || fail "say which game: vex-gog install <game>"
        fetch_library
        [ -s "$library" ] || fail "there are no Windows games in your GOG library"
        choice=$(print_library | fzf --height 40% --reverse --prompt "Install: ") || exit 1
        game="''${choice%% *}"
      elif [ $# -eq 2 ] || { [ "$command" = uninstall ] && [ $# -gt 2 ]; }; then
        game="$2"
      elif [ "$command" = play ] && [ $# -eq 3 ] && [[ "$3" =~ ^[1-9][0-9]?$ ]]; then
        game="$2"
      elif [ "$command" = install ] && [ $# -eq 4 ] && [ "$3" = --from ]; then
        game="$2"
        from="$4"
        [ -f "$from" ] || fail "no such file: $from"
      else
        usage
      fi

      [[ "$game" =~ ^[A-Za-z0-9_-]+$ ]] || fail "not a game's name: \"$game\"; see: vex-gog list"
      game=$(short_name "$game")
      id="''${ids[$game]:-$game}"
      dest="$root/$game"

      if [ "$command" = uninstall ]; then
        uninstall "$game" "''${@:3}"
        exit
      fi
      if [ "$command" = play ]; then
        [ -d "$dest" ] || fail "$game is not installed; run: vex-gog install $game"
        play "$game" "$part"
      fi

      if [ "$command" = setup ]; then
        [ -d "$dest" ] || fail "$dest does not exist; run: vex-gog install $game"
        set_up "$game"
        exit
      fi
      [ ! -e "$dest" ] || fail "$dest already exists; move it away to install again"

      # Before a long download, not after it.
      if [ -z "$from" ] && [ -z "''${ids[$game]:-}" ] && [ "$proton" = false ]; then
        echo "$game is a Windows game, and Vex has no Linux engine for it: vex-gog can only" >&2
        echo "download and unpack it. To play it, set vex.gog.proton, or use Heroic or Lutris." >&2
        if [ -t 0 ]; then
          read -r -p "Download it anyway? [y/N] " answer || answer=""
          [[ "$answer" = [yY]* ]] || exit 1
        fi
      fi

      # Kept until the game is unpacked, so a broken download carries on.
      download="$cache/downloads/$game"
      if [ -n "$from" ]; then
        installers=("$from")
      else
        mkdir -p "$download"
        lgogdownloader --download --game "^$id\$" --platform w \
          --language ${lib.escapeShellArg cfg.language} \
          --include basegame_installers --directory "$download"
        mapfile -d "" installers < <(find "$download" -type f -name '*.exe' -print0)
        [ ''${#installers[@]} -gt 0 ] || fail "nothing was downloaded; is $game in: vex-gog list --refresh"
      fi

      mkdir -p "$root"
      tmp=$(mktemp -d "$root/.$game.XXXXXX")
      trap 'rm -rf "$tmp"' EXIT
      for installer in "''${installers[@]}"; do
        innoextract --gog --exclude-temp --output-dir "$tmp" "$installer"
      done

      chmod 755 "$tmp"
      mv "$tmp" "$dest"
      [ -n "$from" ] || rm -rf "$download"
      echo "Unpacked $game to $dest"
      set_up "$game"
    '';
  };

  vexGog = pkgs.symlinkJoin {
    name = "vex-gog";
    paths = [
      script
      (pkgs.writeTextDir "share/fish/vendor_completions.d/vex-gog.fish" ''
        complete -c vex-gog -f
        complete -c vex-gog -n __fish_use_subcommand -a login -d "Sign in to GOG"
        complete -c vex-gog -n __fish_use_subcommand -a list -d "Games you own"
        complete -c vex-gog -n __fish_use_subcommand -a install -d "Install a game"
        complete -c vex-gog -n __fish_use_subcommand -a setup -d "Set up an unpacked game again"
        complete -c vex-gog -n __fish_use_subcommand -a play -d "Start a game"
        complete -c vex-gog -n __fish_use_subcommand -a uninstall -d "Delete a game"
        complete -c vex-gog -n "__fish_seen_subcommand_from list" -l refresh -d "Ask GOG again"
        complete -c vex-gog -n "__fish_seen_subcommand_from install" -a "(vex-gog _names)"
        complete -c vex-gog -n "__fish_seen_subcommand_from play setup uninstall" -a "(vex-gog _installed)"
        complete -c vex-gog -n "__fish_seen_subcommand_from uninstall" -l saves -d "Its Windows drive too"
        complete -c vex-gog -n "__fish_seen_subcommand_from install" -l from -r -F -d "An installer you have"
      '')
      (pkgs.writeTextDir "share/bash-completion/completions/vex-gog" ''
        _vex_gog() {
          local cur=''${COMP_WORDS[COMP_CWORD]} words=
          if [ "$COMP_CWORD" -eq 1 ]; then
            words="login list install play setup uninstall"
          elif [ "''${COMP_WORDS[COMP_CWORD-1]}" = --from ]; then
            compopt -o filenames
            mapfile -t COMPREPLY < <(compgen -f -- "$cur")
            return
          else
            case ''${COMP_WORDS[1]}:$COMP_CWORD in
              list:2) words=--refresh ;;
              install:2) words=$(vex-gog _names) ;;
              play:2 | setup:2 | uninstall:2) words=$(vex-gog _installed) ;;
              uninstall:*) words="--saves --yes" ;;
              install:3) words=--from ;;
            esac
          fi
          mapfile -t COMPREPLY < <(compgen -W "$words" -- "$cur")
        }
        complete -F _vex_gog vex-gog
      '')
    ];
    meta.mainProgram = "vex-gog";
  };
in
{
  options.vex.gog = {
    enable = lib.mkEnableOption "vex-gog, which installs games you own on GOG";

    proton = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Whether to play Windows games with Proton (3 GB or so to download, x86_64 only).";
    };

    opengl = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      example = [ "sid_meiers_civilization_iv_the_complete_edition" ];
      description = "Games Proton draws with OpenGL rather than Vulkan: slower, but some crash or hang the graphics driver otherwise. Named as vex-gog list has them.";
    };

    language = lib.mkOption {
      type = lib.types.str;
      default = "en";
      example = "de,en";
      description = "Language of the installers to download; with several, the first a game has.";
    };
  };

  config = lib.mkIf cfg.enable {
    environment.systemPackages = [ vexGog ];

    assertions = [
      {
        assertion = cfg.proton -> pkgs.stdenv.hostPlatform.isx86_64;
        message = "vex.gog.proton: Proton needs an x86_64 machine.";
      }
    ];

    # Many of these games are 32-bit.
    hardware.graphics = lib.mkIf cfg.proton {
      enable = true;
      enable32Bit = true;
    };
  };
}
