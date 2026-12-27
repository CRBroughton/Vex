{
  inputs,
  ...
}:

{
  hostname,
  self ? null,
  users ? [ ],
  hostsDir ? (if self == null then ../../hosts else self + "/hosts"),
  usersDir ? (if self == null then ../../users else self + "/users"),
  hostModule ? hostsDir + "/${hostname}",
  userModules ? map (user: usersDir + "/${user}/common.nix") users,
  system ? "x86_64-linux",
  stateVersion ? "25.05",
  externalModules ? [ ],
}:

let
  inherit (inputs.nixpkgs) lib;
  vexModules = import ../modules.nix { inherit lib; };
  data = import ../data.nix {
    inherit lib;
    vexFlake = inputs.self;
  };

  hostDir = hostsDir + "/${hostname}";
  secretsDir = builtins.dirOf hostsDir + "/secrets";

  fleetHostKeys = lib.concatMap (
    name:
    let
      pub = hostsDir + "/${name}/host-key.pub";
    in
    lib.optional (builtins.pathExists pub) (lib.trim (builtins.readFile pub))
  ) (builtins.attrNames (lib.filterAttrs (_: t: t == "directory") (builtins.readDir hostsDir)));

  # The hub server's host key: its agents run the actions it signs. The
  # host the agent's hubUrl names, or else every server with the hub on
  # (vex.server.hub.enable, which follows builder.enable).
  readKey = name: lib.trim (builtins.readFile (hostsDir + "/${name}/host-key.pub"));
  hasKey = name: builtins.pathExists (hostsDir + "/${name}/host-key.pub");
  hubUrlHost =
    let
      url = ((host.modules or { }).agent or { }).hubUrl or null;
      m = if url == null then null else builtins.match "[a-z]+://([^:/]+).*" url;
    in
    if m == null then null else builtins.head m;
  hubServers = builtins.filter (
    name:
    let
      d = data.readJSON (hostsDir + "/${name}/vex.json");
      server = (d.modules or { }).server or { };
      hub = server.hub or { };
    in
    d != null && (hub.enable or ((server.builder or { }).enable or false)) && hasKey name
  ) (builtins.attrNames (lib.filterAttrs (_: t: t == "directory") (builtins.readDir hostsDir)));
  hubKeys =
    if hubUrlHost != null && hasKey hubUrlHost then
      [ (readKey hubUrlHost) ]
    else
      map readKey hubServers;

  # A host is data-driven when hosts/<name>/vex.json exists: then system,
  # stateVersion, users and modules come from it, and the host directory
  # holds optional hardware.nix, disk.nix (disko) and extra.nix
  # (hand-written) instead of a default.nix.
  hostData = data.readJSON (hostDir + "/vex.json");
  where = "hosts/${hostname}/vex.json";
  host =
    if hostData == null then
      null
    else
      assert lib.assertMsg (
        hostData.host == hostname
      ) "${where}: \"host\" is \"${hostData.host}\" but the directory is \"${hostname}\".";
      data.checkHost where hostData;

  system' = if host == null then system else host.system;
  stateVersion' = if host == null then stateVersion else host.stateVersion;
  users' = if host == null then users else host.users or [ ];
  # Users configured as data, who can take the host's personal modules.
  dataUsers = builtins.filter (user: builtins.pathExists (usersDir + "/${user}/vex.json")) users';

  hostModules =
    if host == null then
      [ hostModule ]
    else
      [
        { networking.hostName = host.host; }
      ]
      # On a server: every machine's host key may fetch from its store over
      # SSH, which is how vex join installs from the cache before the tailnet.
      ++ lib.optional ((host.modules or { }) ? server) {
        vex.server.cache.sshKeys = lib.mkDefault fleetHostKeys;
        # The server's own secrets go with the server role, so moving it
        # (vex server move) needs no hand-written Nix.
        age.secrets = lib.listToAttrs (
          map (s: lib.nameValuePair s { file = lib.mkDefault (secretsDir + "/${s}.age"); }) (
            builtins.filter (s: builtins.pathExists (secretsDir + "/${s}.age")) [
              "cache-key"
              "builder-key"
            ]
          )
        );
        # It builds every machine: ARM ones (a Raspberry Pi) under QEMU,
        # from before the first one is added (vex join builds its image).
        boot.binfmt.emulatedSystems = lib.mkIf (system' == "x86_64-linux") (
          lib.mkDefault [ "aarch64-linux" ]
        );
      }
      ++ lib.optional ((host.modules or { }) ? agent && hubKeys != [ ]) {
        vex.agent.hubKeys = lib.mkDefault hubKeys;
      }
      # hardware.nix: written by the install (nixos-generate-config); a new
      # machine has none until then.
      ++ lib.optional (builtins.pathExists (hostDir + "/hardware.nix")) (hostDir + "/hardware.nix")
      # disk.nix: the disko layout nixos-anywhere installs with.
      ++ lib.optional (builtins.pathExists (hostDir + "/disk.nix")) (hostDir + "/disk.nix")
      ++ lib.optional (builtins.pathExists (hostDir + "/extra.nix")) (hostDir + "/extra.nix")
      ++ data.hostModules where (dataUsers != [ ]) (host.modules or { });

  # The system account: users/<name>/common.nix when there is one; a data
  # host falls back to a plain normal user.
  accountModules =
    if host == null then
      userModules
    else
      map (
        user:
        let
          common = usersDir + "/${user}/common.nix";
        in
        if builtins.pathExists common then common else { users.users.${user}.isNormalUser = true; }
      ) users';

  # A user's Home Manager config, in order of preference: a per-host
  # override, users/<name>/default.nix, users/<name>/vex.json.
  homeFor =
    user:
    let
      hostHome = hostsDir + "/${hostname}/users/${user}/home.nix";
      nixHome = usersDir + "/${user}/default.nix";
      userData = data.readJSON (usersDir + "/${user}/vex.json");
    in
    if builtins.pathExists hostHome then
      import hostHome
    else if builtins.pathExists nixHome then
      import nixHome
    else if userData != null then
      {
        imports = data.userModules "users/${user}/vex.json (with ${where})" system' (
          data.homeOver where (userData.modules or { }) (if host == null then { } else host.modules or { })
        );
        home.stateVersion = userData.stateVersion or stateVersion';
      }
    else
      throw "users/${user}: no default.nix or vex.json";
in
inputs.nixpkgs.lib.nixosSystem {
  system = system';
  modules =
    vexModules.nixos
    ++ hostModules
    ++ accountModules
    ++ [
      inputs.home-manager.nixosModules.home-manager
      inputs.agenix.nixosModules.default
      inputs.disko.nixosModules.disko
      {
        system.stateVersion = stateVersion';

        # pkgs.vscode-marketplace, for vex.vscode (as in mk-user.nix).
        nixpkgs.overlays = [ inputs.nix-vscode-extensions.overlays.default ];

        home-manager = {
          useGlobalPkgs = true;
          useUserPackages = true;
          extraSpecialArgs = {
            inherit inputs;
          };
          sharedModules = vexModules.home system';
          users = lib.genAttrs users' homeFor;
        };
      }
    ]
    ++ externalModules;
  specialArgs = {
    inherit inputs;
  };
}
