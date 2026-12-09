{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.vex.server;
  builderCfg = cfg.builder;
  vex = pkgs.callPackage ../../cli/default.nix { };

  buildFleet = pkgs.writeShellApplication {
    name = "vex-build-fleet";
    runtimeInputs = [
      config.nix.package
      pkgs.git
      pkgs.openssh
      pkgs.jq
      pkgs.coreutils
      pkgs.findutils
      pkgs.gawk
      pkgs.gnused
    ];
    text = builtins.readFile ./build-fleet.sh;
    # jq programs are single-quoted on purpose.
    excludeShellChecks = [ "SC2016" ];
  };
in
{
  options.vex.server = {
    enable = lib.mkEnableOption "the Vex fleet server (binary cache and builder for the fleet's machines)";

    cache = {
      sshKeys = lib.mkOption {
        type = lib.types.listOf lib.types.str;
        default = [ ];
        description = ''
          SSH public keys that may fetch from the server's Nix store over SSH
          (`nix-ssh`, read-only), from any address. A machine being installed
          is not on the tailnet yet, so `vex join` has it pull from here with
          its new host key instead of building. Fleets built with mkHost fill
          it with every `hosts/*/host-key.pub`.
        '';
      };

      port = lib.mkOption {
        type = lib.types.port;
        default = 5000;
        description = "Port the binary cache (harmonia) listens on.";
      };

      priority = lib.mkOption {
        type = lib.types.ints.positive;
        default = 30;
        description = ''
          Cache priority advertised to clients; Nix tries lower numbers first.
          cache.nixos.org is 40, so the default makes machines fetch from the
          fleet server before the internet.
        '';
      };

      listenAddress = lib.mkOption {
        type = lib.types.str;
        default = "[::]";
        example = "100.64.0.1";
        description = ''
          Address the binary cache binds to. Reachability is limited by the
          firewall instead (see `allowedInterfaces`), so the default binds to
          every address.
        '';
      };

      signKeyFile = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        example = "/run/agenix/vex-cache-key";
        description = ''
          Absolute path to the cache's secret signing key on the server, e.g.
          an agenix secret path. A string, not a Nix path, so the key is never
          copied into the world-readable Nix store. Generate one with
          `nix key generate-secret --key-name <name>-1`.
        '';
      };

      allowedInterfaces = lib.mkOption {
        type = lib.types.listOf lib.types.str;
        default = [ config.services.tailscale.interfaceName ];
        defaultText = lib.literalExpression "[ config.services.tailscale.interfaceName ]";
        description = ''
          Network interfaces the cache port is opened on. Defaults to the
          tailnet only, so the cache is never reachable from the LAN or the
          internet.
        '';
      };
    };

    builder = {
      enable = lib.mkEnableOption "building every fleet host whenever the fleet repo's branch moves, so machines download instead of building";

      repo = lib.mkOption {
        type = lib.types.str;
        example = "https://github.com/yourname/fleet.git";
        description = "Git URL of the fleet repo. Usually the same as the agents' `vex.agent.repo`.";
      };

      branch = lib.mkOption {
        type = lib.types.str;
        default = "main";
        description = "Branch to build.";
      };

      interval = lib.mkOption {
        type = lib.types.str;
        default = "1min";
        description = "How long to wait after one check finishes before the next (systemd time span).";
      };

      hosts = lib.mkOption {
        type = lib.types.listOf lib.types.str;
        default = [ ];
        example = [
          "desktop"
          "laptop"
        ];
        description = "Hosts to build. Empty builds every `nixosConfigurations` entry whose system is in `systems`.";
      };

      systems = lib.mkOption {
        type = lib.types.listOf lib.types.str;
        default = [ pkgs.stdenv.hostPlatform.system ] ++ config.boot.binfmt.emulatedSystems;
        defaultText = lib.literalExpression "[ pkgs.stdenv.hostPlatform.system ] ++ config.boot.binfmt.emulatedSystems";
        description = "Systems this server builds for: its own, and those it emulates (a Raspberry Pi's aarch64-linux, under QEMU). Hosts of other systems are skipped.";
      };

      keep = lib.mkOption {
        type = lib.types.ints.positive;
        default = 10;
        description = "Builds kept per host (as GC roots), so a rollback target is always in the cache.";
      };

      sshDeployKeyFile = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        example = "/run/agenix/fleet-deploy-key";
        description = "Absolute path to an SSH deploy key for a private fleet repo (e.g. an agenix secret). Kept out of the Nix store.";
      };

      publish = lib.mkOption {
        type = lib.types.bool;
        default = false;
        description = ''
          After building a host, push the commit to the branch `built/<host>`
          in the fleet repo. Agents with `vex.agent.waitForBuild` follow that
          branch, so they only ever see commits whose system is already in
          the cache. Needs push access: an SSH `repo` URL and a deploy key
          with write access in `sshDeployKeyFile`.
        '';
      };
    };

    hub = {
      enable = lib.mkOption {
        type = lib.types.bool;
        default = builderCfg.enable;
        defaultText = lib.literalExpression "config.vex.server.builder.enable";
        description = ''
          Whether to run the fleet hub: machines with `vex.agent.hubUrl`
          report their state to it, and `ssh vex@<server>` shows the whole
          fleet and edits it (see `vex.server.ssh`). It also writes edits to
          the fleet repo, with the builder's deploy key.
        '';
      };

      port = lib.mkOption {
        type = lib.types.port;
        default = 5001;
        description = "Port the hub receives machine reports on.";
      };

      builderStatus = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = if builderCfg.enable then "/var/lib/vex-builder/status.json" else null;
        defaultText = lib.literalExpression ''if config.vex.server.builder.enable then "/var/lib/vex-builder/status.json" else null'';
        description = "The builder's status file: what it is building, and the systems agents that deploy themselves are told to run.";
      };

      allowedInterfaces = lib.mkOption {
        type = lib.types.listOf lib.types.str;
        default = cfg.cache.allowedInterfaces;
        defaultText = lib.literalExpression "config.vex.server.cache.allowedInterfaces";
        description = "Network interfaces the report port is opened on: the tailnet, like the cache.";
      };

      repo = lib.mkOption {
        type = lib.types.str;
        default = builderCfg.repo;
        defaultText = lib.literalExpression "config.vex.server.builder.repo";
        description = "Git URL of the fleet repo. Edits are pushed here, so it needs write access (SSH URL and `sshDeployKeyFile`).";
      };

      branch = lib.mkOption {
        type = lib.types.str;
        default = builderCfg.branch;
        defaultText = lib.literalExpression "config.vex.server.builder.branch";
        description = "Branch edits are committed to.";
      };

      sshDeployKeyFile = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = builderCfg.sshDeployKeyFile;
        defaultText = lib.literalExpression "config.vex.server.builder.sshDeployKeyFile";
        description = "Absolute path to the deploy key the hub fetches and pushes with. Handed to the hub as a systemd credential, so it stays readable by root only.";
      };

      hostKeyFile = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = "/etc/ssh/ssh_host_ed25519_key";
        description = "The server's SSH host key. The hub opens the fleet's shared secrets with it to re-encrypt them for each machine `vex join` adds. Handed over as a systemd credential; null: joining needs an admin to run `just rekey` instead.";
      };

      sshFrom = lib.mkOption {
        type = lib.types.nullOr (lib.types.listOf lib.types.str);
        default = [
          "100.64.0.0/10"
          "fd7a:115c:a1e0::/48"
          "127.0.0.0/8"
          "::1"
        ];
        example = [ "192.168.1.0/24" ];
        description = "Addresses (CIDR) `ssh vex` is accepted from: by default the tailnet and the server itself, so the dashboard and fleet commands are not reachable from the internet even with a fleet.json key. `null` accepts any address. Other users' SSH is not affected.";
      };
    };
  };

  config = lib.mkIf cfg.enable (
    lib.mkMerge [
      {
        assertions = [
          {
            assertion = cfg.cache.signKeyFile != null;
            message = "vex.server.enable is set but vex.server.cache.signKeyFile is null; machines only trust a signed cache.";
          }
          {
            assertion = cfg.cache.signKeyFile == null || lib.hasPrefix "/" cfg.cache.signKeyFile;
            message = "vex.server.cache.signKeyFile must be an absolute path on the server.";
          }
        ];

        warnings =
          lib.optional
            (
              !(config.vex.tailscale.enable or false)
              && builtins.elem config.services.tailscale.interfaceName cfg.cache.allowedInterfaces
            )
            "vex.server opens the cache on the Tailscale interface only, but vex.tailscale is off, so no machine can reach it. Enable vex.tailscale or set vex.server.cache.allowedInterfaces.";

        services.harmonia.cache = {
          enable = true;
          signKeyPaths = lib.optional (cfg.cache.signKeyFile != null) cfg.cache.signKeyFile;
          settings = {
            bind = "${cfg.cache.listenAddress}:${toString cfg.cache.port}";
            inherit (cfg.cache) priority;
          };
        };

        # The store over SSH, for machines being installed (vex join). With
        # the hub, sshd also asks `vex keys` for nix-ssh's keys: every
        # hosts/*/host-key.pub in the hub's clone, so a new machine may fetch
        # as soon as the hub commits it, before the server redeploys.
        nix.sshServe = lib.mkIf (cfg.cache.sshKeys != [ ] || cfg.hub.enable) {
          enable = true;
          protocol = "ssh-ng";
          keys = cfg.cache.sshKeys;
        };

        vex.contrib.firewall.interfaces = lib.genAttrs cfg.cache.allowedInterfaces (_: {
          tcp = [ cfg.cache.port ];
        });
      }

      (lib.mkIf builderCfg.enable {
        assertions = [
          {
            assertion = builderCfg.sshDeployKeyFile == null || lib.hasPrefix "/" builderCfg.sshDeployKeyFile;
            message = "vex.server.builder.sshDeployKeyFile must be an absolute path on the server.";
          }
          {
            assertion = !builderCfg.publish || builderCfg.sshDeployKeyFile != null;
            message = "vex.server.builder.publish pushes built/<host> branches, so it needs vex.server.builder.sshDeployKeyFile: a deploy key with write access (and an SSH repo URL).";
          }
        ];

        environment.systemPackages = [ buildFleet ];

        systemd.services.vex-build-fleet = {
          description = "Build every fleet host at the fleet repo's latest commit";
          # The timer starts it. Restarting it during a switch would run a
          # whole fleet build inside the deploy, and its failure would fail
          # the deploy (seen live: a publish error marked the server's own
          # deployment failed).
          restartIfChanged = false;
          after = [ "network-online.target" ];
          wants = [ "network-online.target" ];
          environment = {
            VEX_REPO = builderCfg.repo;
            VEX_BRANCH = builderCfg.branch;
            VEX_STATE_DIR = "/var/lib/vex-builder";
            VEX_KEEP = toString builderCfg.keep;
            VEX_SYSTEMS = lib.concatStringsSep " " builderCfg.systems;
            VEX_HOSTS = lib.concatStringsSep " " builderCfg.hosts;
            VEX_SSH_KEY = lib.optionalString (builderCfg.sshDeployKeyFile != null) builderCfg.sshDeployKeyFile;
            VEX_PUBLISH = lib.optionalString builderCfg.publish "1";
            # The hub's retry (dashboard, ssh vex@server retry) asks for a build here.
            VEX_RETRY_FILE = lib.optionalString cfg.hub.enable "/var/lib/vex/retry-build";
            # A fleet update waiting for an OK asks for a preview build here.
            VEX_PREVIEW_FILE = lib.optionalString cfg.hub.enable "/var/lib/vex/preview-build";
            HOME = "/var/lib/vex-builder";
          };
          serviceConfig = {
            Type = "oneshot";
            ExecStart = lib.getExe buildFleet;
            StateDirectory = "vex-builder";
          };
        };

        systemd.timers.vex-build-fleet = {
          wantedBy = [ "timers.target" ];
          timerConfig = {
            OnBootSec = "1min";
            OnUnitInactiveSec = builderCfg.interval;
          };
        };
      })

      (lib.mkIf cfg.hub.enable {
        assertions = [
          {
            assertion = cfg.hub.sshDeployKeyFile == null || lib.hasPrefix "/" cfg.hub.sshDeployKeyFile;
            message = "vex.server.hub.sshDeployKeyFile must be an absolute path on the server.";
          }
        ];

        users.users.vex = {
          isSystemUser = true;
          group = "vex";
          home = "/var/lib/vex";
          description = "Vex fleet hub";
          # A real shell: sshd runs the forced `vex serve` through it.
          shell = pkgs.bashInteractive;
        };
        users.groups.vex = { };

        # `ssh vex@<server>`: sshd asks `vex keys` for the vex user's keys,
        # which reads fleet.json from the hub's clone, so access changes with
        # a push. Each key is forced to `vex serve --as <person>`.
        # sshd itself: the ssh module, on every machine.
        services.openssh = {
          authorizedKeysCommand = "/etc/ssh/vex-keys %u";
          authorizedKeysCommandUser = "vex";
          # From outside sshFrom, vex has no keys: a command that prints none
          # (sshd wants a command path even to turn it off).
          extraConfig = lib.mkIf (cfg.hub.sshFrom != null) ''
            Match User vex Address *,${lib.concatMapStringsSep "," (a: "!" + a) cfg.hub.sshFrom}
              AuthorizedKeysCommand /etc/ssh/vex-nokeys
              AuthorizedKeysFile none
          '';
        };
        # sshd refuses a command under /nix/store (group-writable), so a
        # root-owned copy in /etc runs it (a real file: mode makes it a copy).
        environment.etc."ssh/vex-keys" = {
          mode = "0555";
          text = ''
            #!${pkgs.runtimeShell}
            exec ${lib.getExe vex} keys --vex=${lib.getExe vex} "$@"
          '';
        };
        environment.etc."ssh/vex-nokeys" = lib.mkIf (cfg.hub.sshFrom != null) {
          mode = "0555";
          text = "#!${pkgs.runtimeShell}\n";
        };

        systemd.services.vex-hub = {
          description = "Vex fleet hub: machine reports, activity feed and edits to the fleet repo";
          wantedBy = [ "multi-user.target" ];
          after = [ "network-online.target" ];
          wants = [ "network-online.target" ];
          path = [
            pkgs.git
            pkgs.openssh
            config.nix.package # evaluates secrets/secrets.nix for new machines
            pkgs.nixos-anywhere # machines added from the dashboard install from here
            # A Raspberry Pi's SD card image: its host key goes in, then it is compressed.
            pkgs.util-linux
            pkgs.e2fsprogs
            pkgs.zstd
          ];
          environment = {
            HOME = "/var/lib/vex";
            GIT_COMMITTER_NAME = "vex";
            GIT_COMMITTER_EMAIL = "vex@${config.networking.hostName}";
          };
          serviceConfig = {
            ExecStart = lib.concatStringsSep " " (
              [
                (lib.getExe vex)
                "hub"
                "--state=/var/lib/vex"
                "--repo=${cfg.hub.repo}"
                "--branch=${cfg.hub.branch}"
                "--listen=[::]:${toString cfg.hub.port}"
                "--socket=/run/vex/hub.sock"
              ]
              ++ lib.optional (cfg.hub.builderStatus != null) "--builder-status=${cfg.hub.builderStatus}"
              ++ lib.optional (cfg.hub.sshDeployKeyFile != null) "--ssh-key=%d/deploy-key"
              ++ lib.optional (cfg.hub.hostKeyFile != null) "--host-key=%d/host-key"
            );
            LoadCredential =
              lib.optional (cfg.hub.sshDeployKeyFile != null) "deploy-key:${cfg.hub.sshDeployKeyFile}"
              ++ lib.optional (cfg.hub.hostKeyFile != null) "host-key:${cfg.hub.hostKeyFile}";
            User = "vex";
            Group = "vex";
            StateDirectory = "vex";
            RuntimeDirectory = "vex";
            RuntimeDirectoryMode = "0750";
            Restart = "always";
            RestartSec = 5;
            # A machine being installed from the dashboard (vex join, run by
            # the hub) keeps installing when the hub restarts, e.g. on deploy.
            KillMode = "process";
          };
        };

        vex.contrib.firewall.interfaces = lib.genAttrs cfg.hub.allowedInterfaces (_: {
          tcp = [ cfg.hub.port ];
        });
      })
    ]
  );
}
