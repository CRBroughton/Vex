# Optional Modules

Modules here (and their home-manager halves in [`modules/home/optional/`](../../home/optional/)) are **not** auto-imported by `mkHost` or `mkUser`. Hosts and users that don't opt in never fetch or evaluate the module or its upstream inputs.

- **VexOS:** add `vex.nixosModules.<name>` to the host's `externalModules`. If the module has a home side, that's added for every user on the host automatically.
- **Vex (home-manager only):** add `vex.homeModules.<name>` to `mkUser`'s `externalModules`, where one exists.

```nix
# flake.nix
server = vex.osLib.mkHost {
  inherit self;
  hostname = "server";
  users = [ "craig" ];
  externalModules = [ vex.nixosModules.ai vex.nixosModules.media ];
};

craig = vex.lib.mkUser {
  inherit self;
  user = "craig";
  externalModules = [ vex.homeModules.ai ];
};
```

| Module | NixOS | Home |
|--------|-------|------|
| AI Assistant (`vex.ai`) | `vex.nixosModules.ai` | `vex.homeModules.ai` |
| Media Server (`vex.media`) | `vex.nixosModules.media` | — |
| Fleet Server (`vex.server`) | `vex.nixosModules.server` | — |

## AI Assistant (`vex.ai`)

A local AI coding assistant: [Pi](https://pi.dev) configured against a locally-running [Ollama](https://ollama.com) model. The system side (`ai.nix`) runs the Ollama service; the home side (`modules/home/optional/ai/`) installs and configures Pi plus Vex skills.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.ai.enable` | bool | `false` | Enable (system: Ollama service; home: Pi + skills). |
| `vex.ai.model` | string | `"qwen2.5-coder:7b"` | Ollama model to load/use. Keep the system and home values in sync. |
| `vex.ai.port` | port | `11434` | Port the local Ollama service listens on. |

On VexOS, enable both halves: Ollama on the host, Pi on the user:

```nix
# hosts/my-machine/default.nix
vex.ai.enable = true;

# users/craig/default.nix
vex.ai.enable = true;
```

With standalone Vex, `vex.homeModules.ai` only installs Pi; Ollama has to be running on the machine some other way.

## Media Server (`vex.media`) — VexOS only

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

## Fleet Server (`vex.server`) — VexOS only

The Vex fleet server. For now it is a signed binary cache ([harmonia](https://github.com/nix-community/harmonia)) that the fleet's machines download prebuilt systems from, reachable over Tailscale only.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.server.enable` | bool | `false` | Enable the fleet server. |
| `vex.server.cache.port` | port | `5000` | Port the cache listens on. |
| `vex.server.cache.listenAddress` | string | `"[::]"` | Address the cache binds to. The firewall limits who can reach it. |
| `vex.server.cache.signKeyFile` | string | `null` | Absolute path to the cache's secret signing key on the server (e.g. an agenix secret). Required. |
| `vex.server.cache.allowedInterfaces` | list | `["tailscale0"]` | Interfaces the cache port is opened on. |

Generate a signing key once, keep the secret half in agenix, and give the public half to every machine that should trust the cache:

```bash
nix key generate-secret --key-name vex-cache-1 > vex-cache-key
nix key convert-secret-to-public < vex-cache-key   # vex-cache-1:… (public)
```

```nix
# hosts/server/default.nix
vex.server = {
  enable = true;
  cache.signKeyFile = config.age.secrets.vex-cache-key.path; # keep it out of the Nix store
};
```

Check it from another machine on the tailnet: `curl http://server:5000/nix-cache-info`.
