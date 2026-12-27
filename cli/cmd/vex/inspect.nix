# What vex apply shows before it builds: for the options each module owns,
# how a change of vex.json changes them, and which of them the machine's
# own configuration sets as well. Run by vex as
#
#   nix eval --json <flake>#nixosConfigurations.<host> --apply \
#     'sys: (<this file>) { inherit sys; applied = …; owns = …; }'
#
# sys is the machine's nixosSystem, built with lib.machine (lib/standalone.nix);
# applied is the modules map it runs now; owns is [ { module, path } ].
{
  sys,
  applied,
  owns,
}:
let
  inherit (sys.pkgs) lib;

  before = sys.extendModules {
    modules = [ { vex.standalone.modules = lib.mkForce applied; } ];
  };

  vexSource = sys.config.vex.standalone.source;
  nixpkgsSource = toString sys.pkgs.path;

  try =
    v:
    let
      r = builtins.tryEval v;
    in
    if r.success then { ok = r.value; } else { };

  # A value as one short line.
  show =
    v:
    let
      r = try (
        if lib.isDerivation v then
          v.name or "<package>"
        else if builtins.isFunction v then
          "<function>"
        else if builtins.isList v && builtins.length v > 8 then
          "[ ${toString (builtins.length v)} items ]"
        else
          builtins.toJSON v
      );
      s = r.ok or "<error>";
    in
    if builtins.stringLength s > 70 then builtins.substring 0 69 s + "…" else s;

  # Leaves under a value: { "a.b.c" = "<shown>"; }.
  # opts is the matching part of sys.options, to skip hidden aliases
  # (renamed options) whose reading prints a warning.
  hidden = opts: k: opts ? ${k} && lib.isOption opts.${k} && (opts.${k}.visible or true) == false;

  leaves =
    prefix: depth: opts: v:
    let
      r = try (builtins.seq v v);
    in
    if !(r ? ok) then
      { ${prefix} = "<error>"; }
    else if builtins.isAttrs r.ok && !lib.isDerivation r.ok && depth < 8 && !(r.ok ? _type) then
      lib.concatMapAttrs
        (
          k:
          leaves "${prefix}.${k}" (depth + 1) (
            if builtins.isAttrs opts && !lib.isOption opts then opts.${k} or { } else { }
          )
        )
        (
          lib.filterAttrs (k: _: !(hidden opts k)) (
            removeAttrs r.ok [
              "_module"
              "_freeformOptions"
            ]
          )
        )
    else if builtins.isFunction r.ok then
      { }
    else
      { ${prefix} = show r.ok; };

  valuesAt =
    config: path:
    let
      r = try (lib.attrByPath (lib.splitString "." path) null config);
    in
    if r ? ok then
      (
        if r.ok == null then
          { }
        else
          leaves path 0 (lib.attrByPath (lib.splitString "." path) { } sys.options) r.ok
      )
    else
      { ${path} = "<error>"; };

  changes = lib.concatMap (
    { module, path }:
    let
      was = valuesAt before.config path;
      now = valuesAt sys.config path;
      keys = lib.unique (builtins.attrNames was ++ builtins.attrNames now);
    in
    map (key: {
      inherit module key;
      before = was.${key} or null;
      after = now.${key} or null;
    }) (builtins.filter (key: (was.${key} or null) != (now.${key} or null)) keys)
  ) owns;

  # The options at or under a path, and the rest of the path below an
  # option that is itself a set (services.logind.settings.Login).
  optionsAt =
    opts: path:
    if lib.isOption opts then
      [
        {
          opt = opts;
          rest = path;
        }
      ]
    else if path == [ ] then
      collect opts 0
    else if builtins.isAttrs opts && opts ? ${builtins.head path} then
      optionsAt opts.${builtins.head path} (builtins.tail path)
    else
      [ ];

  collect =
    opts: depth:
    if lib.isOption opts then
      [
        {
          opt = opts;
          rest = [ ];
        }
      ]
    else if builtins.isAttrs opts && depth < 6 then
      lib.concatMap (k: collect opts.${k} (depth + 1)) (
        builtins.filter (k: k != "_module" && !(hidden opts k)) (builtins.attrNames opts)
      )
    else
      [ ];

  fromVex = file: lib.hasPrefix vexSource file;
  # NixOS's own modules; not nixpkgs' flake.nix, which modules written
  # inline in a nixosSystem call are attributed to.
  fromNixpkgs = file: lib.hasPrefix "${nixpkgsSource}/nixos/modules/" file;

  overlaps = lib.concatMap (
    { module, path }:
    lib.concatMap (
      { opt, rest }:
      let
        defs =
          (try (builtins.seq (builtins.length opt.definitionsWithLocations) opt.definitionsWithLocations)).ok
            or [ ];
        at = def: lib.hasAttrByPath rest def.value;
        mine = builtins.filter (d: !fromVex d.file && !fromNixpkgs d.file && at d) defs;
        vex = builtins.filter (d: fromVex d.file && at d) defs;
      in
      map (d: {
        inherit module;
        option = lib.showOption (opt.loc ++ rest);
        inherit (d) file;
        value = show (lib.getAttrFromPath rest d.value);
        vex = if vex == [ ] then null else show (lib.getAttrFromPath rest (builtins.head vex).value);
      }) mine
    ) (optionsAt sys.options (lib.splitString "." path))
  ) owns;
in
{
  inherit changes overlaps;
}
