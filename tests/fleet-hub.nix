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
    server =
      { nodes, ... }:
      {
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
            # Only the client may use ssh vex@server; the test checks a
            # login from anywhere else (the server itself) is refused.
            sshFrom = [
              nodes.client.networking.primaryIPAddress
              nodes.client.networking.primaryIPv6Address
            ];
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
      environment.systemPackages = [
        vex
        pkgs.util-linux # script: a terminal for ssh -t
      ];
      nix.enable = true;
    };
  };

  testScript = ''
    import json

    start_all()
    client.wait_for_unit("sshd.service")
    server.wait_for_unit("sshd.service")

    with subtest("the fleet repo lists both machines' host keys"):
        client_key = client.succeed("cat /etc/ssh/ssh_host_ed25519_key.pub").strip()
        server_key = server.succeed("cat /etc/ssh/ssh_host_ed25519_key.pub").strip()
        # Two people: ada may change everything, sam only the client.
        client.succeed("ssh-keygen -q -t ed25519 -N ''' -f /root/ada", "ssh-keygen -q -t ed25519 -N ''' -f /root/sam")
        ada = client.succeed("cat /root/ada.pub").strip()
        sam = client.succeed("cat /root/sam.pub").strip()
        fleet_json = json.dumps({"people": {
            "ada": {"keys": [ada], "hosts": ["*"]},
            "sam": {"keys": [sam], "hosts": ["client"]},
        }})
        server.succeed(
            "git init -q --bare -b main /srv/fleet.git",
            "mkdir -p /tmp/seed/hosts/client /tmp/seed/hosts/server",
            "echo '{\"host\": \"client\", \"system\": \"x86_64-linux\", \"stateVersion\": \"25.05\", \"modules\": {}}' > /tmp/seed/hosts/client/vex.json",
            f"echo '{fleet_json}' > /tmp/seed/fleet.json",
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

    ssh = "ssh -o StrictHostKeyChecking=no -o BatchMode=yes"

    with subtest("ssh vex@server shows each person what fleet.json lets them see"):
        out = client.succeed(f"{ssh} -i /root/ada vex@server status")
        assert "client" in out and "server" in out, out
        # The commit subject comes from git: sshd runs vex through its wrapper.
        assert out.splitlines()[0].rstrip().endswith(" init"), out
        out = client.succeed(f"{ssh} -i /root/ada vex@server whoami")
        assert "ada; may change everything (admin)" in out, out
        out = client.succeed(f"{ssh} -i /root/sam vex@server status")
        assert "client" in out and "server" not in out, out

    with subtest("an edit over ssh is pushed to the fleet repo as its author"):
        out = client.succeed(f"{ssh} -i /root/ada vex@server add client tailscale authKeyFile=/run/k")
        assert "add tailscale to client" in out, out
        server.succeed(
            "git -c safe.directory='*' -C /srv/fleet.git log -1 --format='%an %s' main | grep -qx 'ada ✨ feat: add tailscale to client'",
            "git -c safe.directory='*' -C /srv/fleet.git show main:hosts/client/vex.json | jq -e '.modules.tailscale.authKeyFile == \"/run/k\"'",
        )
        server.wait_until_succeeds("grep -q 'ada: add tailscale to client' /var/lib/vex/events.jsonl")

    with subtest("ssh vex@server refuses what fleet.json does not allow"):
        out = client.fail(f"{ssh} -i /root/sam vex@server add server tailscale 2>&1")
        assert "sam may not change server" in out, out
        out = client.fail(f"{ssh} -i /root/ada vex@server add client tailscle 2>&1")
        assert 'did you mean "tailscale"' in out, out
        # A fleet.json key runs vex serve, never a shell.
        out = client.fail(f"{ssh} -i /root/ada vex@server cat /etc/shadow 2>&1")
        assert "unknown command" in out, out
        # A key not in fleet.json gets nothing.
        client.succeed("ssh-keygen -q -t ed25519 -N ''' -f /root/eve")
        client.fail(f"{ssh} -i /root/eve vex@server status")

    with subtest("ssh vex@server is refused from addresses outside sshFrom"):
        server.succeed(f"echo '{client.succeed('cat /root/ada').strip()}' > /root/ada && chmod 600 /root/ada")
        out = server.fail(f"{ssh} -i /root/ada vex@localhost status 2>&1")
        assert "Permission denied" in out, out

    with subtest("ssh -t vex@server opens the dashboard"):
        # script gives ssh a terminal: sized, since a 0x0 one only gets "make
        # the terminal bigger". It never answers the start-up colour query,
        # which waits 5s and eats any key sent meanwhile, so q comes later.
        out = client.succeed(
            "(sleep 10; printf q) | TERM=xterm-256color timeout 60 script -qec"
            " 'stty cols 120 rows 40; ssh -tt -o StrictHostKeyChecking=no -i /root/ada vex@server' /dev/null"
        )
        for want in ["Fleet", "Hosts", "Activity", "client", "Status"]:
            assert want in out, f"{want} missing from the dashboard: {out[-2000:]}"
  '';
}
