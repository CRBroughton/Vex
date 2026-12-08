# Each Vex module, switched on, sets what it says it sets. Evaluation only:
#   nix eval --impure --json --file tests/modules.nix   (just test-modules)
# prints the names of failed checks; [] is a pass.
let
  root = ./..;
  vex = builtins.getFlake "git+file://${toString root}";

  host = vex.osLib.mkHost {
    self = root + "/playground";
    hostname = "server";
    users = [ "demo" ];
    externalModules = [
      vex.nixosModules.server
      vex.nixosModules.agent
      settings
    ];
  };

  settings = {
    vex = {
      firewall = {
        tcp = [ 8080 ];
        tailnet.tcp = [ 9100 ];
      };
      backups = {
        enable = true;
        repository = "sftp:backup@nas:/srv/restic/server";
        passwordFile = "/run/agenix/restic-password";
      };
    };
  };

  c = host.config;
  checks = {
    # batch 1
    ssh-keys-only =
      c.services.openssh.enable && !c.services.openssh.settings.PasswordAuthentication
      && c.services.openssh.settings.PermitRootLogin == "prohibit-password";
    firewall-on =
      c.networking.firewall.enable && !(builtins.elem "tailscale0" c.networking.firewall.trustedInterfaces);
    firewall-ports = builtins.elem 8080 c.networking.firewall.allowedTCPPorts;
    firewall-tailnet-ports =
      builtins.elem 9100 c.networking.firewall.interfaces.tailscale0.allowedTCPPorts
      && !(builtins.elem 9100 c.networking.firewall.allowedTCPPorts);
    backups-restic =
      let
        b = c.services.restic.backups.vex;
      in
      b.repository == "sftp:backup@nas:/srv/restic/server"
      && b.passwordFile == "/run/agenix/restic-password"
      && b.timerConfig.OnCalendar == "daily"
      && builtins.elem "--keep-daily 7" b.pruneOpts;
  };
in
builtins.attrNames (builtins.removeAttrs checks (builtins.filter (n: checks.${n}) (builtins.attrNames checks)))
