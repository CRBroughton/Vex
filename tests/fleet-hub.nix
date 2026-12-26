# VM test for the fleet hub: a machine (vex.agent with hubUrl) reports its
# state to the server (vex.server.hub), signed with its SSH host key; the
# hub trusts it because hosts/<name>/host-key.pub is in the fleet repo,
# records it and turns changes into the activity feed. A machine cannot
# report as another. The agent deploys the system the hub names.
#
#   nix build .#checks.x86_64-linux.fleet-hub -L
{ pkgs, self }:

let
  # Test-only cache key (the hub needs a server, the server a signed cache).
  secretKey = pkgs.writeText "vex-test-cache-key" "vex-test-1:roTZ0EsJbdgBJgQQiz2L4cRnKY3TxczTMZ+ZjyaUiWXqEr9Z0NJdFa1V21LMy07y3axpGgezc653b58eJGaQLQ==";

  vexCore = [
    "${self}/modules/core/contrib.nix"
    "${self}/modules/auto-upgrade/nixos.nix"
    "${self}/modules/ssh/nixos.nix"
    # age: the test checks who can open the secrets the hub writes.
    { environment.systemPackages = [ pkgs.age ]; }
  ];
  vex = self.packages.${pkgs.stdenv.hostPlatform.system}.vex;

  # Stands in for the client's system as the builder would publish it: its
  # switch only says it ran.
  fakeSystem = pkgs.runCommand "nixos-system-client-test" { } ''
    mkdir -p $out/bin
    printf '#!${pkgs.runtimeShell}\necho "$1" > /root/switched\n' > $out/bin/switch-to-configuration
    chmod +x $out/bin/switch-to-configuration
  '';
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
            # Replaced at run time by the client's host key (made at boot).
            sshKeys = [
              "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJOIWKu1w8LhJgtEqsmahB9uELeXF8hliS36gGSENNF2 placeholder"
            ];
            allowedInterfaces = [ "eth1" ];
          };
          hub = {
            enable = true;
            # No builder in the test: the test writes what it would.
            builderStatus = "/var/lib/vex-test/status.json";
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
          pkgs.curl
        ];
        nix.enable = true;
      };

    client = {
      imports = vexCore ++ [ self.nixosModules.agent ];
      vex.agent = {
        enable = true;
        # Never fetched: the agent deploys what the hub names.
        repo = "https://example.invalid/fleet.git";
        waitForBuild = true;
        hubUrl = "http://server:5001";
        # The server's host key is made at boot: the test writes it here.
        hubKeysFile = "/etc/vex/hub-keys";
      };
      system.extraDependencies = [ fakeSystem ];
      services.openssh.enable = true; # generates the host key reports are signed with
      environment.systemPackages = [
        vex
        pkgs.util-linux # script: a terminal for ssh -t
      ];
      nix.enable = true;
    };
  };

  testScript = ''
    import base64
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
        # The agent deploys the client itself (no comin).
        server.wait_until_succeeds(
            "jq -e '.report.deployer == \"vex\" and .report.comin != null' /var/lib/vex/reports/client.json",
            timeout=60,
        )
        client.fail("systemctl is-active comin.service")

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

    with subtest("the dashboard's join: the server looks at a machine with its install key"):
        key = client.succeed(f"{ssh} -i /root/ada vex@server install-key").strip()
        assert key.startswith("ssh-ed25519 ") and key.endswith("vex-install@server"), key
        probe = "curl -s --unix-socket /run/vex/hub.sock -d '{\"target\":\"client\"}' http://hub/v1/machine/probe"
        out = server.succeed(probe)
        assert '"noAccess":true' in out, out
        client.succeed(f"mkdir -p /root/.ssh && echo '{key}' >> /root/.ssh/authorized_keys")
        out = server.succeed(probe)
        assert '"Disks":[{' in out and '"error"' not in out, out

    with subtest("an admin adds someone and revokes them; sshd follows at once"):
        import json
        client.succeed("ssh-keygen -q -t ed25519 -N ''' -C zoe@laptop -f /root/zoe")
        zoe = client.succeed("cat /root/zoe.pub").strip()
        def people(req):
            req["actor"], req["author"] = "ada", "ada <ada@fleet>"
            return server.succeed(f"curl -s --unix-socket /run/vex/hub.sock -d '{json.dumps(req)}' http://hub/v1/people")
        out = people({"op": "add", "name": "zoe", "key": zoe, "hosts": ["client"]})
        assert '"rev"' in out, out
        out = client.succeed(f"{ssh} -i /root/zoe vex@server whoami")
        assert out.startswith("zoe; may change hosts client"), out
        server.succeed(
            "git -c safe.directory='*' -C /srv/fleet.git log -1 --format='%an %s' main | grep -qx 'ada ✨ feat: add zoe to the fleet'",
        )
        out = people({"op": "revoke", "name": "ada"})
        assert "cannot revoke yourself" in out, out
        out = people({"op": "revoke", "name": "zoe"})
        assert '"rev"' in out, out
        client.fail(f"{ssh} -i /root/zoe vex@server whoami")

    with subtest("an edit over ssh is pushed to the fleet repo as its author"):
        out = client.succeed(f"{ssh} -i /root/ada vex@server add client tailscale authKeyFile=/run/k")
        assert "add tailscale to client" in out, out
        server.succeed(
            "git -c safe.directory='*' -C /srv/fleet.git log -1 --format='%an %s' main | grep -qx 'ada ✨ feat: add tailscale to client'",
            "git -c safe.directory='*' -C /srv/fleet.git show main:hosts/client/vex.json | jq -e '.modules.tailscale.authKeyFile == \"/run/k\"'",
        )
        server.wait_until_succeeds("grep -q 'ada: add tailscale to client' /var/lib/vex/events.jsonl")

    with subtest("hold and release a machine; the fleet's commits"):
        head = server.succeed("git -c safe.directory='*' -C /srv/fleet.git rev-parse main").strip()
        out = client.succeed(f"{ssh} -i /root/ada vex@server hold client {head}")
        assert out.startswith("hold ("), out
        pins = server.succeed("git -c safe.directory='*' -C /srv/fleet.git show main:pins.json")
        assert head in pins and '"by": "ada"' in pins, pins
        out = client.succeed(f"{ssh} -i /root/ada vex@server commits")
        assert "📌 chore: hold client at " + head[:7] in out, out
        client.succeed(f"{ssh} -i /root/ada vex@server release client")
        server.fail("git -c safe.directory='*' -C /srv/fleet.git show main:pins.json")
        # sam may change client, not revert the fleet's commits.
        out = client.fail(f"{ssh} -i /root/sam vex@server revert {head}")
        out = client.succeed(f"{ssh} -i /root/sam vex@server revert {head} 2>&1 || true")
        assert "only admins" in out, out

    with subtest("health in reports; actions run on the machine, signed by the hub"):
        server.wait_until_succeeds("jq -e '.report.health.disks | length > 0' /var/lib/vex/reports/client.json", timeout=60)
        server.succeed("jq -e '.report.units | map(.name) | index(\"sshd.service\")' /var/lib/vex/reports/client.json")
        out = client.succeed(f"{ssh} -i /root/ada vex@server health")
        assert "warn when a disk is over 90% full" in out, out
        # Without the hub's key the agent is sent nothing.
        out = client.succeed(f"{ssh} -i /root/ada vex@server action client restart sshd")
        assert "cannot check the hub's key yet" in out, out
        before = client.succeed("systemctl show -p MainPID --value sshd").strip()
        client.succeed(f"mkdir -p /etc/vex && echo '{server_key}' > /etc/vex/hub-keys && systemctl restart vex-report")
        client.wait_until_succeeds(f"{ssh} -i /root/ada vex@server log client | grep -q 'restart sshd.service: restarted sshd.service'", timeout=90)
        after = client.succeed("systemctl show -p MainPID --value sshd").strip()
        assert before != after, (before, after)
        # sam may change client, not the server; nothing outside the list runs.
        out = client.succeed(f"{ssh} -i /root/sam vex@server action server reboot 2>&1 || true")
        assert "may not" in out, out
        out = client.succeed(f"{ssh} -i /root/ada vex@server action client restart 'x;reboot' 2>&1 || true")
        assert "not a service" in out, out

    with subtest("the agent deploys the system the hub names, signed"):
        # What the builder writes once it has built and published the client.
        rev = server.succeed("git -c safe.directory='*' -C /srv/fleet.git rev-parse main").strip()
        status = json.dumps({"deploy": {"client": {"rev": rev, "message": "test system", "out": "${fakeSystem}"}}})
        server.succeed("mkdir -p /var/lib/vex-test", f"echo '{status}' > /var/lib/vex-test/status.json")
        client.wait_until_succeeds("grep -qx switch /root/switched", timeout=120)
        client.succeed("test \"$(readlink -f /nix/var/nix/profiles/system)\" = ${fakeSystem}")
        server.wait_until_succeeds(f"grep -q 'client.*deployed {rev[:7]} (test system)' /var/lib/vex/events.jsonl", timeout=60)
        server.succeed(f"jq -e '.report.history[0].commit == \"{rev}\" and .report.history[0].status == \"done\"' /var/lib/vex/reports/client.json")
        out = client.succeed(f"{ssh} -i /root/ada vex@server log client")
        assert "switch-to-configuration switch" in out or "deployed" in out, out
        # Done once: the next reports deploy nothing again.
        client.succeed("rm /root/switched")
        client.sleep(40)
        client.fail("test -e /root/switched")

    with subtest("fleet updates: settings are a commit; only admins change them"):
        out = client.succeed(f"{ssh} -i /root/ada vex@server updates")
        assert "check for updates every Sunday at 03:00, then wait for an OK" in out, out
        out = client.succeed(f"{ssh} -i /root/ada vex@server updates set every=day at=04:30")
        assert out.startswith("saved ("), out
        subject = server.succeed("git -c safe.directory='*' -C /srv/fleet.git log -1 --format=%s main")
        assert "check for updates every day at 04:30, then wait for an OK" in subject, subject
        out = client.succeed(f"{ssh} -i /root/ada vex@server updates")
        assert "next check:" in out, out
        out = client.succeed(f"{ssh} -i /root/sam vex@server updates set every=never 2>&1 || true")
        assert "only admins" in out, out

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

    with subtest("an admin adds a machine with ssh vex@server machine new"):
        # A fleet with a server to copy settings from, a shared secret, and
        # secrets.nix rules (just the ones this test needs).
        server_json = json.dumps({"host": "server", "system": "x86_64-linux", "stateVersion": "25.05",
            "modules": {"server": {}, "agent": {"repo": "/srv/fleet.git"}}})
        rules = (
            'let admins = [ "' + ada + '" ]; server = "' + server_key + '";'
            ' laptop = ../hosts/laptop/host-key.pub;'
            ' laptopKey = if builtins.pathExists laptop then [ (builtins.readFile laptop) ] else [ ];'
            ' in { "tailscale-key.age".publicKeys = admins ++ [ server ] ++ laptopKey;'
            ' "hosts/laptop.age".publicKeys = admins; }'
        )
        server.succeed(
            "rm -rf /tmp/seed && git -c safe.directory='*' clone -q /srv/fleet.git /tmp/seed && mkdir -p /tmp/seed/secrets",
            f"echo '{server_json}' > /tmp/seed/hosts/server/vex.json",
            f"echo '{rules}' > /tmp/seed/secrets/secrets.nix",
            "echo vex-test-1:6hK/WdDSXRWtVdtSzLtO8t2saRoHs3OuXdvG/HhpGkA= > /tmp/seed/secrets/cache-key.pub",
            f"echo tskey-shared | age -r '{ada}' -r '{server_key}' -o /tmp/seed/secrets/tailscale-key.age",
            "chown -R root:root /srv/fleet.git",
            "cd /tmp/seed && git add -A && git -c user.name=t -c user.email=t@t commit -qm server"
            " && git push -q /srv/fleet.git main",
            "chown -R vex:vex /srv/fleet.git",
        )
        probe = {"UEFI": True, "Arch": "x86_64", "CPUs": 2, "Memory": 4,
            "Disks": [{"Device": "/dev/vda", "Bytes": 21474836480, "Partitions": 0}], "DHCP": True}
        req = json.dumps({"name": "laptop", "disk": "/dev/vda", "probe": probe})
        out = client.fail(f"echo '{req}' | {ssh} -i /root/sam vex@server machine new")
        assert "may not add machines" in out, out
        out = client.succeed(f"echo '{req}' | {ssh} -i /root/ada vex@server machine new")
        resp = json.loads(out)
        assert resp.get("rev") and not resp.get("error"), out
        # The host key comes back encrypted to admins; it opens the shared
        # secret the hub re-encrypted (with the server's host key).
        client.succeed(
            f"echo '{resp['hostKey']}' | base64 -d | age -d -i /root/ada > /root/laptop-key",
            "chmod 600 /root/laptop-key",
            f"test \"$(ssh-keygen -y -f /root/laptop-key | cut -d' ' -f1,2)\" = '{resp['hostKeyPub']}'",
        )
        laptop_key = client.succeed("cat /root/laptop-key")
        server.succeed(
            f"echo '{laptop_key}' > /root/laptop-key && chmod 600 /root/laptop-key",
            "git -c safe.directory='*' -C /srv/fleet.git log -1 --format='%an %s' main | grep -qx 'ada ✨ feat: add machine laptop'",
            "git -c safe.directory='*' -C /srv/fleet.git show main:secrets/tailscale-key.age | age -d -i /root/laptop-key | grep -qx tskey-shared",
            "git -c safe.directory='*' -C /srv/fleet.git show main:hosts/laptop/vex.json"
            " | jq -e '.modules.agent.cache.url == \"http://server:5000\" and .system == \"x86_64-linux\"'",
        )
        hw = json.dumps({"name": "laptop", "content": "{ ... }: { }"})
        client.succeed(f"echo '{hw}' | {ssh} -i /root/ada vex@server machine hardware")
        server.succeed("git -c safe.directory='*' -C /srv/fleet.git show main:hosts/laptop/hardware.nix | grep -q '{ ... }'")

    with subtest("an admin removes a machine with ssh vex@server machine remove"):
        out = client.fail(f"{ssh} -i /root/sam vex@server machine remove laptop 2>&1")
        assert "may not remove machines" in out, out
        out = client.succeed(f"{ssh} -i /root/ada vex@server machine remove laptop")
        assert "removed laptop" in out, out
        server.succeed(
            "git -c safe.directory='*' -C /srv/fleet.git log -1 --format='%an %s' main | grep -qx 'ada 🔥 chore: remove machine laptop'",
            "! git -c safe.directory='*' -C /srv/fleet.git show main:hosts/laptop/vex.json",
            # The shared secret no longer opens with the removed machine's key.
            "! git -c safe.directory='*' -C /srv/fleet.git show main:secrets/tailscale-key.age | age -d -i /root/laptop-key",
        )
        out = client.fail(f"{ssh} -i /root/ada vex@server machine remove server 2>&1")
        assert "fleet server" in out, out

    with subtest("a machine's host key fetches from the server's store over ssh (installs)"):
        # What vex join gives the installer: the store as nix-ssh, the
        # server's host key pinned, the machine's own host key to sign in.
        # Trusted as soon as its host-key.pub is in the hub's clone, as
        # machine new leaves it: sshd asks vex keys, no redeploy.
        server.succeed(
            "mkdir -p /var/lib/vex/repo/hosts/installing",
            f"echo '{client_key}' > /var/lib/vex/repo/hosts/installing/host-key.pub",
            "chown -R vex:vex /var/lib/vex/repo/hosts/installing",
        )
        path = server.succeed("echo only-on-the-server > /tmp/payload && nix-store --add /tmp/payload").strip()
        server_b64 = base64.b64encode(server_key.encode()).decode()
        url = f"ssh-ng://nix-ssh@server?ssh-key=/etc/ssh/ssh_host_ed25519_key&base64-ssh-public-host-key={server_b64}&trusted=true"
        client.fail(f"test -e {path}")
        client.succeed(f"nix --extra-experimental-features nix-command copy --from '{url}' {path}")
        client.succeed(f"grep -q only-on-the-server {path}")
        # Any other key is refused.
        client.succeed("ssh-keygen -q -t ed25519 -N ''' -f /root/stranger")
        stranger = url.replace("/etc/ssh/ssh_host_ed25519_key", "/root/stranger")
        path2 = server.succeed("echo second > /tmp/payload2 && nix-store --add /tmp/payload2").strip()
        client.fail(f"NIX_SSHOPTS='-o BatchMode=yes' timeout 60 nix --extra-experimental-features nix-command copy --from '{stranger}' {path2}")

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
