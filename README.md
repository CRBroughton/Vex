# Vex

> [!CAUTION]
> Vex is a work in progress. I'm building it slowly and publicly, expect rough edges, missing modules, and breaking changes.

Vex is an opinionated declarative developer environment and NixOS distro. Opinionated by default, extensible by design.

Vex comes in two flavours:

- **Vex** - a declarative developer environment that works on any system running Nix, Works on macOS, Ubuntu, NixOS. Manages your shell, tools, language runtimes, and dotfiles via Home Manager.
- **VexOS** - everything in Vex, plus full NixOS system management. Desktop environment, services, hardware, secrets, and fleet management. 


**Running several machines?** Start with [Running a fleet with Vex](docs/fleet.md): one server builds, caches and deploys every machine, with a dashboard over SSH.

## Getting Started

| You are | Start here |
|---|---|
| New to NixOS, with a computer to install it on | [Your first Vex computer](docs/start.md) |
| On NixOS, and want a few modules | [Vex modules on any NixOS machine](#vex-modules-on-any-nixos-machine) |
| On macOS or Linux, with Nix | [Vex (Home Manager)](#vex-home-manager) |
| Writing your own NixOS configuration | [VexOS (NixOS)](#vexos-nixos) |
| Running several machines | [Running a fleet with Vex](docs/fleet.md) |

To get the `vex` command by itself, with flakes enabled: `nix profile install github:CRBroughton/vex`. Apps and settings come from modules, not from `nix profile`.

The two sections below write the Nix by hand. Vex is a library there: you consume it from your own configuration repository rather than cloning it directly.

### Vex (Home Manager)

Works on macOS, Ubuntu, NixOS, or any system with Nix installed.

Create a `flake.nix` in your config repository:

```nix
{
  inputs = {
    nixpkgs.url = "github:nixos/nixpkgs/nixos-unstable";
    vex = {
      url = "github:CRBroughton/vex";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };

  outputs = { vex, self, ... }@inputs:
  {
    homeConfigurations."craig" = vex.lib.mkUser {
      inherit self;
      user = "craig";
      system = "aarch64-darwin"; # or x86_64-linux
      stateVersion = "25.05";
    };
  };
}
```

`self` lets Vex resolve `users/craig` against *your* repository rather than Vex's own — always pass it.

Create `users/craig/default.nix`:

```nix
{ ... }:
{
  home.username = "craig";
  home.homeDirectory = "/home/craig";

  vex.shell.enable = true;

  vex.git = {
    userName = "Craig Broughton";
    userEmail = "craig@example.com";
    ignores = [ ".DS_Store" ".local/" ];
  };
}
```

Apply:

```bash
home-manager switch --flake .#craig
```

---

### VexOS (NixOS)

Full system management for NixOS machines.

```nix
{
  inputs = {
    nixpkgs.url = "github:nixos/nixpkgs/nixos-unstable";
    vex = {
      url = "github:CRBroughton/vex";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };

  outputs = { vex, self, ... }@inputs:
  {
    nixosConfigurations.my-machine = vex.osLib.mkHost {
      inherit self;
      hostname = "my-machine";
      users = [ "craig" ];
      stateVersion = "25.05";
    };
  };
}
```

`self` lets Vex resolve `hosts/my-machine` and `users/craig` against *your* repository rather than Vex's own — always pass it.

Create `hosts/my-machine/default.nix`:

```nix
{ ... }:
{
  imports = [ ./hardware.nix ];

  boot.loader.systemd-boot.enable = true;
  boot.loader.efi.canTouchEfiVariables = true;

  networking.hostName = "my-machine";
}
```

`hosts/my-machine/hardware.nix` is generated for you by `nixos-generate-config` (see [Deploying a New Machine](#deploying-a-new-machine) below).

Vex splits each user into two files: a NixOS-level `common.nix` for the system account, and a home-manager `default.nix` for the user's environment.

Create `users/craig/common.nix`:

```nix
{ config, pkgs, ... }:
{
  users.users.craig = {
    isNormalUser = true;
    home = "/home/craig";
    shell = pkgs.fish; # a package, not a string — required for /etc/shells registration
    hashedPasswordFile = config.age.secrets.craig-password.path;
  };

  age.secrets.craig-password = {
    file = ../../secrets/craig-password.age;
  };
}
```

Create `users/craig/default.nix`:

```nix
{ ... }:
{
  home.username = "craig";
  home.homeDirectory = "/home/craig";
  home.stateVersion = "25.05";

  vex.shell.enable = true;

  vex.git = {
    userName = "Craig Broughton";
    userEmail = "craig@example.com";
    signing.enable = true;
  };
}
```

Apply:

```bash
nixos-rebuild switch --flake .#my-machine
```

---

## Hosts and users as data (`vex.json`)

Instead of writing Nix, a host or user can be described in a `vex.json` file. `mkHost` and `mkUser` pick it up automatically; hand-written Nix hosts keep working unchanged.

```
hosts/desktop/
├── vex.json      # what the host runs
├── hardware.nix  # from nixos-generate-config
└── extra.nix     # optional hand-written Nix (e.g. the bootloader); never touched by tools
users/craig/
└── vex.json      # the user's defaults: Home Manager modules on every host they're on
```

```json
// hosts/desktop/vex.json
{
  "host": "desktop",
  "system": "x86_64-linux",
  "stateVersion": "25.05",
  "users": ["craig"],
  "modules": {
    "desktop": {},
    "tailscale": {},
    "agent": { "repo": "https://github.com/yourname/fleet.git" }
  }
}
```

```json
// users/craig/vex.json
{
  "modules": {
    "git": { "userName": "Craig", "userEmail": "craig@example.com", "signing": { "enable": true } },
    "neovim": {}
  }
}
```

```nix
# flake.nix: system, stateVersion and users now come from vex.json
nixosConfigurations.desktop = vex.osLib.mkHost { inherit self; hostname = "desktop"; };
homeConfigurations.craig = vex.lib.mkUser { inherit self; user = "craig"; system = "aarch64-darwin"; };
```

- **`modules`** maps a module name (a directory under [`modules/`](modules/README.md)) to its options. Listing a module turns it on; options left out take the module's defaults. The options each module accepts are in its `manifest.json`.
- NixOS modules go in the host file. Home Manager modules go in the user file as that person's defaults, on every machine they use, and a host file can list them too, for its users on that machine only: its options merge over the user's, and `false` turns a default off there. A module with both halves (e.g. `desktop`) listed in a host file is turned on for every user on that host; per-user options for it go in the user file.

```json
// hosts/server/vex.json: craig's defaults, minus neovim, with a work git email
"modules": { "server": {}, "neovim": false, "git": { "userEmail": "ops@example.com" } }
```
- Optional modules (`ai`, `server`, `agent`, `media`) are imported when listed; no `externalModules` needed.
- A user without `users/<name>/common.nix` gets a plain normal account. For standalone `mkUser`, the user file may also set `username`, `homeDirectory` and `stateVersion`.
- `users/<name>/default.nix` still wins over `users/<name>/vex.json` when both exist.
- Bundles and apps are not supported yet.

The formats are described by [`schema/host.schema.json`](schema/host.schema.json) and [`schema/user.schema.json`](schema/user.schema.json). See `playground/hosts/data-demo/` and `playground/users/ada/` for working examples.

---

## A fleet: every machine in one repo

To run several machines from one repo, two commands do the setup. From your computer (with `nix`, the GitHub CLI `gh`, and Tailscale), and root SSH by key to each target running any Linux:

```bash
vex setup 203.0.113.7      # the fleet server: repo, keys, secrets, install
vex join 192.168.1.40      # each machine after: probe, files, install, first report
```

`vex setup` looks at the machine (boot mode, disks, network). It asks for a name, your user, the disk and a GitHub repo, and prints a Tailscale policy to paste. Then it makes the repo from the fleet template, with:
- your key as admin;
- the server's host key, the cache signing key and the builder's deploy key;
- every secret encrypted to the rules in `secrets/secrets.nix`.

It pushes the repo, installs NixOS with nixos-anywhere, and waits until `ssh vex@<server>` answers over the tailnet. `vex join` asks the same questions, plus what the machine is (laptop, desktop, server). The server then writes the machine's files and host key, and re-encrypts the shared secrets for it. Your computer installs it, fetching the fleet's builds from the server over SSH (with the new machine's host key, since it is not on the tailnet yet) rather than building. Then `join` waits for the machine's first report. Meanwhile the dashboard (`ssh -t vex@<server>`) shows the machine as "joining: <step>", and the activity feed logs each step. Both ask before wiping a disk; `--keep` takes over a machine that already runs NixOS instead.

Admins can also add a machine from the dashboard: press `n`, give its address, and answer the same questions there. The server installs it itself, with an install key of its own, so the install keeps going when you close the dashboard (`esc` hides it, `n` shows it again). The first time, let that key in as root on the new machine:

```bash
ssh vex@<server> install-key | ssh root@192.168.1.40 'cat >> .ssh/authorized_keys'
```

or give the output of `ssh vex@<server> install-key` to a cloud provider as the machine's SSH key.

To take a machine out of the fleet, `ssh vex@<server> machine remove <name>` (admins), or `X` on it in the dashboard: its files and secrets go, the shared secrets are re-encrypted without its key, it leaves `fleet.json`, and with an OAuth client its Tailscale device goes too. Rejoining a wiped machine under the same name, `vex join` offers to replace the old one (`--replace` without a terminal), in one commit.

Give `vex setup` a Tailscale OAuth client (Auth Keys and Devices Core write scopes, `tag:fleet`). Every machine then gets its own single-use, pre-approved key, minted by the server when it is added; no reusable key is kept. A reusable auth key works too.

One machine is the **fleet server** (`vex.server`). On every push it builds every machine and serves the results from a signed binary cache. Every machine, the server included, runs the **agent** (`vex.agent`). The server tells it which system it built for it; the agent fetches that from the cache and switches to it, with nothing evaluated or built on the machine. Machines reach each other over Tailscale (`vex.tailscale`). Rollback is `git revert` and push.

Day-2 operations, on the selected machine in the dashboard or as `ssh vex@<server> <command>`:
- **Hold** (`H`, `hold <host>`): the machine stays at the commit it runs while the fleet moves on, until released (`H` again, `release <host>`). Held machines say so in their status, and in the commit list.
- **Roll back** (`b` on a row of its History tab, `rollback <host> <commit>`): the machine goes back to an older deployment and is held there.
- **Build again** (`R`, `retry`): the server builds the newest commit again, after a build failed for a passing reason (network, disk).
- **Errors** (`E`): everything that went wrong on the machine, in full: the deploy, evaluation or build error, failed units, and the server's build log.
- **Revert** (`c`, then `R` on a commit; `revert <commit>`, admins): a new commit undoing an older one, for the whole fleet.

Holds and rollbacks are `pins.json` in the fleet repo, changed by commits as you. The builder builds a held machine at its pinned commit, and the agent deploys that system.

Fleet updates (`u` in the dashboard, or `ssh vex@<server> updates`): the server checks for newer flake inputs on a schedule and keeps what it finds until you apply it.
- **When:** never (only when asked), every day, every week on a day, or every month on a date (1 to 28), at a time in 30-minute steps, in the server's time zone. The default is every Sunday at 03:00.
- **Which inputs:** any of the fleet flake's own inputs; all of them by default.
- **Then:** wait for your OK (the default), or apply it by itself.
- **Check now** (`U`, `updates check`): runs `nix flake update` on a copy of the fleet's flake. The dashboard lists each input that moved, with its old and new date and revision.
- **Preview:** an update found is a commit on the `vex/update` branch, not on main. The server builds every machine at it and publishes nothing, so no machine moves. The dashboard then lists each machine: built, with how many store paths change, the size change and whether its kernel changes (a reboot); or failed, with the error. `d` on a machine shows its package changes (`nix store diff-closures`) or its build log. The Fleet box says `update ready: builds on all 3`, or `on 2 of 3`.
- **Apply** (`A`, `updates apply`): main moves to exactly the commit the server built, so the machines deploy what was previewed, from builds already in the cache. (If main moved since, the new `flake.lock` is committed on top instead.) A machine that did not build keeps what it runs; hold it (`H`) first to keep it off the update. With "apply it by itself", the schedule's update applies only once it builds on every machine.
- **Drop** (`X`, `updates drop`): forget the update found; the next check finds it again.

Settings are `updates.json` in the fleet repo, changed by commits as you (`updates set every=week day=sunday at=03:00 then=wait inputs=all`). Only admins change settings, check, apply or drop.

Health, reboots and remote actions, on the selected machine in the dashboard or as `ssh vex@<server> …`:
- **Health:** each machine reports its disks, memory, load, system generations and kernel (running, and after a reboot), shown in its Status tab. A machine gets a warning (▲, its first warning as its summary) when a disk or memory is over a limit, it keeps too many generations, it is behind for days, or it has not reported for a while: an hour for servers, three days for laptops and desktops (the laptop or desktop module), which sleep and travel. `W` sets the limits (`health`, `health set disk=85 server=120`), as `health.json` in the fleet repo.
- **Reboots:** a machine whose kernel, modules or initrd changed says `needs a reboot: kernel 6.12.9 → 6.12.10`. `B` reboots it (`action <host> reboot`); the feed says when it is back, and with which kernel. Rebooting the server the dashboard runs on asks for its name.
- **Actions** (`A`, `action <host> …`): reboot, restart one of its services (picked from those it reports, failed first), clean up the Nix store keeping N system generations, or deploy now (the newest build, straight away, even one that failed before). Anyone who may change a machine may act on it.

Actions are pulled, not pushed: the hub keeps a queue per machine, and answers the machine's next report (within a minute) with what to run, signed with its SSH host key. The agent runs only actions signed by the hub's key (`vex.agent.hubKeys`, which a fleet sets from the hub server's `host-key.pub`), only these four kinds with checked arguments, and each only once, then reports the result. A machine asleep runs its actions when it wakes. Nothing on the server can log in to a machine.

People are managed from the dashboard too: `p` switches the left panel from hosts to people. For each person:
- **Access:** their role, their machines, their SSH keys (`a` add, `d` remove) and when they last connected. Admins also choose their machines (`m`), make them admin or not (`A`) and revoke them (`X`, typing their name).
- **Modules:** their home settings (`users/<name>/vex.json`), on every machine they use.
- **Machines:** the machines they may change; `enter` goes to one.

`+ add someone` asks for a name, an SSH key, what they may change, and whether to make their home settings. Every change is one commit as you, and `ssh vex@server` follows it at once. Anyone may add and remove their own keys, but not their last one. Admins cannot revoke themselves or stop being admin themselves, and the fleet keeps at least one admin. Admins are also `secrets/admins.nix`, which can open every secret: when the admins change, it is rewritten and the secrets the server can open are re-encrypted. A machine's own key (`secrets/hosts/<name>.age`) only admins can open, so run `just rekey` with an admin key afterwards; the dashboard says when. Revoking someone cannot unlearn what they read: rotate those secrets.

`ssh vex@server` (the dashboard, and edits as you) only works from the tailnet: `vex.server.hub.sshFrom`. Who may do what is `fleet.json`; only admins add machines.

The template's `justfile` still does each step by hand (`new-host`, `probe`, `install`, `cache-key`, `tailscale-key`, `rekey`, `rollback`); its README covers that path. Module details: [Fleet Server](modules/README.md#fleet-server-vexserver--vexos-only) and [Fleet Agent](modules/README.md#fleet-agent-vexagent--vexos-only).

`just test-vm` runs a NixOS VM test of the cache path: the server signs and serves, the agent's machine substitutes from it, and a client that doesn't trust the key is refused.

---

## Vex modules on any NixOS machine

No fleet needed: any NixOS flake can borrow vex's modules, one at a time.
Nothing else of vex comes with them (no shell, no nix settings, no
firewall defaults), so you can try one module on the system you already
have, and switch more over as you go. A machine set up this way can join
a fleet later with the same `vex.json`.

```bash
cd /etc/nixos            # wherever your flake is
vex init                 # writes vex.json, prints the lines below
```

```nix
# flake.nix, once
inputs.vex.url = "github:CRBroughton/vex";

nixosConfigurations.my-machine = nixpkgs.lib.nixosSystem {
  modules = [
    ./configuration.nix
    (inputs.vex.lib.machine ./vex.json)
  ];
};
```

Then work with modules like containers:

```bash
vex ls -a                                   # every module there is
vex inspect calendar                        # its options and defaults
vex add calendar usersFile=/var/lib/radicale/users
vex set calendar port=5233
vex ls                                      # what is on: applied or pending
vex apply --dry                             # build it and show what would change
vex apply                                   # build, show the change, switch
vex rm calendar
```

Once a module is listed, the machine has the `vex` CLI itself.

`vex apply` first shows what the change does to the settings each module
owns (`hardware.bluetooth.powerOnBoot  true → false`), and warns where
your own configuration sets one of them too: the same value is harmless,
a different one is a conflict to settle before you switch. `vex add`
warns about those as well. Then it builds `nixosConfigurations.<hostname>`
from the flake that holds `vex.json` (`--host=<name>` for another entry),
shows the package changes against the running system, and switches with
sudo. The previous system stays in the boot menu.

Outside a fleet, `agent`, `server` and `desktop` aren't available, and
personal (Home Manager) modules aren't either, yet.

## Modules

Vex modules live one per directory under [`modules/`](modules/README.md), each with a `manifest.json`. Modules are opt-in unless marked as default.

### Shell (`vex.shell`)

Fish shell with Starship prompt, Zoxide, and a curated set of CLI tools.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.shell.enable` | bool | `true` | Enable the Vex shell. Set to `false` to manage your own. |

Included tools: `bat`, `eza`, `btop`, `ripgrep`, `fd`, `carapace`, `just`, `direnv`

To opt out:

```nix
vex.shell.enable = false;
```

To extend:

```nix
programs.fish.shellAliases = {
  g = "git";
  k = "kubectl";
};
```

---

### Git (`vex.git`)

Git, SSH, and commit signing configuration.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.git.enable` | bool | `true` | Enable Vex git configuration. |
| `vex.git.userName` | string | — | Git commit author name. |
| `vex.git.userEmail` | string | — | Git commit author email. |
| `vex.git.ignores` | list | `[]` | Global gitignore patterns. |
| `vex.git.identityFile` | string | `~/.ssh/id_ed25519` | SSH identity file path. |
| `vex.git.signing.enable` | bool | `false` | Enable SSH commit signing. |
| `vex.git.signing.key` | string | `~/.ssh/id_ed25519` | SSH signing key path. |

Example:

```nix
vex.git = {
  userName = "Craig Broughton";
  userEmail = "craig@example.com";
  ignores = [ ".local/" ".DS_Store" ];
  signing = {
    enable = true;
    key = "~/.ssh/id_ed25519";
  };
};
```

---

### Devenv (`vex.devenv`)

Installs [devenv](https://devenv.sh) for declarative, per-project development environments — separate from your system-level Vex config, scoped to whatever repo you're in.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.devenv.enable` | bool | `true` | Install devenv. |

See [Templates](#templates) below for ready-made devenv projects.

---

### Neovim (`vex.neovim`)

Neovim configured via [nvf](https://github.com/notashelf/nvf) — LSP, completion (nvim-cmp), fuzzy-find (telescope), file tree (neo-tree), statusline (lualine), and the gruvbox theme, with Nix language support (LSP + treesitter) on by default since you're likely editing a Vex-based config in it.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.neovim.enable` | bool | `false` | Enable Neovim via nvf. |

nvf exposes its full option surface as `programs.nvf.settings` — nothing is hidden. Extend it directly for more languages, plugins, or to override any default:

```nix
vex.neovim.enable = true;

programs.nvf.settings.vim.languages = {
  go.enable = true;
  typescript.enable = true; # also covers JS, via ts_ls
};
```

---

### Desktop (`vex.desktop`) — VexOS only

A desktop session. By default Vex's own: [niri](https://github.com/YaLTeR/niri) (scrollable-tiling Wayland compositor) plus [noctalia](https://github.com/noctalia-dev/noctalia) (bar, launcher, control center, lock screen, wallpaper theming); `vex.desktop.enable` turns both on together, at both the system and home level. `vex.desktop.environment` picks KDE Plasma or GNOME instead; each user's home settings follow the machine's choice.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.desktop.enable` | bool | `false` | Enable the desktop. |
| `vex.desktop.environment` | `"niri"`, `"plasma"` or `"gnome"` | `"niri"` | Which desktop (system): niri + noctalia, KDE Plasma 6 with SDDM, or GNOME with GDM. |
| `vex.desktop.niri.enable` | bool | `false` | Niri alone (compositor, keybinds, greetd/tuigreet login). |
| `vex.desktop.noctalia.enable` | bool | `false` | Noctalia alone (bar, launcher, wallpaper, a built-in `Mod+Slash` keybind cheatsheet shipped as a noctalia plugin). |
| `vex.desktop.wallpaper` | path | bundled | Wallpaper shown by Noctalia (home). |
| `vex.desktop.niri.accentColor` | string | `"#333547"` | Focus-ring color of the active window (home). The default matches the bundled wallpaper. |

The individual toggles still exist if you want niri without noctalia (or vice versa), but the wallpaper and a couple of niri's own defaults (window rounding, a focus-ring color picked to match the bundled wallpaper) currently assume both are on together.

To match the focus ring to your own wallpaper, list the colors of its reduced palette, pick the lightest and set it as `vex.desktop.niri.accentColor`:

```bash
nix shell nixpkgs#imagemagick --command \
  magick wallpaper.jpg -resize 256x256 -colors 16 -unique-colors txt:- | grep -o '#[0-9A-F]\{6\}'
```

```nix
# hosts/my-machine/default.nix (system)
vex.desktop.enable = true;

# users/craig/default.nix (home)
vex.desktop.enable = true;
```

---

### Auto-Upgrade (`vex.autoUpgrade`) — VexOS only

Scheduled, unattended `nixos-rebuild` upgrades from your own config repo.

> **Deprecated:** use `vex.agent` (see [optional modules](modules/README.md#fleet-agent-vexagent--vexos-only)), which deploys on every push and can download from the fleet server's cache. The two cannot be enabled together.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.autoUpgrade.enable` | bool | `false` | Enable scheduled upgrades. |
| `vex.autoUpgrade.flake` | string | — | Your config repo's flake URL (not Vex's). Required. |
| `vex.autoUpgrade.schedule` | string | `"04:00"` | When to run, systemd calendar format. |
| `vex.autoUpgrade.allowReboot` | bool | `false` | Reboot automatically after kernel updates. |
| `vex.autoUpgrade.flags` | list | `[]` | Extra flags passed to `nixos-rebuild`. |
| `vex.autoUpgrade.rebootWindow.lower` / `.upper` | string | `"03:00"` / `"05:00"` | Permitted reboot window, when `allowReboot` is set. |

```nix
vex.autoUpgrade = {
  enable = true;
  flake = "github:yourorg/your-config";
  allowReboot = false;
};
```

### Tailscale (`vex.tailscale`) — VexOS only

Puts the machine on your [Tailscale](https://tailscale.com) tailnet, the private network the fleet server (`vex.server`) and agents (`vex.agent`) talk over.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.tailscale.enable` | bool | `false` | Enable Tailscale. |
| `vex.tailscale.authKeyFile` | string | `null` | Absolute path to an auth key (e.g. an agenix secret) to join the tailnet on first boot. Leave null to run `sudo tailscale up` by hand. |
| `vex.tailscale.extraUpFlags` | list | `[]` | Extra flags for `tailscale up`, e.g. `--advertise-tags=tag:fleet`. |

```nix
vex.tailscale = {
  enable = true;
  authKeyFile = config.age.secrets.tailscale-auth-key.path; # keep it out of the Nix store
};
```

### SSH (`vex.ssh`) — VexOS only

Every machine runs an SSH server that takes keys only: no passwords, and root by key alone (vex join and admins use it). On by default.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.ssh.enable` | bool | `true` | Run the SSH server. |
| `vex.ssh.passwordLogin` | bool | `false` | Accept passwords and keyboard-interactive logins. |
| `vex.ssh.rootLogin` | `"keys"` or `"no"` | `"keys"` | Whether root may log in (by key only). |
| `vex.ssh.openFirewall` | bool | `true` | Open the SSH port to every network, not just the tailnet. |

### Firewall (`vex.firewall`) — VexOS only

Closed unless opened: modules open what they need, and these options open the rest, on every network or on the tailnet alone. On by default.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.firewall.enable` | bool | `true` | Run the firewall. |
| `vex.firewall.tcp` / `.udp` | list of ports | `[]` | Open on every network. |
| `vex.firewall.tailnet.tcp` / `.udp` | list of ports | `[]` | Open on the tailnet only. |
| `vex.firewall.tailnet.trust` | bool | `false` | Let everything in from the tailnet (Tailscale's ACL decides). |
| `vex.firewall.allowPing` | bool | `true` | Answer ping. |
| `vex.firewall.logRefused` | bool | `false` | Log refused connections. |

### Backups (`vex.backups`) — VexOS only

[restic](https://restic.net) on a schedule, pruned to a few dailies, weeklies and monthlies.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.backups.enable` | bool | `false` | Back up on a schedule. |
| `vex.backups.repository` | string | `null` | Where, as restic names it: a path, `sftp:host:/path`, `s3:…`, `b2:…`, `rest:…`, `rclone:<remote>:<path>`. One per machine. |
| `vex.backups.passwordFile` | string | `null` | The repository's password (an agenix secret). |
| `vex.backups.environmentFile` | string | `null` | `KEY=value` lines for restic, e.g. S3 credentials. |
| `vex.backups.rcloneConfigFile` | string | `null` | An rclone config (an agenix secret) for an `rclone:` repository: Google Drive, Dropbox, OneDrive and more. Make it with `rclone config` on your computer. |
| `vex.backups.paths` | list | `["/home"]` | What to back up. |
| `vex.backups.exclude` | list | caches, Trash, `node_modules`, `target` | What to leave out. |
| `vex.backups.schedule` | string | `"daily"` | systemd `OnCalendar`; a missed run happens at next boot. |
| `vex.backups.keep.daily` / `.weekly` / `.monthly` | int | `7` / `4` / `6` | How many to keep. |

```json
"backups": { "enable": true, "repository": "sftp:backup@nas:/srv/restic/laptop", "passwordFile": "/run/agenix/restic-password" }
```

### Laptop (`vex.laptop`) — VexOS only

Battery saving, lid and Bluetooth. `vex join` turns it on for a machine you call a laptop.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.laptop.enable` | bool | `false` | Laptop power management. |
| `vex.laptop.power` | `"power-profiles"` or `"tlp"` | `"power-profiles"` | power-profiles-daemon (pick a profile from the desktop) or TLP (tunes everything on battery). |
| `vex.laptop.lid` | `"suspend"`, `"hibernate"`, `"lock"`, `"ignore"` | `"suspend"` | What closing the lid does (nothing when docked). |
| `vex.laptop.bluetooth` | bool | `true` | Bluetooth. |
| `vex.laptop.bluetoothOnBoot` | bool | `false` | Power Bluetooth up at boot, so devices reconnect by themselves. Off saves battery; turn it on from the desktop. |

### Printing (`vex.printing`) — VexOS only

CUPS, with network printers found by themselves. Most printers from the last ten years print driverless; older ones need a driver.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.printing.enable` | bool | `false` | Printing. |
| `vex.printing.drivers` | list | `[]` | Any of `gutenprint`, `hplip`, `brlaser`, `epson-escpr`, `epson-escpr2`, `cnijfilter2`, `splix`. |
| `vex.printing.discover` | bool | `true` | Find printers on the local network (mDNS). |

### Containers (`vex.containers`) — VexOS only

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.containers.enable` | bool | `false` | Containers. |
| `vex.containers.engine` | `"podman"` or `"docker"` | `"podman"` | Podman (no daemon, rootless, with a `docker` command) or the Docker daemon. |
| `vex.containers.users` | list | `[]` | With Docker: who may use it (the `docker` group, as good as root). |

### Browser (`vex.browser`) — personal, Linux

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.browser.enable` | bool | `false` | A web browser. |
| `vex.browser.browser` | `"firefox"` or `"chromium"` | `"firefox"` | Which. |
| `vex.browser.default` | bool | `true` | It opens web links. |

### Gaming (`vex.gaming`) — VexOS only, x86_64

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.gaming.enable` | bool | `false` | GameMode and gamescope, and Steam unless turned off. |
| `vex.gaming.steam` | bool | `true` | Steam, with Proton for Windows games (unfree). |
| `vex.gaming.remotePlay` | bool | `false` | Open the firewall for Steam Remote Play. |

### GOG games (`vex.gog`) — NixOS

`vex-gog` downloads, unpacks and starts games you own on GOG. Your library comes from your GOG account; nothing about it goes in your config. A game whose engine is a Vex module (Morrowind with `vex.openmw`, Diablo with `vex.devilutionx`, Dragon Age: Origins with `vex.paragon`, Locomotion with `vex.openloco`, RollerCoaster Tycoon with `vex.openrct2`, Caesar III with `vex.augustus`) runs on that. Other games are Windows ones: they run with Proton when `vex.gog.proton` is on; otherwise `vex-gog` can only unpack them, and asks before downloading.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.gog.enable` | bool | `false` | The `vex-gog` command. |
| `vex.gog.language` | string | `"en"` | Language of the installers; `"de,en"` takes German where there is one. |
| `vex.gog.proton` | bool | `false` | Play Windows games with Proton (a 3 GB or so download; x86_64). |
| `vex.gog.opengl` | list | `[]` | Games to draw with OpenGL rather than Vulkan, for those that crash or hang the graphics driver; named as in `vex-gog list`. |

```bash
vex-gog login              # once, in your browser; the session is kept in your home, not in Nix
vex-gog list               # games you own, and which Vex can set up
vex-gog install            # choose one from a menu
vex-gog install morrowind  # or by name (tab completes it), into ~/.local/share/gog/morrowind
vex-gog play               # choose an installed game from a menu
vex-gog play morrowind     # or by name; it is in your desktop's menu too
vex-gog uninstall morrowind  # asks first; a Windows game's C: drive stays unless you add --saves
```

To sign in, open the address `vex-gog login` prints. You end up on a blank page: paste its address (with `code=` in it) back into the terminal.

Some games are several programs, such as one for each expansion: `vex-gog play` lists each, and in the desktop's menu they are under a right click.

Each Windows game has its own `C:` drive in `~/.local/share/vex-gog/prefixes/<game>` (about 700 MB), and many keep their saves there. The first start also runs the steps GOG's installer would (registry settings, mostly). Not every game works, and there are no updates, cloud saves or DLC: for those, use Heroic.

The library is kept for a day; `vex-gog list --refresh` asks GOG again. It has the games with a Windows installer, which is what `vex-gog` downloads.

If GOG's downloads don't work, get the offline installer from gog.com and run `vex-gog install morrowind --from setup.exe` (keep its `.bin` files next to it).

### OpenMW (`vex.openmw`) — NixOS

An open-source engine for Morrowind. You need the game: with `vex.gog` on, `vex-gog install morrowind` gets it from GOG and writes `~/.config/openmw/openmw.cfg` (an old one is kept as `openmw.cfg.bak`); then `openmw` plays it, with no installation wizard. For a copy from elsewhere, run `openmw-wizard`.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.openmw.enable` | bool | `false` | OpenMW. |
| `vex.openmw.package` | package | `pkgs.openmw` | Which build of it (Nix only). |

On any NixOS machine, with `vex.lib.machine ./vex.json`: `{ "modules": { "gog": {}, "openmw": {} } }`.

### DevilutionX (`vex.devilutionx`) — NixOS

An engine for Diablo and Hellfire. You need the game: with `vex.gog` on, `vex-gog install diablo` gets it from GOG and links its files into `~/.local/share/diasurgical/devilution`, where saves go too. If you installed Diablo before turning this on, run `vex-gog setup diablo`. For a copy from elsewhere, put its `.mpq` files there yourself.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.devilutionx.enable` | bool | `false` | DevilutionX. |
| `vex.devilutionx.package` | package | `pkgs.devilutionx` | Which build of it (Nix only). |

Its licence counts as unfree, so a machine that uses `vex.lib.machine` has to allow it (`nixpkgs.config.allowUnfree`). There is no ready-made build: it compiles for a few minutes.

### Paragon (`vex.paragon`) — NixOS, x86_64

[DAOParagonEngine](https://github.com/Whocares66-Dev/DAOParagonEngine), an engine for Dragon Age: Origins with ultrawide, controller and mod support. It is young (its releases are marked as previews) and has known crashes: save often. You need the game: with `vex.gog` on, `vex-gog install dragon_age_origins` gets it from GOG (a 23 GB download, 37 GB unpacked, and room for both while it unpacks), and `vex-gog play dragon_age_origins` starts it. If you installed the game before turning this on, run `vex-gog setup dragon_age_origins`. Copies from Steam and Heroic are found without that; for any other, run `paragon-launcher`, which has the display settings too.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.paragon.enable` | bool | `false` | Paragon. |
| `vex.paragon.package` | package | its own Linux release | Which build of it (Nix only). |

Saves, mods and settings are in `~/Documents/BioWare/Dragon Age`. They are not shared with the original game under Proton, which keeps its own. To play the original instead, turn this off and `vex.gog.proton` on.

### OpenLoco (`vex.openloco`) — NixOS

[OpenLoco](https://openloco.io), an open-source engine for Chris Sawyer's Locomotion. You need the game: with `vex.gog` on, `vex-gog install chris_sawyers_locomotion` gets it from GOG, and `vex-gog play chris_sawyers_locomotion` starts it. If you installed the game before turning this on, run `vex-gog setup chris_sawyers_locomotion`. For a copy from elsewhere, run `OpenLoco`: it finds Steam's and Heroic's, and asks where any other is.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.openloco.enable` | bool | `false` | OpenLoco. |
| `vex.openloco.package` | package | `pkgs.openloco`, 26.12 or newer | Which build of it (Nix only). |

Saves and settings are in `~/.config/OpenLoco`. Where nixpkgs has an older OpenLoco, Vex builds 26.12 instead, which takes a few minutes.

### OpenRCT2 (`vex.openrct2`) — NixOS

[OpenRCT2](https://openrct2.io), an open-source engine for RollerCoaster Tycoon 1 and 2, with multiplayer. You need RollerCoaster Tycoon 2: with `vex.gog` on, `vex-gog install rollercoaster_tycoon_2` gets it from GOG, and `vex-gog play rollercoaster_tycoon_2` starts it. If you have the first game too, `vex-gog install rollercoaster_tycoon_deluxe` adds its parks and scenery; it does not play without the second. If you installed either before turning this on, run `vex-gog setup` with its name. For a copy from elsewhere, run `openrct2`: it finds Steam's, and asks where any other is.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.openrct2.enable` | bool | `false` | OpenRCT2. |
| `vex.openrct2.package` | package | `pkgs.openrct2` | Which build of it (Nix only). |

Saves and settings are in `~/.config/OpenRCT2`.

### Augustus (`vex.augustus`) — NixOS

[Augustus](https://github.com/Keriew/augustus), an open-source engine for Caesar III, with widescreen, zoom, and gameplay additions such as roadblocks. You need the game: with `vex.gog` on, `vex-gog install caesar_3` gets it from GOG, and `vex-gog play caesar_3` starts it. If you installed the game before turning this on, run `vex-gog setup caesar_3`. For a copy from elsewhere, run `augustus`: it asks where the game is.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.augustus.enable` | bool | `false` | Augustus. |
| `vex.augustus.package` | package | `pkgs.augustus` | Which build of it (Nix only). |

Saves are kept with the game's files, in `~/.local/share/gog/caesar_3`: copy them out before `vex-gog uninstall caesar_3`, which deletes them.

### Starsector (`vex.starsector`) — NixOS, x86_64

[Starsector](https://fractalsoftworks.com), a space combat and trading game. It is sold by its authors, not on GOG or Steam: Vex downloads the game (about 280 MB), and it asks for the activation code from your order email when it first starts. Start it from the desktop menu or with `starsector`.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.starsector.enable` | bool | `false` | Starsector. |
| `vex.starsector.memory` | int | `2` | Memory for the game, in GB. Many or large mods need 4 or more. |
| `vex.starsector.package` | package | nixpkgs' build, 0.98.5a or newer | Which build of it (Nix only). |

Unpack mods into `~/.local/share/starsector/mods`, then tick them in the game's launcher. Saves and screenshots are in `~/.local/share/starsector` too.

It is unfree, so a machine that uses `vex.lib.machine` has to allow it (`nixpkgs.config.allowUnfree`).

### Unciv (`vex.unciv`) — NixOS

[Unciv](https://github.com/yairm210/Unciv), a free remake of Civilization V with simple 2D graphics, multiplayer and mods. It needs no other game's files. Start it from the desktop menu or with `unciv`.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.unciv.enable` | bool | `false` | Unciv. |
| `vex.unciv.package` | package | `pkgs.unciv` | Which build of it (Nix only). |

Saves, mods and settings are in `~/.local/share/Unciv`, wherever it is started from.

### Free games (`vex.games`) — NixOS

Games that are free and complete, each with its own switch. They need no other game's files; start them from the desktop menu.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.games.enable` | bool | `false` | The games switched on below. |
| `vex.games.endlessSky` | bool | `false` | Endless Sky: space trading and combat. |
| `vex.games.mindustry` | bool | `false` | Mindustry: factory building and tower defence. |
| `vex.games.openttd` | bool | `false` | OpenTTD: a transport company game. |
| `vex.games.shatteredPixelDungeon` | bool | `false` | Shattered Pixel Dungeon: a roguelike of short runs. |

In a `vex.json`: `"games": { "openttd": true, "endlessSky": true }`.

### Virtual machines (`vex.virtualisation`) — VexOS only

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.virtualisation.enable` | bool | `false` | libvirt (KVM/QEMU), virt-manager, USB passthrough. |
| `vex.virtualisation.users` | list | `[]` | Who may manage virtual machines (the `libvirtd` group). |

### Syncthing (`vex.syncthing`) — VexOS only

Keeps folders in sync between machines. Folders and devices are set up in its web interface (http://127.0.0.1:8384), not in the fleet repo.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.syncthing.enable` | bool | `false` | Syncthing. |
| `vex.syncthing.user` | string | `null` | Whose files: it runs as this user, in their home. |
| `vex.syncthing.open` | `"tailnet"` or `"everywhere"` | `"tailnet"` | Where other devices reach it directly; elsewhere they go through Syncthing's relays. |

### Calendar (`vex.calendar`) — VexOS only

Your own calendars and contacts, with Radicale (CalDAV and CardDAV), in place of Google Calendar. Small enough for a Raspberry Pi.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `vex.calendar.enable` | bool | `false` | Radicale. |
| `vex.calendar.usersFile` | string | — (required) | Who may sign in: a file of htpasswd lines with bcrypt passwords (`htpasswd -nB craig`) that the `radicale` user can read, such as an agenix secret. |
| `vex.calendar.port` | port | `5232` | Calendars are at `http://<host>:5232/`. |
| `vex.calendar.open` | `"tailnet"` or `"everywhere"` | `"tailnet"` | Who may reach it. It is plain HTTP: on the tailnet that is encrypted by Tailscale; `"everywhere"` sends passwords unencrypted on your network. |

- **GNOME Calendar:** Settings → Online Accounts → *Calendar, Contacts and Files*, server `http://<host>:5232/`, your user and password. The calendars appear in GNOME Calendar and Contacts.
- **Phones:** DAVx⁵ (Android) or Settings → Calendar → Accounts → CalDAV (iOS), same address.
- **Moving from Google:** export from Google Calendar (Settings → Import & export → Export: one `.ics` per calendar), then in GNOME Calendar choose the menu → Import, and pick the Radicale calendar.
- **Back it up:** the data is in `/var/lib/radicale/collections`; add it to `vex.backups.paths`.

### Optional Modules — opt-in

Heavier modules — the `vex.ai` assistant, the `vex.media` media server, and the fleet `vex.server` and `vex.agent` — are marked optional in their manifests and are not auto-imported. See [`modules/README.md`](modules/README.md) for how modules are laid out, each optional module's options, and how to opt in.

---

### With Claude

The `vex` Claude Code plugin knows the modules. Ask it what your machines
can have, and it walks you through setting one up, secrets and your other
devices included. It has guides for the calendar so far.

```
/plugin install vex --marketplace CRBroughton/vex
```

Then, in your fleet repo: "what modules can pi-local have?", or "set up
the calendar on pi-local".

## Templates

Vex ships ready-made [devenv](https://devenv.sh)-based project templates, independent of the OS/home-manager side — use them for a project's dev environment regardless of whether that project has anything to do with Vex.

```bash
nix flake init -t github:CRBroughton/vex#typescript   # pnpm workspace, catalog-pinned
nix flake init -t github:CRBroughton/vex#go
nix flake init -t github:CRBroughton/vex#odin          # raylib bunnymark demo
nix flake init -t github:CRBroughton/vex#fleet         # a fleet repo (see "A fleet" above)
```

The devenv templates (all but `fleet`) drop a `devenv.nix`, `devenv.yaml`, `devenv.lock` (locked, so builds are reproducible out of the box), and `justfile` into the current directory.

### Interactive setup (`vex new`)

The `vex` CLI wraps the same templates with a few interactive prompts — enabling optional `devenv.nix` services (Postgres, Redis) and toggling pre-commit hooks, based on what the project actually needs:

```bash
nix run github:CRBroughton/vex -- new typescript ./my-project
nix run github:CRBroughton/vex -- new go ./my-project
nix run github:CRBroughton/vex -- new odin ./my-project
```

Templates are baked into the `vex` package at build time, so `vex new` works fully offline — no network fetch, no flake registry resolution at runtime. Answers can be piped when there is no terminal: `printf 'y\nn\n\n' | vex new go ./app` (Postgres yes, Redis no, pre-commit default yes). The CLI is written in Go; see [`cli/`](cli/README.md).

Enter the environment with `devenv shell`, or set up auto-activation once per project — `vex.shell` is Fish, which loads devenv's hook automatically (it ships with the Nix-installed package, no extra tooling):

```bash
devenv allow   # trust the project once
cd .           # auto-activates from here on
```

---

## Repository Structure

A typical Vex consumer repository looks like this:

```
my-config/
├── flake.nix
├── hosts/
│   └── my-machine/
│       ├── default.nix
│       └── hardware.nix
├── users/
│   └── craig/
│       ├── common.nix    # NixOS system account (VexOS only)
│       └── default.nix   # home-manager profile
├── modules/          # Your own custom modules
└── secrets/          # agenix encrypted secrets
    └── secrets.nix
```

---

## Trying It Without Installing

Want to see Vex running on real hardware (real GPU, real EGL — no VM software-rendering caveats) without touching your disk? Two options:

### Option 1: Live-rebuild from the official NixOS minimal ISO

Boot the [official NixOS minimal ISO](https://nixos.org/download) from USB. It runs entirely from RAM — nothing is written to disk unless you deliberately partition/install. Once you have network in the live session:

```bash
sudo nixos-rebuild test --flake github:yourorg/your-config#my-machine
```

This activates your Vex config live on the running (RAM-only) system. Use `test`, not `switch` — `switch` also installs the bootloader, which fails on the live ISO's read-only/non-existent EFI partition. `test` skips that step entirely. Reboot and it's gone, as if it never happened.

Working example against this repo's playground (the `demo` host):

```bash
sudo nixos-rebuild test --flake github:CRBroughton/vex?dir=playground#demo
```

### Option 2: Build your own bootable Vex ISO

This bakes your config directly into a bootable image, so it boots straight into it — no live-rebuild step needed. Still installs nothing; still boots from USB.

```bash
# Build the ISO (via the playground's `iso` host — see playground/hosts/iso/)
just build-iso

# Test it locally in QEMU before flashing to a USB stick
just run-iso

# Flash to USB (replace /dev/sdX with your actual device — this is destructive)
sudo dd if=playground/result/iso/vex.iso of=/dev/sdX bs=4M status=progress conv=fsync
```

To build an ISO for your own config rather than the playground, add a host that imports `"${modulesPath}/installer/cd-dvd/installation-cd-minimal.nix"` (see `playground/hosts/iso/default.nix` for a working example) and build `.config.system.build.isoImage`.

---

## Deploying a New Machine

### Local deploy (from the NixOS minimal ISO)

```bash
nix-shell -p git
git clone https://github.com/yourorg/your-config
cd your-config

nix run github:nix-community/nixos-anywhere -- \
  --flake .#my-machine \
  --target-host root@localhost \
  --generate-hardware-config nixos-generate-config ./hosts/my-machine/hardware.nix
```

### Remote deploy (from your machine)

```bash
nix run github:nix-community/nixos-anywhere -- \
  --flake .#my-machine \
  root@192.168.1.100
```

---

## Secrets Management

Vex uses [agenix](https://github.com/ryantm/agenix) for secrets management. Secrets are encrypted with SSH keys and decrypted at activation time.

```nix
# secrets/secrets.nix
let
  my-machine = "ssh-ed25519 AAAA... root@my-machine";
  craig = "ssh-ed25519 AAAA... craig@my-machine";
in
{
  "craig-password.age".publicKeys = [ my-machine craig ];
}
```

Encrypt a secret:

```bash
cd secrets
nix run github:ryantm/agenix -- -e craig-password.age
```

---

## Playground

The `playground/` directory is a self-contained consumer of Vex for development testing. It points at the local Vex source via `url = "path:../"` so changes can be tested immediately without pushing to GitHub.

```bash
# Build and run the test VM
just vm

# Test Vex Home build
just test-home

# Test VexOS build
just test-os

# Build a bootable ISO of the playground config
just build-iso
```

---

## Escape Hatches

Vex is opinionated but not a cage. At every level you can opt out or extend:

```nix
# Disable a default module
vex.shell.enable = false;

# Add your own packages
home.packages = with pkgs; [ steam discord ];

# Bring your own modules
home-manager.users.craig.imports = [ ./my-custom-module.nix ];
```

## Licence

MIT
