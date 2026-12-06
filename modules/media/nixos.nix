{ config, lib, ... }:

let
  cfg = config.vex.media;

  vpnServices = [
    "jellyfin"
    "sonarr"
    "radarr"
    "prowlarr"
    "bazarr"
    "seerr"
    "transmission"
  ];

  service = name: enabled: {
    enable = enabled;
    inherit (cfg) openFirewall;
    vpn.enable = enabled && cfg.vpn.enable && lib.elem name cfg.vpn.services;
  };
in
{
  options.vex.media = {
    enable = lib.mkEnableOption "the Vex media server (Nixarr: Jellyfin, Sonarr, Radarr, Prowlarr, Bazarr)";

    mediaDir = lib.mkOption {
      type = lib.types.path;
      default = "/data/media";
      description = "Root directory for the media library and downloads.";
    };

    stateDir = lib.mkOption {
      type = lib.types.path;
      default = "/data/.state/nixarr";
      description = "Directory holding service state (databases, API keys, config).";
    };

    requests.enable = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Whether to run Seerr as the single place to request shows and films.";
    };

    downloader.enable = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Whether to run Transmission as the download client.";
    };

    openFirewall = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Open service ports on the firewall. Leave off when reaching the stack over Tailscale.";
    };

    vpn = {
      enable = lib.mkEnableOption "routing selected media services through a WireGuard VPN namespace";

      wgConf = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        example = "/run/agenix/wg.conf";
        description = ''
          Absolute path to the WireGuard config file on the target machine,
          e.g. an agenix secret path. A string, not a Nix path, so the secret
          is never copied into the world-readable Nix store.
        '';
      };

      services = lib.mkOption {
        type = lib.types.listOf (lib.types.enum vpnServices);
        default = [ "transmission" ];
        example = [
          "transmission"
          "prowlarr"
        ];
        description = "Which services to confine to the VPN namespace.";
      };

      accessibleFrom = lib.mkOption {
        type = lib.types.listOf lib.types.str;
        default = [ ];
        example = [ "192.168.2.0/24" ];
        description = "Extra IP ranges allowed to reach VPN-confined services (local ranges are included by Nixarr).";
      };
    };
  };

  config = lib.mkIf cfg.enable {
    assertions = [
      {
        assertion = cfg.vpn.enable -> cfg.vpn.services != [ ];
        message = "vex.media.vpn.enable is set but vex.media.vpn.services is empty.";
      }
    ];

    nixarr = {
      enable = true;
      inherit (cfg) mediaDir stateDir;

      # Further VPN tuning (openTcpPorts, exposeOnLAN, proxyListenAddr, ...)
      # can be set directly under nixarr.vpn.*.
      vpn = lib.mkIf cfg.vpn.enable {
        enable = true;
        inherit (cfg.vpn) wgConf accessibleFrom;
      };

      jellyfin = service "jellyfin" true;
      sonarr = service "sonarr" true;
      radarr = service "radarr" true;
      prowlarr = service "prowlarr" true;
      bazarr = service "bazarr" true;
      seerr = service "seerr" cfg.requests.enable;
      transmission = service "transmission" cfg.downloader.enable;
    };
  };
}
