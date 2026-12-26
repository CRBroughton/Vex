# Hosts and users as data: turns the `modules` map of a vex.json into
# ordinary Nix modules. No bundle logic lives here: bundles are resolved
# outside Nix (by `vex resolve`, later) so the plan and the build can't drift.
#
#   hosts/<host>/vex.json   { host, system, stateVersion, users, modules }
#   users/<user>/vex.json   { modules }
#
# `modules` maps a module name to its options. Listing a module turns it on
# (sets its `enable`, when it has one); options left out take the module's
# defaults.
#
# A user's modules are their defaults, on every machine they use. A host
# can list personal (Home Manager only) modules too, for its users: its
# options merge over the user's, and `false` turns a default off on that
# machine only.
{ lib, vexFlake }:

let
  registry = import ./modules.nix { inherit lib; };

  moduleNamed =
    where: name:
    registry.byName.${name}
      or (throw "${where}: unknown module \"${name}\". Known modules: ${lib.concatStringsSep ", " (builtins.attrNames registry.byName)}.");

  namespaceOf =
    where: m:
    let
      namespaces = m.namespaces or [ m.name ];
    in
    if builtins.length namespaces == 1 then
      builtins.head namespaces
    else
      throw "${where}: \"${m.name}\" is always on and cannot be listed in modules.";

  hasEnable = m: (m.options.properties or { }) ? enable;

  settings = m: opts: opts // lib.optionalAttrs (hasEnable m) { enable = true; };

  # Only a Home Manager half: the kind a host can list for its users.
  personal = m: m.nixos == null && m.home != null;
in
rec {
  readJSON = path: if builtins.pathExists path then lib.importJSON path else null;

  # NixOS modules for a host's vex.json `modules`.
  # Personal modules are left to homeOver.
  hostModules =
    where: hasUsers: modules:
    lib.concatLists (
      lib.mapAttrsToList (
        name: opts:
        let
          m = moduleNamed where name;
          ns = namespaceOf where m;
        in
        if personal m then
          lib.optional (!hasUsers) (
            throw "${where}: \"${name}\" is a personal (Home Manager) module, and this host has no user with a users/<name>/vex.json to run it for."
          )
        else if opts == false then
          throw "${where}: false only turns off a user's default on this machine; to turn \"${name}\" off, remove it."
        else
          [
            {
              imports = lib.optional m.optional vexFlake.nixosModules.${name};
              config = {
                vex.${ns} = settings m opts;
              }
              # A module with a Home Manager half is turned on for every user on
              # the host too; per-user options go in users/<name>/vex.json.
              // lib.optionalAttrs (m.home != null && hasEnable m) {
                home-manager.sharedModules = [ { vex.${ns}.enable = true; } ];
              };
            }
          ]
      ) modules
    );

  # A user's modules on a host: their defaults with the host's personal
  # entries over them (options merged, false turning one off).
  homeOver =
    where: userMods: hostMods:
    let
      entries = lib.filterAttrs (name: _: personal (moduleNamed where name)) hostMods;
      merged = lib.mapAttrs (
        name: opts: if userMods ? ${name} then lib.recursiveUpdate userMods.${name} opts else opts
      ) (lib.filterAttrs (_: opts: opts != false) entries);
    in
    lib.filterAttrs (name: _: (entries.${name} or { }) != false) (userMods // merged);

  # Home Manager modules for a user's vex.json `modules`, on `system`.
  userModules =
    where: system: modules:
    lib.mapAttrsToList (
      name: opts:
      let
        m = moduleNamed where name;
        ns = namespaceOf where m;
      in
      if m.home == null then
        throw "${where}: \"${name}\" is a NixOS module; set it in hosts/<host>/vex.json instead."
      else if !(registry.supports system m) then
        throw "${where}: \"${name}\" does not support ${system} (its manifest lists ${lib.concatStringsSep ", " m.platforms})."
      else
        {
          imports = lib.optional m.optional m.home;
          config.vex.${ns} = settings m opts;
        }
    ) modules;

  # Fails clearly on vex.json features that need the resolver.
  checkHost =
    where: host:
    assert lib.assertMsg (
      (host.bundles or [ ]) == [ ]
    ) "${where}: bundles are not supported yet; list modules under \"modules\" instead.";
    assert lib.assertMsg ((host.apps or [ ]) == [ ]) "${where}: apps are not supported yet.";
    host;
}
