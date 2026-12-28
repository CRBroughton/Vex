# Each Vex module, switched on, sets what it says it sets. Evaluation only:
#   nix eval --impure --json --file tests/modules.nix   (just test-modules)
# prints the names of failed checks; [] is a pass.
let
  root = ./..;
  vex = builtins.getFlake "git+file://${toString root}";

  hostWith =
    settings:
    vex.osLib.mkHost {
      self = root + "/playground";
      hostname = "server";
      users = [ "demo" ];
      externalModules = [
        vex.nixosModules.server
        vex.nixosModules.agent
        { home-manager.sharedModules = [ vex.homeModules.ai ]; } # the playground user has it
        settings
      ];
    };
  host = hostWith settings;

  # A plain NixOS machine, not made by mkHost, and a vex.json for it.
  plain =
    extra:
    vex.inputs.nixpkgs.lib.nixosSystem {
      system = "x86_64-linux";
      modules = [
        {
          boot.loader.grub.device = "nodev";
          fileSystems."/" = {
            device = "/dev/sda1";
            fsType = "ext4";
          };
          system.stateVersion = "25.05";
        }
      ]
      ++ extra;
    };
  machine =
    modules: vex.lib.machine (builtins.toFile "vex.json" (builtins.toJSON { inherit modules; }));
  drv = s: s.config.system.build.toplevel.drvPath;
  refused = modules: !(builtins.tryEval (drv (plain [ (machine modules) ]))).success;
  gnome =
    (hostWith {
      vex.desktop = {
        enable = true;
        environment = "gnome";
      };
    }).config;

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
      desktop = {
        enable = true;
        environment = "plasma";
      };
      laptop = {
        enable = true;
        power = "tlp";
        lid = "lock";
      };
      printing = {
        enable = true;
        drivers = [ "brlaser" ];
      };
      containers = {
        enable = true;
        engine = "docker";
        users = [ "demo" ];
      };
      gaming.enable = true;
      virtualisation = {
        enable = true;
        users = [ "demo" ];
      };
      syncthing = {
        enable = true;
        user = "demo";
      };
      calendar = {
        enable = true;
        usersFile = "/run/agenix/calendar-users";
      };
    };
    home-manager.sharedModules = [
      {
        vex.browser = {
          enable = true;
          browser = "chromium";
        };
      }
    ];
  };

  c = host.config;
  checks = {
    # batch 1
    ssh-keys-only =
      c.services.openssh.enable
      && !c.services.openssh.settings.PasswordAuthentication
      && c.services.openssh.settings.PermitRootLogin == "prohibit-password";
    firewall-on =
      c.networking.firewall.enable
      && !(builtins.elem "tailscale0" c.networking.firewall.trustedInterfaces);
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
    backups-rclone =
      let
        b =
          (hostWith {
            vex.backups = {
              enable = true;
              repository = "rclone:gdrive:vex/server";
              passwordFile = "/run/agenix/restic-password";
              rcloneConfigFile = "/run/agenix/rclone-config";
            };
          }).config.systemd.services.restic-backups-vex.environment;
      in
      b.RCLONE_CONFIG == "/run/agenix/rclone-config";

    # batch 2
    desktop-plasma =
      c.services.desktopManager.plasma6.enable
      && c.services.displayManager.sddm.enable
      && !c.programs.niri.enable
      && !c.services.greetd.enable;
    desktop-plasma-home-has-no-niri = !c.home-manager.users.demo.vex.desktop.niri.enable;
    desktop-gnome =
      gnome.services.desktopManager.gnome.enable
      && gnome.services.displayManager.gdm.enable
      && !gnome.programs.niri.enable;
    laptop-tlp =
      c.services.tlp.enable
      && !c.services.power-profiles-daemon.enable
      && c.services.logind.settings.Login.HandleLidSwitch == "lock"
      && c.hardware.bluetooth.enable
      && !c.hardware.bluetooth.powerOnBoot;
    printing =
      c.services.printing.enable
      && c.services.avahi.nssmdns4
      && builtins.any (d: (d.pname or "") == "brlaser") c.services.printing.drivers;
    containers-docker =
      c.virtualisation.docker.enable
      && !c.virtualisation.podman.enable
      && builtins.elem "demo" c.users.groups.docker.members;
    browser-chromium =
      let
        hm = c.home-manager.users.demo;
      in
      hm.programs.chromium.enable
      && !hm.programs.firefox.enable
      && hm.xdg.mimeApps.defaultApplications."x-scheme-handler/https" == [ "chromium-browser.desktop" ];

    # batch 3
    gaming =
      c.programs.steam.enable
      && c.programs.gamemode.enable
      && c.programs.gamescope.enable
      && builtins.elem "steam" c.vex.contrib.unfree.packages;
    starsector =
      let
        game =
          memory:
          (hostWith {
            vex.starsector = {
              enable = true;
            }
            // memory;
          }).config;
        found =
          s:
          builtins.head (builtins.filter (p: (p.pname or "") == "starsector") s.environment.systemPackages);
        patched = s: vex.inputs.nixpkgs.lib.hasInfix "-Xmx6g" (found s).postPatch;
      in
      builtins.compareVersions (found (game { })).version "0.98.5a" >= 0
      && !(patched (game { }))
      && patched (game {
        memory = 6;
      })
      && builtins.elem "starsector" (game { }).vex.contrib.unfree.packages;
    unciv =
      let
        s = (plain [ (machine { unciv = { }; }) ]).config;
      in
      builtins.any (
        p: vex.inputs.nixpkgs.lib.hasPrefix "unciv" (p.name or "")
      ) s.environment.systemPackages;
    games =
      let
        s = (plain [ (machine { games.openttd = true; }) ]).config;
        has = name: builtins.any (p: (p.pname or "") == name) s.environment.systemPackages;
      in
      has "openttd" && !(has "mindustry");
    virtualisation =
      c.virtualisation.libvirtd.enable
      && c.programs.virt-manager.enable
      && builtins.elem "demo" c.users.groups.libvirtd.members;
    syncthing =
      c.services.syncthing.enable
      && c.services.syncthing.user == "demo"
      && c.services.syncthing.dataDir == "/home/demo"
      && builtins.elem 22000 c.networking.firewall.interfaces.tailscale0.allowedTCPPorts
      && !(builtins.elem 22000 c.networking.firewall.allowedTCPPorts);
    calendar =
      c.services.radicale.enable
      && c.services.radicale.settings.auth.htpasswd_filename == "/run/agenix/calendar-users"
      && builtins.elem 5232 c.networking.firewall.interfaces.tailscale0.allowedTCPPorts
      && !(builtins.elem 5232 c.networking.firewall.allowedTCPPorts);

    # vex.lib.machine: vex modules on a machine outside a fleet.
    standalone-empty-changes-nothing = drv (plain [ ]) == drv (plain [ (machine { }) ]);
    standalone-calendar =
      let
        s = (plain [ (machine { calendar.usersFile = "/etc/radicale/users"; }) ]).config;
      in
      s.services.radicale.enable
      && builtins.any (p: (p.pname or "") == "vex") s.environment.systemPackages
      && builtins.elem 5232 s.networking.firewall.interfaces.tailscale0.allowedTCPPorts
      && !s.services.openssh.enable
      && !(s.nixpkgs.config ? allowUnfree);
    standalone-gog-openmw =
      let
        has = s: name: builtins.any (p: (p.pname or p.name or "") == name) s.environment.systemPackages;
        both =
          (plain [
            (machine {
              gog = { };
              openmw = { };
            })
          ]).config;
        alone = (plain [ (machine { openmw = { }; }) ]).config;
      in
      has both "vex-gog" && has both "openmw" && has alone "openmw" && !(has alone "vex-gog");
    standalone-gog-proton =
      let
        s = (plain [ (machine { gog.proton = true; }) ]).config;
      in
      s.hardware.graphics.enable32Bit
      && !(s.nixpkgs.config ? allowUnfree)
      && builtins.isString s.system.build.toplevel.drvPath;
    laptop-bluetooth-on-boot =
      (plain [ (machine { laptop.bluetoothOnBoot = true; }) ]).config.hardware.bluetooth.powerOnBoot;

    # What vex apply shows (cli/cmd/vex/inspect.nix): a setting the change
    # moves, and the machine's own setting of an option laptop owns.
    standalone-inspect =
      let
        sys = plain [
          (machine { laptop.bluetoothOnBoot = true; })
          { services.tlp.enable = true; }
        ];
        r = import ../cli/cmd/vex/inspect.nix {
          inherit sys;
          applied = {
            laptop = { };
          };
          owns = [
            {
              module = "laptop";
              path = "hardware.bluetooth";
            }
            {
              module = "laptop";
              path = "services.tlp";
            }
          ];
        };
      in
      builtins.elem {
        module = "laptop";
        key = "hardware.bluetooth.powerOnBoot";
        before = "false";
        after = "true";
      } r.changes
      && builtins.any (
        o: o.option == "services.tlp.enable" && o.value == "true" && o.vex == "false"
      ) r.overlaps;

    standalone-refuses-fleet-modules =
      refused { agent = { }; } && refused { desktop = { }; } && refused { nope = { }; };
  };
in
builtins.attrNames (
  builtins.removeAttrs checks (builtins.filter (n: checks.${n}) (builtins.attrNames checks))
)
