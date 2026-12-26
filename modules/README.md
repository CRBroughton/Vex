# Modules

Each directory here is one Vex module:

```
modules/<name>/
├── manifest.json   # what the module is, where it runs, what it owns
├── nixos.nix       # NixOS half (or nixos/default.nix), if any
└── home.nix        # Home Manager half (or home/default.nix), if any
```

`lib/modules.nix` reads the manifests. Modules not marked `"optional": true` are imported automatically: their NixOS halves by `mkHost`, their Home Manager halves by `mkHost` (for every user) and `mkUser`. `platforms` lists systems (`"x86_64-linux"`) or kernels (`"linux"`, `"darwin"`); `mkUser` only imports the Home Manager halves of modules that support its system, so Linux-only modules such as `desktop` never load on macOS.

### manifest.json

Validated against [`schema/manifest.schema.json`](../schema/manifest.schema.json) in CI.

| Field | Written by | Meaning |
|---|---|---|
| `name`, `description` | hand | Name (equals the directory) and one-line description. |
| `namespaces` | hand, optional | The `vex.*` attributes the module declares, when not just `[name]` (e.g. `auto-upgrade` declares `vex.autoUpgrade`). |
| `platforms` | hand | Systems or kernels the module supports. |
| `optional` | hand | `true`: not auto-imported; hosts opt in via the flake's `nixosModules` / `homeModules`. |
| `owns` | hand | Raw NixOS / Home Manager options only this module may set, e.g. `services.harmonia`, `systemd.services.vex-build-fleet`. A path covers everything below it; a trailing `*` matches any suffix. |
| `contributes` | hand | Contribution points it adds to (`unfree`, `firewall`, `nix`, `gog`). |
| `options` | **generated** | JSON Schema of the module's `vex.*` options, generated from the Nix declarations. Options that can't be JSON (packages) are marked `x-nix-only`. Run `just manifests` after changing an option; CI fails on a stale manifest. |

`just check-isolation` compares what each module writes against `owns` and `contributes` (see [`checker/`](../checker/README.md)).

## Contribution points

Some settings are shared by nature: firewall ports, allowed unfree packages, binary caches. A module does not write those NixOS options itself; it adds to a contribution point under `vex.contrib.*`, and `core` (`modules/core/contrib.nix`) turns all contributions into real config. That keeps every module inside its own namespace and makes it clear which module asked for what.

| Contribution point | Type | Becomes |
|---|---|---|
| `vex.contrib.unfree.packages` | list of package names | allowed unfree packages, when `vex.core.nixpkgs.allowAllUnfree = false` |
| `vex.contrib.firewall.tcp` / `.udp` | list of ports | `networking.firewall.allowedTCPPorts` / `allowedUDPPorts` |
| `vex.contrib.firewall.interfaces.<name>.tcp` / `.udp` | list of ports | the same, on one interface only |
| `vex.contrib.nix.substituters` | list of URLs | `nix.settings.substituters` |
| `vex.contrib.nix.trustedPublicKeys` | list of keys | `nix.settings.trusted-public-keys` |
| `vex.contrib.gog.games.<name>` | `id`, `module`, `enable`, `setup` script, `play` program | a GOG game `vex-gog` sets up, when `vex.gog` is on |

```nix
# modules/<name>/nixos.nix
config = lib.mkIf cfg.enable {
  services.syncthing.enable = true;          # owned by this module
  vex.contrib.firewall.tcp = [ 22000 ];      # shared surface
  vex.contrib.unfree.packages = [ "foo" ];
};
```

Package lists (`environment.systemPackages`, `home.packages`) are not a contribution point: any module may add packages.

`vex.core.nixpkgs.allowAllUnfree` defaults to `true`, so every unfree package is allowed today. Once modules declare their unfree packages, set it to `false` to allow only those listed. Standalone `mkUser` (Home Manager on its own, e.g. on macOS) still allows all unfree packages.

