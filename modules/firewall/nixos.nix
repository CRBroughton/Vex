{ config, lib, ... }:

let
  cfg = config.vex.firewall;
  ports = lib.mkOption {
    type = lib.types.listOf lib.types.port;
    default = [ ];
  };
in
{
  options.vex.firewall = {
    enable = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Whether to run the firewall: nothing comes in unless a module or these options open it.";
    };

    tcp = ports // {
      description = "TCP ports to open on every network (on top of what modules open).";
    };
    udp = ports // {
      description = "UDP ports to open on every network.";
    };

    tailnet = {
      tcp = ports // {
        description = "TCP ports to open on the tailnet only (tailscale0).";
      };
      udp = ports // {
        description = "UDP ports to open on the tailnet only.";
      };
      trust = lib.mkOption {
        type = lib.types.bool;
        default = false;
        description = ''
          Whether to let everything in from the tailnet. Tailscale's ACL
          policy then decides who reaches the machine; leave it off to keep
          the firewall in charge.
        '';
      };
    };

    allowPing = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Whether to answer ping.";
    };

    logRefused = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Whether to log refused connections (noisy on a machine on the internet).";
    };
  };

  config = lib.mkMerge [
    { networking.firewall.enable = cfg.enable; }
    (lib.mkIf cfg.enable {
      networking.firewall = {
        inherit (cfg) allowPing;
        logRefusedConnections = cfg.logRefused;
        trustedInterfaces = lib.optional cfg.tailnet.trust "tailscale0";
      };
      vex.contrib.firewall = {
        inherit (cfg) tcp udp;
        interfaces = lib.mkIf (cfg.tailnet.tcp != [ ] || cfg.tailnet.udp != [ ]) {
          tailscale0 = { inherit (cfg.tailnet) tcp udp; };
        };
      };
    })
  ];
}
