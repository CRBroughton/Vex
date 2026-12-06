# The module registry: every directory under modules/ is one Vex module,
#
#   modules/<name>/manifest.json   name, description, platforms, optional
#   modules/<name>/nixos.nix       NixOS half (or nixos/default.nix), if any
#   modules/<name>/home.nix        Home Manager half (or home/default.nix), if any
#
# Non-optional modules are imported by mkHost and mkUser automatically;
# optional ones only through the flake's nixosModules / homeModules, so hosts
# that don't use them never fetch their upstream inputs.
{ lib }:

let
  root = ../modules;

  names = lib.attrNames (lib.filterAttrs (_: type: type == "directory") (builtins.readDir root));

  load =
    name:
    let
      dir = root + "/${name}";
      manifest = lib.importJSON (dir + "/manifest.json");
      half =
        kind:
        if builtins.pathExists (dir + "/${kind}.nix") then
          dir + "/${kind}.nix"
        else if builtins.pathExists (dir + "/${kind}/default.nix") then
          dir + "/${kind}"
        else
          null;
    in
    assert lib.assertMsg (
      manifest.name == name
    ) "modules/${name}/manifest.json has name \"${manifest.name}\"; it must match its directory.";
    {
      optional = false;
    }
    // manifest
    // {
      inherit dir;
      nixos = half "nixos";
      home = half "home";
    };

  all = map load names;

  # A platform entry is a full system ("x86_64-linux") or a kernel ("linux").
  supports =
    system: module:
    builtins.elem system module.platforms
    || builtins.elem (lib.last (lib.splitString "-" system)) module.platforms;

  auto = builtins.filter (m: !m.optional) all;
in
{
  inherit all supports;

  byName = lib.listToAttrs (map (m: lib.nameValuePair m.name m) all);

  # NixOS halves mkHost imports on every host.
  nixos = map (m: m.nixos) (builtins.filter (m: m.nixos != null) auto);

  # Home Manager halves imported for a user on `system`.
  home = system: map (m: m.home) (builtins.filter (m: m.home != null && supports system m) auto);
}
