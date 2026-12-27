{
  description = "Vex — an opinionated, declarative developer environment";

  inputs = {
    nixpkgs.url = "github:nixos/nixpkgs/nixos-unstable";
    home-manager = {
      url = "github:nix-community/home-manager";
      inputs.nixpkgs.follows = "nixpkgs";
    };
    import-tree.url = "github:vic/import-tree";
    disko = {
      url = "github:nix-community/disko";
      inputs.nixpkgs.follows = "nixpkgs";
    };
    agenix = {
      url = "github:ryantm/agenix";
      inputs.nixpkgs.follows = "nixpkgs";
    };
    noctalia = {
      url = "github:noctalia-dev/noctalia";
      inputs.nixpkgs.follows = "nixpkgs";
    };
    nvf = {
      url = "github:notashelf/nvf";
      inputs.nixpkgs.follows = "nixpkgs";
    };
    nix-vscode-extensions = {
      url = "github:nix-community/nix-vscode-extensions";
      inputs.nixpkgs.follows = "nixpkgs";
    };

    wrappers = {
      url = "github:Lassulus/wrappers";
      inputs.nixpkgs.follows = "nixpkgs";
    };
    nixarr = {
      url = "github:rasmus-kirk/nixarr";
      inputs.nixpkgs.follows = "nixpkgs";
    };
    flake-utils.url = "github:numtide/flake-utils";
    comin = {
      url = "github:nlewo/comin";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };

  outputs =
    {
      self,
      import-tree,
      flake-utils,
      ...
    }@inputs:
    let
      optionalImportTree = path: if builtins.pathExists path then [ (import-tree path) ] else [ ];

      lib = import ./lib/home { inherit inputs import-tree optionalImportTree; };
      osLib = import ./lib/os { inherit inputs import-tree optionalImportTree; };
    in
    flake-utils.lib.eachDefaultSystem (
      system:
      let
        pkgs = inputs.nixpkgs.legacyPackages.${system};
        vex = pkgs.callPackage ./cli { };
      in
      {
        packages = {
          default = vex;
          inherit vex;
          shell = (pkgs.callPackage ./shell { wrappersLib = inputs.wrappers.lib; }).vexFish;
        }
        // pkgs.lib.optionalAttrs pkgs.stdenv.hostPlatform.isLinux {
          release = pkgs.callPackage ./cli/release.nix {
            inherit vex;
            rev = self.rev or "";
          };
        };

        # Linux only; all but gog are VM tests and need KVM.
        checks = pkgs.lib.optionalAttrs pkgs.stdenv.hostPlatform.isLinux {
          calendar = import ./tests/calendar.nix { inherit pkgs self; };
          gog = import ./tests/gog.nix { inherit pkgs self; };
          fleet-cache = import ./tests/fleet-cache.nix { inherit pkgs self; };
          fleet-hub = import ./tests/fleet-hub.nix { inherit pkgs self; };
        };
      }
    )
    // {
      inherit osLib;

      # lib.machine ./vex.json: vex modules on any NixOS machine, no fleet
      # needed (lib/standalone.nix).
      lib = lib // {
        machine = import ./lib/standalone.nix {
          inherit (inputs.nixpkgs) lib;
          vexFlake = self;
        };
      };

      # Opt-in NixOS modules. Kept out of mkHost's auto-imports so hosts that
      # don't use them never fetch or evaluate their upstream inputs.
      nixosModules = {
        # Ollama on the system, plus Pi for every home-manager user on the host.
        ai = {
          imports = [ ./modules/ai/nixos.nix ];
          home-manager.sharedModules = [ ./modules/ai/home ];
        };

        media = {
          imports = [
            inputs.nixarr.nixosModules.default
            ./modules/media/nixos.nix
          ];
        };

        # Fleet server: signed binary cache for the fleet's machines.
        server = {
          imports = [ ./modules/server/nixos.nix ];
        };

        # A Raspberry Pi 4: SD card boot and the card image vex makes.
        raspberry-pi = {
          imports = [ ./modules/raspberry-pi/nixos.nix ];
        };

        # Fleet agent: pull-based deploys from the fleet repo (comin), trusting
        # the fleet server's cache.
        agent = {
          imports = [
            inputs.comin.nixosModules.comin
            ./modules/agent/nixos.nix
          ];
        };
      };

      # Opt-in home-manager modules for standalone Vex (mkUser).
      homeModules = {
        ai = ./modules/ai/home;
      };

      templates = {
        typescript = {
          path = ./templates/typescript;
          description = "A devenv-based TypeScript project (pnpm workspace, catalog-pinned)";
        };
        go = {
          path = ./templates/go;
          description = "A devenv-based Go project";
        };
        odin = {
          path = ./templates/odin;
          description = "A devenv-based Odin project (raylib bunnymark demo)";
        };
        fleet = {
          path = ./templates/fleet;
          description = "A Vex fleet: every machine in one repo, built and cached by a fleet server, deployed on push";
        };
      };

      templates.default = self.templates.typescript;
    };
}
