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
in
rec {
  readJSON = path: if builtins.pathExists path then lib.importJSON path else null;

  # NixOS modules for a host's vex.json `modules`.
  hostModules =
    where: modules:
    lib.mapAttrsToList (
      name: opts:
      let
        m = moduleNamed where name;
        ns = namespaceOf where m;
      in
      if m.nixos == null then
        throw "${where}: \"${name}\" is a Home Manager module; set it in users/<name>/vex.json instead."
      else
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
    ) modules;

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
