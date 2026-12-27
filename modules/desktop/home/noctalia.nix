{
  config,
  lib,
  inputs,
  pkgs,
  ...
}:

let
  cfg = config.vex.desktop.noctalia;
in
{
  imports = [ inputs.noctalia.homeModules.default ];

  options.vex.desktop.noctalia = {
    enable = lib.mkEnableOption "Noctalia, an all-in-one Wayland shell (bar, launcher, control center, lock screen, wallpaper theming)";
  };

  config = lib.mkIf cfg.enable {
    programs.noctalia = {
      enable = true;
      systemd.enable = true;
      # nixpkgs' build, from cache.nixos.org. The flake's own is compiled on
      # the machine, which takes more memory than a small one has.
      package = lib.mkOverride 900 pkgs.noctalia;

      settings = {
        wallpaper.default.path = "${config.vex.desktop.wallpaper}";

        plugins = {
          enabled = [ "vex/cheatsheet" ];
          source = [
            {
              name = "vex";
              kind = "path";
              location = "${./noctalia-plugins}";
              enabled = true;
            }
          ];
        };
      };
    };
  };
}
