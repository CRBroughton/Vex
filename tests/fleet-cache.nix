# VM test for the MVP's cache path: a fleet server (vex.server) serves its
# store over harmonia, signed; a fleet machine (vex.agent with its cache set)
# trusts that key and substitutes a path only the server has, and refuses it
# when it doesn't trust the key.
#
#   nix build .#checks.x86_64-linux.fleet-cache -L
{ pkgs, self }:

let
  # Test-only key pair, public on purpose. Never use it for a real cache.
  secretKey = pkgs.writeText "vex-test-cache-key" "vex-test-1:roTZ0EsJbdgBJgQQiz2L4cRnKY3TxczTMZ+ZjyaUiWXqEr9Z0NJdFa1V21LMy07y3axpGgezc653b58eJGaQLQ==";
  publicKey = "vex-test-1:6hK/WdDSXRWtVdtSzMtO8t2saRoHs3Oud2+fHiRmkC0=";
  otherKey = "other-1:yFrrZ8KZXb5py9tJdDj+JRn5bKRg8B1Ilz9wE+3bz/c=";

  # Registered only in the server's store. (The VMs share the host's store
  # read-only, so the client realises into a separate store to prove the
  # path really comes over the network.)
  payload = pkgs.writeText "vex-fleet-payload" "built on the fleet server\n";

  # The always-on Vex pieces these modules read; a real host gets them all
  # from mkHost.
  vexCore = [
    "${self}/modules/core/contrib.nix"
    "${self}/modules/auto-upgrade/nixos.nix"
  ];
in
pkgs.testers.runNixOSTest {
  name = "vex-fleet-cache";

  # vex.core sets nixpkgs.config (unfree policy), so nodes need their own pkgs.
  node.pkgsReadOnly = false;

  nodes = {
    server = {
      imports = vexCore ++ [ self.nixosModules.server ];
      vex.server = {
        enable = true;
        cache = {
          signKeyFile = "${secretKey}";
          # No tailscale in the test: open the cache on the test network.
          allowedInterfaces = [ "eth1" ];
        };
      };
      system.extraDependencies = [ payload ];
      nix.enable = true;
    };

    client = {
      imports = vexCore ++ [ self.nixosModules.agent ];
      vex.agent = {
        enable = true;
        # Never reached: the test is about the cache settings.
        repo = "https://example.invalid/fleet.git";
        cache = {
          url = "http://server:5000";
          inherit publicKey;
        };
      };
      # The VM has no internet; drop cache.nixos.org so only the fleet
      # cache is tried.
      nix.settings.substituters = pkgs.lib.mkForce [ "http://server:5000" ];
      systemd.services.comin.enable = false;
      nix.enable = true;
    };
  };

  testScript = ''
    start_all()
    server.wait_for_unit("harmonia.socket")

    with subtest("cache is reachable on the allowed interface"):
        client.wait_until_succeeds("curl -sf http://server:5000/nix-cache-info | grep -q StoreDir")
        client.succeed("curl -sf http://server:5000/nix-cache-info | grep -q 'Priority: 30'")

    with subtest("cache port is open only on the allowed interface"):
        server.succeed("iptables -S nixos-fw | grep -- '-i eth1' | grep -q 'dport 5000'")
        server.fail("iptables -S nixos-fw | grep -v -- '-i eth1' | grep -q 'dport 5000'")

    with subtest("vex.agent puts the fleet cache into nix.conf"):
        client.succeed("grep 'substituters' /etc/nix/nix.conf | grep -q 'http://server:5000'")
        client.succeed("grep 'trusted-public-keys' /etc/nix/nix.conf | grep -q '${publicKey}'")

    with subtest("an untrusted key is refused"):
        client.fail("nix-store --realise ${payload} --store /root/untrusted --option trusted-public-keys '${otherKey}'")

    with subtest("client substitutes a path only the server has"):
        client.succeed("nix-store --realise ${payload} --store /root/fleet")
        client.succeed("grep -q 'built on the fleet server' /root/fleet${payload}")
  '';
}
