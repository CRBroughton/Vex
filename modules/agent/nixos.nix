{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.vex.agent;
  vex = pkgs.callPackage ../../cli/default.nix { };
  cacheSet = cfg.cache.url != null;
in
{
  options.vex.agent = {
    enable = lib.mkEnableOption "the Vex fleet agent (pull-based deploys from the fleet repo, via comin)";

    repo = lib.mkOption {
      type = lib.types.str;
      example = "https://github.com/yourname/fleet.git";
      description = "Git URL of the fleet repo. The agent deploys `nixosConfigurations.<networking.hostName>` from it.";
    };

    branch = lib.mkOption {
      type = lib.types.str;
      default = "main";
      description = "Branch to follow. Point a host that needs approval at its own branch (e.g. `parents`) and merge into it to deploy.";
    };

    waitForBuild = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = ''
        Follow `built/<host name>` instead of `branch`. The fleet server's
        builder (`vex.server.builder.publish`) moves that branch only after it
        has built this host, so the machine never sees a commit whose system
        isn't in the cache yet, and never builds it itself.
      '';
    };

    operation = lib.mkOption {
      type = lib.types.enum [
        "switch"
        "boot"
      ];
      default = "switch";
      description = "`switch` applies a new system straight away; `boot` applies it on the next reboot, so nothing changes under someone mid-use.";
    };

    pollInterval = lib.mkOption {
      type = lib.types.ints.positive;
      default = 60;
      description = "Seconds between checks of the fleet repo.";
    };

    auth = {
      sshDeployKeyFile = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        example = "/run/agenix/fleet-deploy-key";
        description = "Absolute path to an SSH deploy key for a private fleet repo (e.g. an agenix secret). Kept out of the Nix store.";
      };

      accessTokenFile = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        example = "/run/agenix/fleet-token";
        description = "Absolute path to a file holding an access token for a private fleet repo (e.g. an agenix secret). Kept out of the Nix store.";
      };
    };

    allowedSignersFile = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "/etc/vex/allowed_signers";
      description = "OpenSSH allowed-signers file. When set, only commits signed by a listed key are deployed.";
    };

    hubUrl = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "http://server:5001";
      description = ''
        URL of the fleet hub (`vex.server.hub`). When set, the machine reports
        its state there (what it follows, is building or deploying, failures,
        failed units), signed with its SSH host key, so `ssh vex@server`
        shows the whole fleet. The hub only trusts machines whose
        `hosts/<name>/host-key.pub` is in the fleet repo.
      '';
    };

    hubKeys = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      example = [ "ssh-ed25519 AAAA… root@server" ];
      description = ''
        Public keys of the fleet hub (its SSH host key). Actions the hub
        signs with one (reboot, restart a service, clean up the Nix store,
        deploy now) are run on this machine. Empty: none are. A fleet
        (`mkFleet`) sets it from the hub server's `hosts/<name>/host-key.pub`.
      '';
    };

    hubKeysFile = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "/etc/vex/hub-keys";
      description = "A file of the hub's public keys, one per line, read when the agent starts: instead of `hubKeys`.";
    };

    cache = {
      url = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        example = "http://server:5000";
        description = "URL of the fleet server's binary cache (vex.server), so this machine downloads prebuilt paths instead of building them.";
      };

      publicKey = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        example = "vex-cache-1:AAAA…";
        description = "Public key of the fleet server's cache. Required with `cache.url`; nothing unsigned by it is trusted.";
      };
    };
  };

  config = lib.mkIf cfg.enable {
    assertions = [
      {
        assertion = !config.vex.autoUpgrade.enable;
        message = "vex.agent and vex.autoUpgrade both switch the system; enable only one (vex.agent replaces vex.autoUpgrade).";
      }
      {
        assertion = !(cfg.waitForBuild && cfg.branch != "main");
        message = "vex.agent.waitForBuild follows built/<host>, which the fleet server moves along its builder branch; vex.agent.branch is not used then. Leave it at \"main\" or turn waitForBuild off.";
      }
      {
        assertion = (cfg.cache.url == null) == (cfg.cache.publicKey == null);
        message = "vex.agent.cache.url and vex.agent.cache.publicKey must be set together.";
      }
    ];

    services.comin = {
      enable = true;
      remotes = [
        {
          name = "origin";
          url = cfg.repo;
          branches.main = {
            name = if cfg.waitForBuild then "built/${config.networking.hostName}" else cfg.branch;
            inherit (cfg) operation;
          };
          poller.period = cfg.pollInterval;
          auth = {
            ssh_deploy_key_path = lib.mkIf (cfg.auth.sshDeployKeyFile != null) cfg.auth.sshDeployKeyFile;
            access_token_path = lib.mkIf (cfg.auth.accessTokenFile != null) cfg.auth.accessTokenFile;
          };
        }
      ];
      sshAllowedSignersPath = cfg.allowedSignersFile;
      # comin's Prometheus exporter listens on every address by default.
      # Nothing in Vex scrapes it; keep it on the machine itself.
      exporter.listen_address = lib.mkDefault "127.0.0.1";
    };

    systemd.services.vex-report = lib.mkIf (cfg.hubUrl != null) {
      description = "Report this machine's state to the Vex fleet hub";
      wantedBy = [ "multi-user.target" ];
      after = [
        "network-online.target"
        "comin.service"
      ];
      wants = [ "network-online.target" ];
      path = [
        config.services.comin.package
        config.systemd.package
        config.nix.package # actions: clean up the Nix store
      ];
      serviceConfig = {
        ExecStart = lib.concatStringsSep " " (
          [
            (lib.getExe vex)
            "report"
            "--hub=${toString cfg.hubUrl}"
            "--host=${config.networking.hostName}"
            "--state=/var/lib/vex-agent/last-action"
          ]
          ++ lib.optional (cfg.hubKeysFile != null) "--hub-keys=${cfg.hubKeysFile}"
          ++ lib.optional (
            cfg.hubKeysFile == null && cfg.hubKeys != [ ]
          ) "--hub-keys=${pkgs.writeText "vex-hub-keys" (lib.concatLines cfg.hubKeys)}"
        );
        StateDirectory = "vex-agent";
        Restart = "always";
        RestartSec = 10;
      };
    };

    vex.contrib.nix = lib.mkIf cacheSet {
      substituters = [ cfg.cache.url ];
      trustedPublicKeys = [ cfg.cache.publicKey ];
    };
  };
}
