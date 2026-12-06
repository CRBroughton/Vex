{
  description = "My Vex fleet: every machine, built and cached by the fleet server, deployed on push";

  inputs.vex.url = "github:CRBroughton/vex";

  outputs =
    { self, vex, ... }:
    let
      # Each host is hosts/<name>/vex.json (+ hardware.nix, extra.nix).
      # Add a machine: copy a host directory, edit its vex.json, list it here.
      host = hostname: vex.osLib.mkHost { inherit self hostname; };
    in
    {
      nixosConfigurations = {
        server = host "server";
        desktop = host "desktop";
      };
    };
}
