# Generates each module's manifest `options` block (JSON Schema) from its Nix
# option declarations, so the manifest can never drift from the code.
#
#   nix eval --impure --json --file checker/manifest-options.nix
#
# Returns { <module> = <schema>; }. A module's schema describes `vex.<ns>`
# for its single namespace; a module with several namespaces (core) gets an
# object keyed by namespace. Options that cannot be expressed as JSON (a
# package, a function) are marked "x-nix-only": the TUI and vex.json cannot
# set them; hand-written Nix still can.
let
  inherit (import ./eval.nix)
    lib
    registry
    host
    user
    ;

  # Option type -> JSON Schema. Unknown types are Nix-only.
  typeSchema =
    type:
    let
      n = type.name;
      elem = type.nestedTypes.elemType or null;
      pattern = builtins.match "strMatching \"(.*)\"" n;
    in
    if n == "bool" then
      { type = "boolean"; }
    else if
      builtins.elem n [
        "str"
        "singleLineStr"
        "nonEmptyStr"
        "path"
        "separatedString"
      ]
    then
      { type = "string"; }
    else if lib.hasPrefix "strMatching" n then
      {
        type = "string";
      }
      // lib.optionalAttrs (pattern != null) { pattern = "^${builtins.head pattern}$"; }
    else if n == "int" then
      { type = "integer"; }
    else if n == "unsignedInt16" then
      {
        type = "integer";
        minimum = 0;
        maximum = 65535;
      }
    else if n == "positiveInt" then
      {
        type = "integer";
        minimum = 1;
      }
    else if n == "unsignedInt" then
      {
        type = "integer";
        minimum = 0;
      }
    else if n == "enum" then
      { enum = type.functor.payload.values; }
    else if n == "nullOr" then
      let
        inner = typeSchema elem;
      in
      if inner ? "x-nix-only" then
        inner
      else
        {
          anyOf = [
            inner
            { type = "null"; }
          ];
        }
    else if n == "listOf" then
      let
        inner = typeSchema elem;
      in
      if inner ? "x-nix-only" then
        inner
      else
        {
          type = "array";
          items = inner;
        }
    else if n == "attrsOf" then
      let
        inner = typeSchema elem;
      in
      if inner ? "x-nix-only" then
        inner
      else
        {
          type = "object";
          additionalProperties = inner;
        }
    else if n == "submodule" then
      optionSetSchema (type.getSubOptions [ ])
    else if n == "attrs" then
      { type = "object"; }
    else
      {
        "x-nix-only" = true;
        "x-nix-type" = type.description;
      };

  # JSON-safe default, or null when there is none to show.
  jsonDefault =
    opt:
    if opt ? defaultText then
      { "x-nix-default" = opt.defaultText.text or (toString opt.defaultText); }
    else if !(opt ? default) then
      { }
    else if builtins.isPath opt.default then
      { "x-nix-default" = "a file bundled with Vex"; }
    else
      let
        r = builtins.tryEval (
          let
            json = builtins.toJSON opt.default;
          in
          builtins.seq json json
        );
      in
      if r.success && !(lib.isDerivation opt.default) then
        { default = builtins.fromJSON r.value; }
      else
        { };

  optionSchema =
    opt:
    typeSchema opt.type
    // jsonDefault opt
    // lib.optionalAttrs (opt ? description && opt.description != null) {
      description = lib.trim (opt.description.text or opt.description);
    };

  optionSetSchema =
    set:
    let
      children = removeAttrs set [ "_module" ];
      isOpt = v: lib.isOption v;
      properties = lib.mapAttrs (_: v: if isOpt v then optionSchema v else optionSetSchema v) children;
      required = builtins.filter (
        n: isOpt children.${n} && !(children.${n} ? default) && !(children.${n} ? defaultText)
      ) (builtins.attrNames children);
    in
    {
      type = "object";
      inherit properties;
      additionalProperties = false;
    }
    // lib.optionalAttrs (required != [ ]) { inherit required; };

  # Both halves of a module may declare options under the same namespace;
  # merge them (Home Manager's extra options are added to the NixOS ones).
  namespaceSchema =
    ns:
    let
      fromHost = host.options.vex.${ns} or { };
      fromUser = user.options.vex.${ns} or { };
    in
    optionSetSchema (lib.recursiveUpdate fromUser fromHost);

  moduleSchema =
    m:
    let
      namespaces = m.namespaces or [ m.name ];
    in
    if builtins.length namespaces == 1 then
      namespaceSchema (builtins.head namespaces)
    else
      {
        type = "object";
        properties = lib.genAttrs namespaces namespaceSchema;
        additionalProperties = false;
      };
in
lib.listToAttrs (map (m: lib.nameValuePair m.name (moduleSchema m)) registry.all)
