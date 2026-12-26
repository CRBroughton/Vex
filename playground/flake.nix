{
  description = "Vex playground — for development testing only";

  inputs = {
    nixpkgs.url = "github:nixos/nixpkgs/nixos-unstable";
    vex = {
      url = "path:../";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };

  outputs =
    { vex, self, ... }:
    {
      nixosConfigurations = {
        demo = vex.osLib.mkHost {
          inherit self;
          hostname = "demo";
          users = [ "demo" ];
          externalModules = [ vex.nixosModules.ai ];
          stateVersion = "25.05";
        };

        vm = vex.osLib.mkHost {
          inherit self;
          hostname = "vm";
          users = [ "demo" ];
          externalModules = [ vex.nixosModules.ai ];
          stateVersion = "25.05";
        };

        server = vex.osLib.mkHost {
          inherit self;
          hostname = "server";
          users = [ ];
          externalModules = [
            vex.nixosModules.server
            vex.nixosModules.agent
          ];
          stateVersion = "25.05";
        };

        # Data-driven: everything comes from hosts/data-demo/vex.json.
        data-demo = vex.osLib.mkHost {
          inherit self;
          hostname = "data-demo";
        };

        iso = vex.osLib.mkHost {
          inherit self;
          hostname = "iso";
          users = [ "demo" ];
          externalModules = [ vex.nixosModules.ai ];
          stateVersion = "25.05";
        };
      };

      homeConfigurations = {
        demo = vex.lib.mkUser {
          inherit self;
          user = "demo";
          externalModules = [ vex.homeModules.ai ];
          stateVersion = "25.05";
        };

        "demo-darwin" = vex.lib.mkUser {
          inherit self;
          user = "demo-darwin";
          system = "aarch64-darwin";
          stateVersion = "25.05";
        };

        # Data-driven user (users/ada-mac/vex.json) on macOS.
        "ada-mac" = vex.lib.mkUser {
          inherit self;
          user = "ada-mac";
          system = "aarch64-darwin";
        };
      };
    };
}
