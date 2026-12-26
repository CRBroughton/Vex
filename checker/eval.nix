# Shared by the checker scripts: one evaluated host and one evaluated user
# with every Vex module imported, optional ones included.
let
  root = ./..;
  vex = builtins.getFlake "git+file://${toString root}";
  inherit (vex.inputs.nixpkgs) lib;
  playground = root + "/playground";
in
{
  inherit root vex lib;

  registry = import (root + "/lib/modules.nix") { inherit lib; };

  host = vex.osLib.mkHost {
    self = playground;
    hostname = "server";
    users = [ "demo" ];
    externalModules = with vex.nixosModules; [
      ai
      media
      server
      agent
      raspberry-pi
    ];
  };

  user = vex.lib.mkUser {
    self = playground;
    user = "demo";
    externalModules = [ vex.homeModules.ai ];
  };
}
