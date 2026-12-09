# Which unfree packages may be installed: all of them, or only those
# modules ask for (vex.contrib.unfree.packages). Kept out of contrib.nix so
# a machine that only borrows vex modules (vex.lib.machine) keeps its own
# nixpkgs.config.
{ config, lib, ... }:

{
  options.vex.core.nixpkgs.allowAllUnfree = lib.mkOption {
    type = lib.types.bool;
    default = true;
    description = ''
      Allow every unfree package. When false, only packages listed in
      `vex.contrib.unfree.packages` are allowed, so each unfree package can
      be traced to the module that asked for it.
    '';
  };

  config.nixpkgs.config =
    if config.vex.core.nixpkgs.allowAllUnfree then
      { allowUnfree = true; }
    else
      {
        allowUnfreePredicate = pkg: builtins.elem (lib.getName pkg) config.vex.contrib.unfree.packages;
      };
}
