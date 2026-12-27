{
  description = "My Vex fleet: every machine, built and cached by the fleet server, deployed on push";

  inputs.vex.url = "github:CRBroughton/vex";

  outputs =
    { self, vex, ... }:
    {
      # Every hosts/<name>/vex.json is a machine (+ optional hardware.nix,
      # disk.nix, extra.nix): `vex join` adds one, nothing to list here.
      nixosConfigurations = vex.osLib.mkFleet { inherit self; };
    };
}
