# VM test for the fleet hub: a machine (vex.agent with hubUrl) reports its
# state to the server (vex.server.hub), signed with its SSH host key; the
# hub trusts it because hosts/<name>/host-key.pub is in the fleet repo,
# records it and turns changes into the activity feed. A machine cannot
# report as another.
#
#   nix build .#checks.x86_64-linux.fleet-hub -L
{ pkgs, self }:

let
  # Test-only cache key (the hub needs a server, the server a signed cache).
  secretKey = pkgs.writeText "vex-test-cache-key" "vex-test-1:roTZ0EsJbdgBJgQQiz2L4cRnKY3TxczTMZ+ZjyaUiWXqEr9Z0NJdFa1V21LMy07y3axpGgezc653b58eJGaQLQ==";

  vexCore = [
    "${self}/modules/core/contrib.nix"
    "${self}/modules/auto-upgrade/nixos.nix"
  ];
  vex = self.packages.${pkgs.stdenv.hostPlatform.system}.vex;
in
pkgs.testers.runNixOSTest {
  name = "vex-fleet-hub";
  node.pkgsReadOnly = false;

  nodes = {
    server = {
      imports = vexCore ++ [ self.nixosModules.server ];
      vex.server = {
        enable = true;
        cache = {
          signKeyFile = "${secretKey}";
          allowedInterfaces = [ "eth1" ];
        };
        hub = {
          enable = true;
          # A local bare repo stands in for GitHub (created by the test).
          repo = "file:///srv/fleet.git";
          allowedInterfaces = [ "eth1" ];
        };
      };
      services.openssh.enable = true;
      environment.systemPackages = [
        pkgs.git
        pkgs.jq
      ];
      nix.enable = true;
    };

    client = {
      imports = vexCore ++ [ self.nixosModules.agent ];
      vex.agent = {
        enable = true;
        # Never reachable: comin runs, fails to fetch, and says so.
        repo = "https://example.invalid/fleet.git";
        hubUrl = "http://server:5001";
      };
      services.openssh.enable = true; # generates the host key reports are signed with
      environment.systemPackages = [ vex ];
      nix.enable = true;
    };
  };

  testScript = ''
    start_all()
    client.wait_for_unit("sshd.service")
    server.wait_for_unit("sshd.service")

    with subtest("the fleet repo lists both machines' host keys"):
        client_key = client.succeed("cat /etc/ssh/ssh_host_ed25519_key.pub").strip()
        server_key = server.succeed("cat /etc/ssh/ssh_host_ed25519_key.pub").strip()
        server.succeed(
            "git init -q --bare -b main /srv/fleet.git",
            "mkdir -p /tmp/seed/hosts/client /tmp/seed/hosts/server",
            f"echo '{client_key}' > /tmp/seed/hosts/client/host-key.pub",
            f"echo '{server_key}' > /tmp/seed/hosts/server/host-key.pub",
            "cd /tmp/seed && git init -q -b main && git add -A"
            " && git -c user.name=t -c user.email=t@t commit -qm init"
            " && git push -q /srv/fleet.git main",
            "chown -R vex:vex /srv/fleet.git",
            "systemctl restart vex-hub",
        )
        server.wait_until_succeeds("test -f /var/lib/vex/repo/hosts/client/host-key.pub", timeout=60)

    with subtest("the report port is open only on the allowed interface"):
        server.succeed("iptables -S nixos-fw | grep -- '-i eth1' | grep -q 'dport 5001'")
        server.fail("iptables -S nixos-fw | grep -v -- '-i eth1' | grep -q 'dport 5001'")

    with subtest("the client's signed reports reach the hub"):
        server.wait_until_succeeds("test -f /var/lib/vex/reports/client.json", timeout=120)
        server.succeed(
            "jq -e '.report.host == \"client\" and .report.system != \"\"' /var/lib/vex/reports/client.json",
            "grep -q 'client.*reporting for the first time' /var/lib/vex/events.jsonl",
        )
        # comin runs and reports, or says why it cannot be read.
        server.wait_until_succeeds(
            "jq -e '.report.comin != null or .report.cominError != \"\"' /var/lib/vex/reports/client.json",
            timeout=60,
        )

    with subtest("a failed unit shows up in the activity feed"):
        client.succeed("systemd-run --unit=vex-boom false || true")
        server.wait_until_succeeds(
            "grep -q 'client.*failed units: vex-boom.service' /var/lib/vex/events.jsonl", timeout=60
        )
        server.succeed("jq -e '.report.failedUnits | index(\"vex-boom.service\")' /var/lib/vex/reports/client.json")

    with subtest("a machine cannot report as another"):
        out = client.fail(
            "vex report --once --hub=http://server:5001 --host=server 2>&1"
        )
        assert "signature does not match hosts/server/host-key.pub" in out, out
        server.fail("test -f /var/lib/vex/reports/server.json")
  '';
}
