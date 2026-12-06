# Contribution points: shared surfaces other modules add to instead of
# writing the underlying NixOS options themselves. Core owns each surface and
# turns the contributions into real config, so it is always clear which
# module asked for what.
#
#   vex.contrib.unfree.packages        -> nixpkgs.config (when allowAllUnfree is off)
#   vex.contrib.firewall.{tcp,udp}     -> networking.firewall.allowed{TCP,UDP}Ports
#   vex.contrib.firewall.interfaces    -> networking.firewall.interfaces.<name>
#   vex.contrib.nix.substituters       -> nix.settings.substituters
#   vex.contrib.nix.trustedPublicKeys  -> nix.settings.trusted-public-keys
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
    core.nixpkgs.allowAllUnfree = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = ''
        Allow every unfree package. When false, only packages listed in
        `vex.contrib.unfree.packages` are allowed, so each unfree package can
        be traced to the module that asked for it.
      '';
    };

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
    };
  };

  config = {
    nixpkgs.config =
      if config.vex.core.nixpkgs.allowAllUnfree then
        { allowUnfree = true; }
      else
        { allowUnfreePredicate = pkg: builtins.elem (lib.getName pkg) contrib.unfree.packages; };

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
