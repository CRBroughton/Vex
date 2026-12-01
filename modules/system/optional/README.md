# Optional Modules — VexOS only

Modules in this folder are **not** auto-imported by `mkHost`. Each one is exported from the Vex flake as `vex.nixosModules.<name>`; opt in per host via `externalModules`. Hosts that don't opt in never fetch or evaluate the module's upstream inputs.

```nix
# flake.nix
server = vex.osLib.mkHost {
  inherit self;
  hostname = "server";
  users = [ "craig" ];
  externalModules = [ vex.nixosModules.media ];
};
```

## Media Server (`vex.media`, `vex.nixosModules.media`)

Jellyfin, Sonarr, Radarr, Prowlarr, Bazarr, Seerr and Transmission via [Nixarr](https://nixarr.com).

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.media.enable` | bool | `false` | Enable the media stack. |
| `vex.media.mediaDir` | path | `"/data/media"` | Media library and downloads root. |
| `vex.media.stateDir` | path | `"/data/.state/nixarr"` | Service state (databases, API keys). |
| `vex.media.requests.enable` | bool | `true` | Run Seerr (port 5055) for requesting shows/films. |
| `vex.media.downloader.enable` | bool | `true` | Run Transmission as the download client. |
| `vex.media.openFirewall` | bool | `false` | Open service ports. Leave off when using Tailscale. |
| `vex.media.vpn.enable` | bool | `false` | Confine selected services to a WireGuard VPN namespace. |
| `vex.media.vpn.wgConf` | string | `null` | Absolute path to the WireGuard config on the machine (e.g. an agenix secret). Required with `vpn.enable`. |
| `vex.media.vpn.services` | list | `["transmission"]` | Services to route through the VPN (any of jellyfin, sonarr, radarr, prowlarr, bazarr, seerr, transmission). |
| `vex.media.vpn.accessibleFrom` | list | `[]` | Extra IP ranges allowed to reach VPN-confined services. |

```nix
# hosts/server/default.nix
vex.media = {
  enable = true;
  vpn = {
    enable = true;
    wgConf = config.age.secrets.wg.path; # keep it out of the Nix store
    services = [ "transmission" "prowlarr" ];
  };
};
```

First run: open Seerr once, sign in with Jellyfin, and add Sonarr/Radarr with their API keys. Anything beyond these options can be set directly under `nixarr.*`.
