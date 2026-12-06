{ config, lib, ... }:

let
  cfg = config.vex.server;
in
{
  options.vex.server = {
    enable = lib.mkEnableOption "the Vex fleet server (binary cache for the fleet's machines)";

    cache = {
      port = lib.mkOption {
        type = lib.types.port;
        default = 5000;
        description = "Port the binary cache (harmonia) listens on.";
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
  };

  config = lib.mkIf cfg.enable {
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
      settings.bind = "${cfg.cache.listenAddress}:${toString cfg.cache.port}";
    };

    # contrib: firewall.ports. Written directly until vex.core.firewall exists.
    networking.firewall.interfaces = lib.genAttrs cfg.cache.allowedInterfaces (_: {
      allowedTCPPorts = [ cfg.cache.port ];
    });
  };
}
