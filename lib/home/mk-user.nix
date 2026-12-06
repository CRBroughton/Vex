{
  inputs,
  optionalImportTree,
  ...
}:

{
  user,
  self ? null,
  system ? "x86_64-linux",
  stateVersion ? "25.05",
  usersDir ? (if self == null then ../../users else self + "/users"),
  externalModules ? [ ],
}:

let
  inherit (inputs.nixpkgs) lib;
  # Home halves are picked by each module's manifest `platforms`: the
  # Wayland-only desktop (niri, noctalia) is never imported on Darwin. That
  # isn't just dead weight: both import their upstream home-manager module
  # unconditionally, regardless of any enable flag, so a version mismatch or
  # an upstream bug there (e.g. noctalia's module double-declaring
  # `checkConfig`) could break a Mac config that will never use either.
  vexModules = import ../modules.nix { inherit lib; };
in
inputs.home-manager.lib.homeManagerConfiguration {
  pkgs = import inputs.nixpkgs {
    inherit system;
    config.allowUnfree = true;
    overlays = [ inputs.nix-vscode-extensions.overlays.default ];
  };
  modules =
    vexModules.home system
    ++ [ (usersDir + "/${user}") ]
    ++ (optionalImportTree (usersDir + "/${user}/modules"))
    ++ [ { home.stateVersion = stateVersion; } ]
    ++ externalModules;
  extraSpecialArgs = {
    inherit inputs;
  };
}
