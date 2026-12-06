# agenix rules: who can decrypt each secret. Generated from the repo, so it
# needs no editing when machines come and go:
#   - admins (admins.nix) can decrypt everything;
#   - hosts/<name>/host-key.pub (written by `just new-host`) makes <name> a
#     recipient of the secrets it needs;
#   - hosts/<name>.age holds that machine's private host key, for admins only
#     (`just install` puts it on the machine).
let
  admins = import ./admins.nix;

  hostsDir = ../hosts;
  hasKey = name: builtins.pathExists (hostsDir + "/${name}/host-key.pub");
  hosts = builtins.filter hasKey (builtins.attrNames (builtins.readDir hostsDir));
  keyOf =
    name:
    builtins.replaceStrings [ "\n" ] [ "" ] (builtins.readFile (hostsDir + "/${name}/host-key.pub"));
  modulesOf =
    name: (builtins.fromJSON (builtins.readFile (hostsDir + "/${name}/vex.json"))).modules or { };
  keysWhere = pred: map keyOf (builtins.filter pred hosts);

  everyHost = keysWhere (_: true);
  # Machines running the fleet server (the "server" module).
  servers = keysWhere (name: modulesOf name ? server);
in
{
  "cache-key.age".publicKeys = admins ++ servers;
  # Deploy key with write access: the builder pushes built/<host> branches.
  "builder-key.age".publicKeys = admins ++ servers;
  "tailscale-key.age".publicKeys = admins ++ everyHost;
}
// builtins.listToAttrs (
  map (name: {
    name = "hosts/${name}.age";
    value.publicKeys = admins;
  }) hosts
)
