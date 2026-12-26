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
  data = import ../data.nix {
    inherit lib;
    vexFlake = inputs.self;
  };

  # users/<name>/default.nix (Nix) wins; otherwise users/<name>/vex.json
  # (data). Standalone Home Manager also needs a username and home
  # directory, which default from the user name and the platform.
  userData = data.readJSON (usersDir + "/${user}/vex.json");
  isDarwin = lib.hasSuffix "darwin" system;
  username = if userData == null then user else userData.username or user;
  userModule =
    if builtins.pathExists (usersDir + "/${user}/default.nix") || userData == null then
      usersDir + "/${user}"
    else
      {
        imports = data.userModules "users/${user}/vex.json" system (userData.modules or { });
        home = {
          inherit username;
          homeDirectory =
            userData.homeDirectory or (if isDarwin then "/Users/${username}" else "/home/${username}");
          stateVersion = lib.mkIf (userData ? stateVersion) userData.stateVersion;
        };
      };
in
inputs.home-manager.lib.homeManagerConfiguration {
  pkgs = import inputs.nixpkgs {
    inherit system;
    config.allowUnfree = true;
    overlays = [ inputs.nix-vscode-extensions.overlays.default ];
  };
  modules =
    vexModules.home system
    ++ [ userModule ]
    ++ (optionalImportTree (usersDir + "/${user}/modules"))
    ++ [ { home.stateVersion = lib.mkDefault stateVersion; } ]
    ++ externalModules;
  extraSpecialArgs = {
    inherit inputs;
  };
}
