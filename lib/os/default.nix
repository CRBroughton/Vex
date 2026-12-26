{
  inputs,
  import-tree,
  optionalImportTree,
  ...
}:
let
  inherit (inputs.nixpkgs) lib;
  mkHost = import ./mk-host.nix { inherit inputs import-tree optionalImportTree; };
in
{
  inherit mkHost;

  # Every hosts/<name>/vex.json in a fleet repo, as nixosConfigurations: a
  # machine is added by adding its directory, nothing to list. args go to
  # each mkHost (externalModules, for example).
  mkFleet =
    {
      self,
      hostsDir ? self + "/hosts",
      ...
    }@args:
    let
      dirs = lib.filterAttrs (
        name: type: type == "directory" && builtins.pathExists (hostsDir + "/${name}/vex.json")
      ) (builtins.readDir hostsDir);
    in
    lib.mapAttrs (
      hostname: _: mkHost (builtins.removeAttrs args [ "hostsDir" ] // { inherit hostname hostsDir; })
    ) dirs;
}
