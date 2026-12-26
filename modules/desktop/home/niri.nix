{
  config,
  lib,
  pkgs,
  inputs,
  ...
}:

let
  cfg = config.vex.desktop.niri;

  # ghostty's default `command` is the user's login shell, which is not the
  # wrapped vex fish binary (that's just a package, never registered as a
  # login shell) — point it there explicitly so zellij auto-attach fires.
  # Built from the same vex.shell options as the shell module itself, so
  # ghostty's terminal matches whatever the user configured there.
  vexShell = pkgs.callPackage ../../../shell {
    wrappersLib = inputs.wrappers.lib;
    inherit (config.vex.shell) greeting extraPackages;
    zellijThemeName = config.vex.shell.zellij.theme.name;
    zellijThemeColors = config.vex.shell.zellij.theme.colors;
  };
in
{
  options.vex.desktop.niri = {
    enable = lib.mkEnableOption "the Niri desktop session (keybinds, autostart, userland tools)";

    # A fixed value rather than one derived from the wallpaper at evaluation
    # time: deriving it needed import-from-derivation (an ImageMagick build
    # during every evaluation). The default is what that derivation produced
    # for the bundled wallpaper.
    accentColor = lib.mkOption {
      type = lib.types.strMatching "#[0-9A-Fa-f]{6}";
      default = "#333547";
      description = "Focus-ring color for the active window. The default matches the bundled wallpaper; see the README for deriving one from your own.";
    };

    terminal = {
      fontFamily = lib.mkOption {
        type = lib.types.str;
        default = "JetBrainsMono Nerd Font";
        description = "Font family used by the ghostty terminal.";
      };

      fontSize = lib.mkOption {
        type = lib.types.int;
        default = 14;
        description = "Font size used by the ghostty terminal.";
      };

      theme = lib.mkOption {
        type = lib.types.str;
        default = "light:Gruvbox Light,dark:Gruvbox Dark";
        description = "Ghostty `theme` value, e.g. a single theme name or `light:<name>,dark:<name>`.";
      };
    };
  };

  config = lib.mkIf cfg.enable {
    home.packages = with pkgs; [
      nerd-fonts.jetbrains-mono
    ];

    fonts.fontconfig.enable = true;

    programs.ghostty = {
      enable = true;
      settings = {
        # Ligatures need no explicit config — ghostty applies a font's own
        # calt/liga OpenType features by default, and JetBrains Mono Nerd
        # Font ships them.
        font-family = cfg.terminal.fontFamily;
        font-size = cfg.terminal.fontSize;
        theme = cfg.terminal.theme;
        command = "${vexShell.vexFish}/bin/fish";
      };
    };

    wayland.windowManager.niri = {
      enable = true;

      settings = {
        hotkey-overlay.skip-at-startup = { };

        layout = {
          gaps = 12;

          focus-ring = {
            width = 3;
            active-color = cfg.accentColor;
            inactive-color = "#3c3c3c";
          };

          shadow = {
            on = { };
            softness = 30;
            spread = 5;
            offset._props = {
              x = 0;
              y = 5;
            };
            color = "#0000007f";
          };
        };

        prefer-no-csd = { };

        window-rule = {
          geometry-corner-radius._args = [ 10 ];
          clip-to-geometry = true;
        };

        binds = {
          "Mod+Return" = {
            _props.hotkey-overlay-title = "Open a Terminal";
            spawn = [ "ghostty" ];
          };
          "Mod+T" = {
            _props.hotkey-overlay-title = "Open a Terminal";
            spawn = [ "ghostty" ];
          };
          "Mod+D" = {
            _props.hotkey-overlay-title = "Open the App Launcher: noctalia";
            spawn-sh = "noctalia msg panel-toggle launcher";
          };
          "Mod+Slash" = {
            _props.hotkey-overlay-title = "Open the Cheatsheet";
            spawn-sh = "noctalia msg panel-toggle vex/cheatsheet:panel";
          };

          # Focus
          "Mod+Left".focus-column-left = { };
          "Mod+Right".focus-column-right = { };
          "Mod+Down".focus-window-down = { };
          "Mod+Up".focus-window-up = { };
          "Mod+H".focus-column-left = { };
          "Mod+L".focus-column-right = { };
          "Mod+J".focus-window-down = { };
          "Mod+K".focus-window-up = { };
          "Mod+Page_Down".focus-workspace-down = { };
          "Mod+Page_Up".focus-workspace-up = { };

          # Move
          "Mod+Ctrl+Left".move-column-left = { };
          "Mod+Ctrl+Right".move-column-right = { };
          "Mod+Ctrl+Down".move-window-down = { };
          "Mod+Ctrl+Up".move-window-up = { };
          "Mod+Ctrl+Page_Down".move-column-to-workspace-down = { };
          "Mod+Ctrl+Page_Up".move-column-to-workspace-up = { };

          # Sizing
          "Mod+R".switch-preset-column-width = { };
          "Mod+Ctrl+Shift+R".switch-preset-window-height = { };
          "Mod+Minus".set-column-width = {
            _args = [ "-10%" ];
          };
          "Mod+Equal".set-column-width = {
            _args = [ "+10%" ];
          };
          "Mod+Shift+Minus".set-window-height = {
            _args = [ "-10%" ];
          };
          "Mod+Shift+Equal".set-window-height = {
            _args = [ "+10%" ];
          };

          # Window state
          "Mod+V".toggle-window-floating = { };
          "Mod+Shift+V".switch-focus-between-floating-and-tiling = { };
          "Mod+Shift+F".fullscreen-window = { };
          "Mod+F".maximize-column = { };
          "Mod+O".toggle-overview = { };

          # Screenshots
          "Print".screenshot = { };
          "Ctrl+Print".screenshot-screen = { };
          "Alt+Print".screenshot-window = { };

          # Session
          "Mod+Q".close-window = { };
          "Mod+Shift+E".quit = { };
        };
      };
    };
  };
}
