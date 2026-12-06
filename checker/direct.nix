# Isolation checker v1: lists every option path each Vex module file writes
# itself, so writes outside the module's own `vex.*` namespace are visible.
#
#   nix eval --impure --json --file checker/direct.nix
#
# Method: import each file under modules/, call it with the arguments of a
# real evaluated host (or user), take the config it returns and unwrap
# mkIf / mkMerge / mkOverride / mkOrder, stopping at option boundaries of the
# evaluated option tree. Every mkIf branch is walked whatever its condition,
# so a module is checked as if fully enabled.
#
# Known limits (see the platform design doc): writes made by upstream
# modules on a Vex module's behalf (e.g. programs.niri enabling polkit) are
# not seen; that needs a value diff against a baseline host.
let
  inherit (import ./eval.nix)
    root
    vex
    lib
    registry
    host
    user
    ;

  # Writes any module may make without declaring them.
  alwaysAllowed = [
    "environment.systemPackages"
    "home.packages"
    "assertions"
    "warnings"
  ];

  # modules/<name>/home.nix and modules/<name>/home/** are Home Manager code;
  # every other .nix file under modules/ is NixOS code.
  allFiles = map (f: lib.removePrefix "${toString root}/" (toString f)) (
    builtins.filter (lib.hasSuffix ".nix") (lib.filesystem.listFilesRecursive (root + "/modules"))
  );
  isHome =
    f:
    builtins.elem (builtins.elemAt (lib.splitString "/" f) 2) [
      "home.nix"
      "home"
    ];
  homeFiles = builtins.filter isHome allFiles;
  systemFiles = builtins.filter (f: !isHome f) allFiles;

  # Lowest override priority (mkForce = 50, mkDefault = 1000, ...) found inside
  # a value, e.g. a mkDefault nested in a submodule's settings. Depth-limited;
  # derivations and values that throw are skipped.
  nestedPriority =
    depth: v:
    let
      r = builtins.tryEval (
        if depth == 0 || !builtins.isAttrs v || lib.isDerivation v then
          null
        else if (v._type or null) == "override" then
          v.priority
        else
          let
            found = builtins.filter (p: p != null) (
              map (nestedPriority (depth - 1)) (
                if (v._type or null) == "if" || (v._type or null) == "order" then
                  [ v.content ]
                else if (v._type or null) == "merge" then
                  v.contents
                else
                  builtins.attrValues v
              )
            );
          in
          if found == [ ] then null else lib.foldl' lib.min (builtins.head found) found
      );
    in
    if r.success then r.value else null;

  keyed =
    option:
    builtins.elem option.type.name [
      "attrsOf"
      "lazyAttrsOf"
    ];

  # Keys that are not plain identifiers are quoted: home.file.".pi/agent/x".
  quote = k: if builtins.match "[A-Za-z_][A-Za-z0-9_'-]*" k != null then k else ''"${k}"'';

  # Paths a config value writes, unwrapping the module system's properties.
  writes =
    options: path: priority: v:
    let
      # Values may read options that are unset on this host; a throw just
      # means "plain value", never a failed report.
      safe =
        test:
        let
          r = builtins.tryEval (test v);
        in
        r.success && r.value;
      type = if safe (x: builtins.isAttrs x && x ? _type) then v._type else null;
      option = lib.attrByPath path null options;
      leaf = {
        path = lib.concatStringsSep "." path;
        priority = if priority != null then priority else nestedPriority 8 v;
      };
    in
    if type == "if" then
      writes options path priority v.content
    else if type == "merge" then
      lib.concatMap (writes options path priority) v.contents
    else if type == "override" then
      writes options path v.priority v.content
    else if type == "order" then
      writes options path priority v.content
    else if path != [ ] && lib.isOption option && keyed option && safe builtins.isAttrs then
      # attrsOf options (systemd.services, home.file, ...): one write per key,
      # so a module can own `systemd.services.vex-build-fleet` alone.
      map (
        k:
        leaf
        // {
          path = "${leaf.path}.${quote k}";
        }
      ) (builtins.attrNames v)
    else if path != [ ] && (option == null || lib.isOption option) then
      [ leaf ]
    else if safe (x: builtins.isAttrs x && !lib.isDerivation x) then
      lib.concatLists (lib.mapAttrsToList (n: c: writes options (path ++ [ n ]) priority c) v)
    else
      [ leaf ];

  scan =
    scope: eval: args: file:
    let
      imported = import (root + "/${file}");
      module = if builtins.isFunction imported then imported args else imported;
      config =
        module.config or (removeAttrs module [
          "imports"
          "options"
          "_file"
          "meta"
        ]);
      all = lib.unique (writes eval.options [ ] null config);

      module' = registry.byName.${builtins.elemAt (lib.splitString "/" file) 1};
      namespaces = module'.namespaces or [ module'.name ];
      owns = module'.owns or [ ];
      contributes = module'.contributes or [ ];

      # `a.b` owns `a.b` and `a.b.c`; a trailing `*` matches any suffix.
      covers =
        pattern: path:
        if lib.hasSuffix "*" pattern then
          lib.hasPrefix (lib.removeSuffix "*" pattern) path
        else
          path == pattern || lib.hasPrefix "${pattern}." path;

      vexNs = w: builtins.elemAt (lib.splitString "." w.path) 1;
      isVex = w: lib.hasPrefix "vex." w.path;
      outside = builtins.filter (w: !isVex w) all;
    in
    {
      inherit file scope outside;
      module = module'.name;
      # Outside writes neither always allowed nor listed in the manifest's `owns`.
      undeclared = builtins.filter (
        w: !(builtins.elem w.path alwaysAllowed) && !(builtins.any (p: covers p w.path) owns)
      ) outside;
      # Writes to another module's vex.* options.
      foreign = builtins.filter (
        w: isVex w && vexNs w != "contrib" && !(builtins.elem (vexNs w) namespaces)
      ) all;
      # vex.contrib.<point> writes whose point is not in the manifest's `contributes`.
      undeclaredContrib = builtins.filter (
        w:
        isVex w
        && vexNs w == "contrib"
        && !(builtins.elem (builtins.elemAt (lib.splitString "." w.path) 2) contributes)
      ) all;
      imports = map (
        i:
        if builtins.isPath i || builtins.isString i then
          lib.removePrefix "${toString root}/" (toString i)
        else
          "<upstream module>"
      ) (module.imports or [ ]);
      priorityOutside = builtins.filter (w: w.priority != null && !lib.hasPrefix "vex." w.path) all;
    };

  systemArgs = {
    inherit lib;
    inherit (host) config options pkgs;
    inherit (vex) inputs;
    modulesPath = "${vex.inputs.nixpkgs}/nixos/modules";
  };
  homeArgs = {
    inherit lib;
    inherit (user) config options pkgs;
    inherit (vex) inputs;
  };

  # Two modules whose `owns` patterns overlap: each raw option has one owner.
  claims = lib.concatMap (
    m:
    map (p: {
      module = m.name;
      pattern = p;
    }) (m.owns or [ ])
  ) registry.all;
  overlaps =
    a: b:
    let
      stem = p: lib.removeSuffix "*" p;
    in
    lib.hasPrefix (stem a) (stem b) || lib.hasPrefix (stem b) (stem a);
  conflicts = lib.concatMap (
    a:
    map (b: {
      modules = [
        a.module
        b.module
      ];
      patterns = [
        a.pattern
        b.pattern
      ];
    }) (builtins.filter (b: a.module < b.module && overlaps a.pattern b.pattern) claims)
  ) claims;
in
{
  files =
    map (scan "system" host systemArgs) systemFiles ++ map (scan "home" user homeArgs) homeFiles;
  inherit conflicts;
}