Keep this list short: each new contribution point is a design decision, reviewed like an API change.

## Optional modules

Optional modules are **not** auto-imported. Hosts and users that don't opt in never fetch or evaluate the module or its upstream inputs.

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
| Fleet Agent (`vex.agent`) | `vex.nixosModules.agent` | — |

## AI Assistant (`vex.ai`)

A local AI coding assistant: [Pi](https://pi.dev) configured against a locally-running [Ollama](https://ollama.com) model. The system side (`modules/ai/nixos.nix`) runs the Ollama service; the home side (`modules/ai/home/`) installs and configures Pi plus Vex skills.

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

The Vex fleet server: a signed binary cache ([harmonia](https://github.com/nix-community/harmonia)), reachable over Tailscale only, plus an optional builder that builds every host whenever the fleet repo changes. Machines running `vex.agent` with `cache.url` set then download their systems instead of building them. For a whole fleet repo, start from `nix flake init -t github:CRBroughton/vex#fleet` (see the [main README](../README.md#a-fleet-every-machine-in-one-repo)).

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.server.enable` | bool | `false` | Enable the fleet server. |
| `vex.server.cache.port` | port | `5000` | Port the cache listens on. |
| `vex.server.cache.priority` | int | `30` | Priority advertised to clients (lower is tried first; cache.nixos.org is 40), so machines prefer the fleet server. |
| `vex.server.cache.listenAddress` | string | `"[::]"` | Address the cache binds to. The firewall limits who can reach it. |
| `vex.server.cache.signKeyFile` | string | `null` | Absolute path to the cache's secret signing key on the server (e.g. an agenix secret). Required. |
| `vex.server.cache.allowedInterfaces` | list | Tailscale interface | Interfaces the cache port is opened on. |
| `vex.server.builder.enable` | bool | `false` | Build every host when the fleet repo's branch moves. |
| `vex.server.builder.repo` | string | — | Git URL of the fleet repo. Required with the builder. |
| `vex.server.builder.branch` | string | `"main"` | Branch to build. |
| `vex.server.builder.interval` | string | `"1min"` | Pause between checks (systemd time span). |
| `vex.server.builder.hosts` | list | `[]` | Hosts to build; empty means every host whose system is in `systems`. |
| `vex.server.builder.systems` | list | the server's system | Systems to build for; other hosts are skipped. |
| `vex.server.builder.keep` | int | `10` | Builds kept per host, so rollback targets stay in the cache. |
| `vex.server.builder.sshDeployKeyFile` | string | `null` | SSH deploy key for a private fleet repo. |
| `vex.server.builder.publish` | bool | `false` | After building a host, push the commit to `built/<host>` for agents with `waitForBuild`. Needs an SSH `repo` URL and a deploy key **with write access** in `sshDeployKeyFile`. |
| `vex.server.hub.enable` | bool | `builder.enable` | Run the fleet hub: machines report to it (`vex.agent.hubUrl`), it keeps the activity feed, and applies edits from `ssh vex@server` to the fleet repo. |
| `vex.server.hub.port` | port | `5001` | Port machines report on. |
| `vex.server.hub.allowedInterfaces` | list of strings | `cache.allowedInterfaces` | Interfaces that port is opened on: the tailnet. |
| `vex.server.hub.repo` / `branch` / `sshDeployKeyFile` | | the builder's | Where edits are pushed. The deploy key reaches the hub as a systemd credential, so the secret stays root-only. |
| `vex.server.cache.sshKeys` | list of strings | every `hosts/*/host-key.pub` (mkHost) | SSH keys that may fetch from the server's store over SSH (`nix-ssh`, read-only, from anywhere). A machine `vex join` installs is not on the tailnet yet: its installer fetches the fleet's builds this way, with the machine's new host key, instead of building. With the hub on, the server also trusts every `hosts/*/host-key.pub` in the hub's clone as soon as it is committed (sshd asks `vex keys nix-ssh`), so `vex join` need not wait for a redeploy. |
| `vex.server.hub.sshFrom` | list of strings or null | the tailnet and localhost | Addresses (CIDR) `ssh vex@server` works from. Anywhere else the vex user has no keys, so the dashboard and edits are tailnet-only. `null` allows anywhere. Other users' SSH is unaffected. |
| `vex.server.hub.hostKeyFile` | string or null | `/etc/ssh/ssh_host_ed25519_key` | The server's host key, as a systemd credential. With it the hub re-encrypts the shared secrets for each machine `vex join` adds. |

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
  builder = {
    enable = true;
    repo = "https://github.com/yourname/fleet.git";
  };
};
```

Check the cache from another machine on the tailnet: `curl http://server:5000/nix-cache-info`. Follow the builder with `journalctl -u vex-build-fleet -f`; run it now with `sudo systemctl start vex-build-fleet`. Builds are kept as GC roots under `/var/lib/vex-builder/gcroots/<host>/`.

**The hub sees the whole fleet.** Each machine with `vex.agent.hubUrl` runs `vex-report`, which reads its deploys (its own, or `comin status`), failed systemd units and the deploy journal every few seconds and sends a report when something changes (and every 30 s anyway). Reports are signed with the machine's SSH host key and accepted only if they match `hosts/<name>/host-key.pub` in the fleet repo and are less than five minutes old, so nothing on the tailnet can report for another machine. The hub keeps the latest report per machine in `/var/lib/vex/reports/`, an activity feed in `/var/lib/vex/events.jsonl` (deploys, failures, the builder's results from `/var/lib/vex-builder/status.json`), and a clone of the fleet repo. Follow it with `journalctl -u vex-hub -f`.

**Machines deploy what the server built, without evaluating it.** With `hubUrl`, the hub's keys and `waitForBuild` (as `vex setup` and `vex join` set up), the agent deploys the machine itself (`vex.agent.deployer = "vex"`). The builder records the store path of each system it publishes; the hub names it in its signed reply to the machine's report; the agent fetches it from the server's cache (`nix-store --realise`, checked against the cache's key), sets the system profile and runs its `switch-to-configuration`. That runs in a unit of its own, `vex-deploy`, so a switch that restarts the agent does not stop it: `journalctl -u vex-deploy` shows each deploy, `/var/lib/vex-agent/deploy.json` how the last ones went. Nothing is evaluated on the machine, so a Raspberry Pi deploys as quickly as the server; a deploy starts at the machine's next report, within 30 s of the build. A failed fetch is tried again after two minutes; a failed switch only when the system changes or someone asks (deploy now). A machine that deployed with comin switches over with comin's last deploy, and the agent stops comin once that is done.

**`ssh vex@server` is the fleet's front door.** With the hub on, sshd asks `vex keys` (its `AuthorizedKeysCommand`) for the `vex` user's keys: every key in the fleet repo's `fleet.json`, read from the hub's clone at each login, so adding or removing someone is a commit. Each key is forced to `vex serve --as <person>` with `restrict,pty`: no shell, no forwarding. People see the hosts `fleet.json` grants them (`"*"`: every host, every user, the builder's events). Without a command it opens the dashboard; `status`, `log`, `list`, `add`, `remove`, `set` and `unset` work as plain commands (`ssh vex@server help`). Edits go to the hub over a unix socket in `/run/vex`; the hub alone holds the deploy key, commits as the person and pushes, and the usual build-then-deploy follows.

**Agents should wait for the build.** The builder and the agents both poll `main`, so an agent can see a new commit before the server has built it, and then builds that commit itself (seen on a real fleet: the agent picked up a push 9 seconds after it landed, a minute before the builder). With `builder.publish` the server pushes each commit to `built/<host>` once that host is built, and agents with `vex.agent.waitForBuild` follow that branch instead, so they only see commits whose system is in the cache. A host whose build fails is not published and stays on its last good commit. The fleet template sets both up (`just builder-key`).

**If publishing breaks, deploy the server by hand.** With `waitForBuild` the server also deploys itself from `built/<server>`, so a builder that can't publish can't deliver its own fix either. Push the fix, then run `just deploy <server> you@<address>` (or `nixos-rebuild switch --flake .#<server> --target-host …`) once; from then on it updates itself again. `journalctl -u vex-build-fleet` shows publish errors, and a failed publish is retried every run.

**Turning `waitForBuild` on (with comin) takes effect after a successful deploy.** comin does not restart itself mid-switch; it picks up its new branch once the deploy that changed it succeeds. If that deploy failed, the agent keeps following the old branch until `sudo systemctl restart comin` (or a reboot); `sudo comin status` shows the branch it follows (`from origin/built/<host>`).

## Fleet Agent (`vex.agent`) — VexOS only

Pull-based deploys. In a fleet with a hub and builder, the agent deploys the system the fleet server built for this machine, as the hub names it, with nothing evaluated here (`deployer = "vex"`, see above). Without one, [comin](https://github.com/nlewo/comin) watches the fleet repo and switches to `nixosConfigurations.<networking.hostName>` whenever the followed branch changes. With `cache.url` set either downloads prebuilt paths from the fleet server instead of building them. Replaces `vex.autoUpgrade`; enabling both is an error.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.agent.enable` | bool | `false` | Enable the agent. |
| `vex.agent.deployer` | `"vex"` \| `"comin"` | `"vex"` with `waitForBuild`, `hubUrl` and the hub's keys, else `"comin"` | What deploys the machine: the agent, from what the hub names, or comin, from the fleet repo. |
| `vex.agent.repo` | string | — | Git URL of the fleet repo. Required. |
| `vex.agent.branch` | string | `"main"` | Branch to follow. Give a host that needs approval its own branch and merge into it to deploy. |
| `vex.agent.waitForBuild` | bool | `false` | Follow `built/<host name>` instead of `branch`: the fleet server moves it only once this host's system is in the cache (`vex.server.builder.publish`), so the machine never builds anything itself. |
| `vex.agent.operation` | `"switch"` \| `"boot"` | `"switch"` | `boot` applies the new system on the next reboot. |
| `vex.agent.pollInterval` | int | `60` | Seconds between checks. |
| `vex.agent.auth.sshDeployKeyFile` | string | `null` | SSH deploy key for a private repo (e.g. an agenix secret path). |
| `vex.agent.auth.accessTokenFile` | string | `null` | Access token file for a private repo. Set at most one of the two. |
| `vex.agent.allowedSignersFile` | string | `null` | OpenSSH allowed-signers file; only commits signed by a listed key are deployed. |
| `vex.agent.cache.url` | string | `null` | The fleet server's cache, e.g. `http://server:5000`. |
| `vex.agent.cache.publicKey` | string | `null` | The cache's public key. Required with `cache.url`. |
| `vex.agent.hubUrl` | string | `null` | The fleet hub, e.g. `http://server:5001`. The machine reports what it follows, builds and deploys, errors and failed units there, signed with its SSH host key. |

```nix
# hosts/parents/default.nix
vex.agent = {
  enable = true;
  repo = "https://github.com/yourname/fleet.git";
  branch = "parents";   # deploy by merging main into parents
  operation = "boot";   # never switch under someone mid-use
  cache = {
    url = "http://server:5000";
    publicKey = "vex-cache-1:…";
  };
};
```

With comin, the agent also follows a `testing-<hostname>` branch, which it applies with `test` (until reboot). Anyone who can push to the fleet repo can use it, so set `allowedSignersFile` on hosts where deploys need approval. `branch`, `pollInterval`, `auth` and `allowedSignersFile` are comin's: the vex deployer trusts only what the hub signs and the cache's key.
