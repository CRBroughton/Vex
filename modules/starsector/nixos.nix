# Starsector, a space game sold by its authors only: the download is public,
# and the game asks for the activation code when it first starts.
{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.vex.starsector;
in
{
  options.vex.starsector = {
    enable = lib.mkEnableOption "Starsector, a space combat and trading game (you need an activation code)";

    memory = lib.mkOption {
      type = lib.types.ints.positive;
      default = 2;
      description = "Memory for the game, in GB. Many or large mods need 4 or more.";
    };

    package = lib.mkOption {
      type = lib.types.package;
      default = pkgs.callPackage ../../pkgs/starsector { inherit (cfg) memory; };
      defaultText = lib.literalExpression "pkgs.callPackage ../../pkgs/starsector { inherit (cfg) memory; }";
      description = "The starsector package to use. Another one ignores `memory`.";
    };
  };

  config = lib.mkIf cfg.enable {
    assertions = [
      {
        assertion = pkgs.stdenv.hostPlatform.isx86_64;
        message = "vex.starsector: there is only an x86_64 build of it.";
      }
    ];

    environment.systemPackages = [ cfg.package ];
    vex.contrib.unfree.packages = [ "starsector" ];
  };
}
