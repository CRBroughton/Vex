# Contribution points: shared surfaces other modules add to instead of
# writing the underlying NixOS options themselves. Core owns each surface and
# turns the contributions into real config, so it is always clear which
# module asked for what.
#
#   vex.contrib.unfree.packages        -> nixpkgs.config (unfree.nix, when allowAllUnfree is off)
#   vex.contrib.firewall.{tcp,udp}     -> networking.firewall.allowed{TCP,UDP}Ports
#   vex.contrib.firewall.interfaces    -> networking.firewall.interfaces.<name>
#   vex.contrib.nix.substituters       -> nix.settings.substituters
#   vex.contrib.nix.trustedPublicKeys  -> nix.settings.trusted-public-keys
#   vex.contrib.gog.games              -> what vex-gog can install (modules/gog reads it)
#
# Package lists (environment.systemPackages, home.packages) are not a
# contribution point: any module may add to them.
{ config, lib, ... }:

let
  contrib = config.vex.contrib;

  ports = lib.mkOption {
    type = lib.types.listOf lib.types.port;
    default = [ ];
  };

  portsOptions = {
    tcp = ports // {
      description = "TCP ports to open.";
    };
    udp = ports // {
      description = "UDP ports to open.";
    };
  };
in
{
  options.vex = {
    contrib = {
      unfree.packages = lib.mkOption {
        type = lib.types.listOf lib.types.str;
        default = [ ];
        example = [
          "steam"
          "steam-unwrapped"
        ];
        description = "Unfree package names (as `lib.getName` gives them) a module needs allowed.";
      };

      firewall = portsOptions // {
        interfaces = lib.mkOption {
          type = lib.types.attrsOf (lib.types.submodule { options = portsOptions; });
          default = { };
          example = {
            tailscale0.tcp = [ 5000 ];
          };
          description = "Ports to open on specific network interfaces only.";
        };
      };

      nix = {
        substituters = lib.mkOption {
          type = lib.types.listOf lib.types.str;
          default = [ ];
          description = "Extra binary caches to download from.";
        };

        trustedPublicKeys = lib.mkOption {
          type = lib.types.listOf lib.types.str;
          default = [ ];
          description = "Public keys of extra binary caches to trust.";
        };
      };

      gog.games = lib.mkOption {
        default = { };
        description = "GOG games Vex can set up, by the short name `vex-gog` gives them. Does nothing unless vex.gog is on.";
        type = lib.types.attrsOf (
          lib.types.submodule {
            options = {
              enable = lib.mkOption {
                type = lib.types.bool;
                default = true;
                description = "Whether the module that plays it is on; if not, vex-gog only unpacks the game and says which module it needs.";
              };
              module = lib.mkOption {
                type = lib.types.str;
                description = "The Vex module that plays it.";
              };
              id = lib.mkOption {
                type = lib.types.str;
                description = "The game's name on GOG: a regular expression, both extended (Bash) and Perl.";
              };
              play = lib.mkOption {
                type = lib.types.str;
                description = "The program that starts it.";
              };
              setup = lib.mkOption {
                type = lib.types.lines;
                default = "";
                description = "Bash run as the user once the game is unpacked, with its directory as $1. May run again.";
              };
            };
          }
        );
      };
    };
  };

  config = {
    networking.firewall = {
      allowedTCPPorts = contrib.firewall.tcp;
      allowedUDPPorts = contrib.firewall.udp;
      interfaces = lib.mapAttrs (_: p: {
        allowedTCPPorts = p.tcp;
        allowedUDPPorts = p.udp;
      }) contrib.firewall.interfaces;
    };

    nix.settings = lib.mkIf (contrib.nix.substituters != [ ] || contrib.nix.trustedPublicKeys != [ ]) {
      inherit (contrib.nix) substituters;
      trusted-public-keys = contrib.nix.trustedPublicKeys;
    };
  };
}
