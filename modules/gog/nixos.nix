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

  setupScript =
    name: game:
    lib.getExe (
      pkgs.writeShellApplication {
        name = "gog-setup-${name}";
        runtimeInputs = [
          pkgs.coreutils
          pkgs.findutils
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
      lgogdownloader
    ];
    text = ''
      # Games Vex knows, by its own short name for them. Those whose module is
      # off have no entry in setups.
      declare -A ids=(${table (_: game: game.id) games})
      declare -A modules=(${table (_: game: game.module) games})
      declare -A setups=(${table setupScript (lib.filterAttrs (_: game: game.enable) games)})

      root="''${XDG_DATA_HOME:-$HOME/.local/share}/gog"
      cache="''${XDG_CACHE_HOME:-$HOME/.cache}/vex-gog"
      library="$cache/library"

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
          elif [ -n "''${ids[$name]:-}" ]; then
            note="needs Vex's ''${modules[$name]} module, which is off"
          fi
          [ ! -d "$root/$name" ] || note="installed''${note:+, $note}"
          printf '%-50s %s\n' "$name" "$note"
        done < "$library" | sort -u
      }

      set_up() {
        if [ -n "''${setups[$1]:-}" ]; then
          "''${setups[$1]}" "$root/$1" ||
            fail "setting up $1 failed; to try again: vex-gog setup $1"
        elif [ -n "''${ids[$1]:-}" ]; then
          echo "To play it, switch on Vex's ''${modules[$1]} module, then run: vex-gog setup $1"
        else
          echo "Vex has no setup for this game: running it is up to you."
        fi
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
        # For tab completion: only what is known without asking GOG.
        _names)
          {
            printf '%s\n' "''${!ids[@]}"
            [ ! -f "$library" ] || while read -r slug; do short_name "$slug"; done < "$library"
          } | sort -u
          exit
          ;;
        install | setup) ;;
        *) usage ;;
      esac

      from=""
      if [ "$command" = install ] && [ $# -eq 1 ]; then
        [ -t 0 ] || fail "say which game: vex-gog install <game>"
        fetch_library
        [ -s "$library" ] || fail "there are no Windows games in your GOG library"
        choice=$(print_library | fzf --height 40% --reverse --prompt "Install: ") || exit 1
        game="''${choice%% *}"
      elif [ $# -eq 2 ]; then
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

      if [ "$command" = setup ]; then
        [ -d "$dest" ] || fail "$dest does not exist; run: vex-gog install $game"
        set_up "$game"
        exit
      fi
      [ ! -e "$dest" ] || fail "$dest already exists; move it away to install again"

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
        complete -c vex-gog -n "__fish_seen_subcommand_from list" -l refresh -d "Ask GOG again"
        complete -c vex-gog -n "__fish_seen_subcommand_from install setup" -a "(vex-gog _names)"
        complete -c vex-gog -n "__fish_seen_subcommand_from install" -l from -r -F -d "An installer you have"
      '')
      (pkgs.writeTextDir "share/bash-completion/completions/vex-gog" ''
        _vex_gog() {
          local cur=''${COMP_WORDS[COMP_CWORD]} words=
          if [ "$COMP_CWORD" -eq 1 ]; then
            words="login list install setup"
          elif [ "''${COMP_WORDS[COMP_CWORD-1]}" = --from ]; then
            compopt -o filenames
            mapfile -t COMPREPLY < <(compgen -f -- "$cur")
            return
          else
            case ''${COMP_WORDS[1]}:$COMP_CWORD in
              list:2) words=--refresh ;;
              install:2 | setup:2) words=$(vex-gog _names) ;;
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

    language = lib.mkOption {
      type = lib.types.str;
      default = "en";
      example = "de,en";
      description = "Language of the installers to download; with several, the first a game has.";
    };
  };

  config = lib.mkIf cfg.enable {
    environment.systemPackages = [ vexGog ];
  };
}
