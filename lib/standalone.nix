# Vex modules on any NixOS machine, without a fleet:
#
#   nixpkgs.lib.nixosSystem {
#     modules = [ ./configuration.nix (inputs.vex.lib.machine ./vex.json) ];
#   }
#
# vex.json is the same `modules` map a fleet host has ({ "modules": {
# "calendar": { ... } } }), edited with `vex add`, `vex set` and friends.
#
# Unlike mkHost this brings in nothing opinionated: no core (shell, nix
# settings, networking), no firewall defaults, no nixpkgs.config. Every
# vex module's options are declared (modules may read each other's), but
# only the ones listed are turned on. tests/modules.nix checks that a
# machine with an empty vex.json builds exactly the system it would
# without vex.
{ lib, vexFlake }:

file:
let
  registry = import ./modules.nix { inherit lib; };
  where = "vex.json";
  json = lib.importJSON file;
  mods = json.modules or { };

  # Not available outside a fleet, and why.
  unavailable = {
    agent = "it deploys a fleet machine from its hub: run vex join to put this machine in a fleet";
    server = "it runs a fleet's hub and builder: run vex setup to start a fleet";
    desktop = "it needs vex's own flake inputs (Noctalia), which only a fleet machine has for now";
  };

  # Declared on every machine: inert until listed. core and desktop are
  # left out (core always configures; desktop is above), firewall too: it
  # turns the firewall on by default, so it comes in only when listed.
  always = builtins.filter (
    m:
    !m.optional
    && m.nixos != null
    && !builtins.elem m.name [
      "core"
      "firewall"
      "desktop"
    ]
  ) registry.all;

  moduleNamed =
    name:
    registry.byName.${name} or (throw "${where}: unknown module \"${name}\". Known modules: ${
      lib.concatStringsSep ", " (
        builtins.filter (n: !(unavailable ? ${n})) (builtins.attrNames registry.byName)
      )
    }.");

  entry =
    name: opts:
    let
      m = moduleNamed name;
      namespaces = m.namespaces or [ m.name ];
      ns = builtins.head namespaces;
      hasEnable = (m.options.properties or { }) ? enable;
    in
    if unavailable ? ${name} then
      throw "${where}: \"${name}\" can't be used outside a fleet: ${unavailable.${name}}."
    else if builtins.length namespaces != 1 then
      throw "${where}: \"${name}\" is always on in a fleet and can't be listed."
    else if m.nixos == null then
      throw "${where}: \"${name}\" is a personal (Home Manager) module; outside a fleet only system modules work for now."
    else if !builtins.isAttrs opts then
      throw "${where}: \"${name}\" must map to its options ({} for the defaults)."
    else
      {
        imports =
          lib.optional m.optional vexFlake.nixosModules.${name} ++ lib.optional (name == "firewall") m.nixos;
        config.vex.${ns} = opts // lib.optionalAttrs hasEnable { enable = true; };
      };
in
{
  _file = toString file;
  imports = [
    ../modules/core/contrib.nix
  ]
  ++ map (m: m.nixos) always
  ++ lib.mapAttrsToList entry mods
  ++ [
    {
      # What this system was built with: vex ls compares it with vex.json
      # to tell applied modules from pending ones. Left out while nothing
      # is listed, so an empty vex.json changes nothing.
      environment.etc."vex/machine.json" = lib.mkIf (mods != { }) {
        text = builtins.toJSON json;
      };
    }
    {
      # Modules on by default in a fleet (ssh) stay off unless listed.
      config.vex = lib.listToAttrs (
        map
          (
            m: lib.nameValuePair (builtins.head (m.namespaces or [ m.name ])) { enable = lib.mkDefault false; }
          )
          (
            builtins.filter (
              m: !(mods ? ${m.name}) && ((m.options.properties or { }).enable.default or false) == true
            ) always
          )
      );
    }
  ];
}
