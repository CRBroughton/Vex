# Running a fleet with Vex

Vex runs a fleet of NixOS machines from one git repo. One machine, the
**fleet server**, is the control plane. It builds every machine, keeps the
builds in a cache, and serves a dashboard and commands over SSH. Every
machine, the server included, runs an **agent**. The agent pulls its own
configuration, deploys it, and reports how it is doing.

This guide covers starting a fleet, adding machines and running them day to
day. For the Nix side (modules, `vex.json`, writing your own Nix), see the
[README](../README.md).

## How it fits together

```
 your computer ──ssh──▶  fleet server (control plane)
                          ├─ hub:      dashboard, commands, reports, activity feed
                          ├─ builder:  builds every machine on each push
                          └─ cache:    serves the builds, signed
                                 ▲
             reports, actions    │   pulls builds
                                 │
   laptop   desktop   server   Raspberry Pi   (each runs the agent)
```

- **The fleet repo** (on GitHub) is the source of truth. Every change,
  from the dashboard or by hand, is a commit to it.
- **The builder** builds every machine on each push and publishes each build
  to a `built/<machine>` branch.
- **The agent** on each machine is told by the server which system was
  built for it. It fetches that from the cache and switches to it, so
  machines never evaluate or compile their configuration.
- **Machines report to the server** whenever something changes, and every
  30 seconds otherwise. A report covers
  what the machine runs, its deploys, failed services and health (disk,
  memory, kernel), and is signed with the machine's SSH host key.
- **Machines reach the server over Tailscale.** The server never logs in to
  a machine: everything it asks of a machine rides back on the reply to the
  machine's own report.

## What you need

- **Nix** on your computer.
- **The vex CLI:** `nix run github:CRBroughton/vex -- <command>`, or install
  it from the flake.
- **The GitHub CLI** (`gh`), logged in (`gh auth login`). Setup creates the
  fleet repo with it.
- **A Tailscale account.** Best is an OAuth client with the *Auth Keys* and
  *Devices Core* write scopes and the tag `tag:fleet`: every machine then
  gets its own single-use key. A reusable auth key also works.
- **An SSH key** (`~/.ssh/id_ed25519` by default). It becomes the fleet's
  first admin key.
- **A machine for the server**, running any Linux, with root SSH by key.
  A small cloud server is fine (2 CPUs, 4 GB RAM, 50 GB of disk or more).
  Setup **erases its disk**, unless it already runs NixOS (`--keep`).

## 1. Start the fleet

```bash
vex setup 203.0.113.7
```

Setup looks at the machine (boot mode, disks, network), then asks for:
- the server's name (default `server`);
- your user name (default `$USER`);
- the disk to install to (it asks you to type the server's name to confirm);
- the GitHub repo to create (default `<you>/fleet`).

It prints a Tailscale policy to paste into the Tailscale admin console. Then:
1. It writes the fleet repo, with your key as admin, the server's host key,
   the cache signing key and the encrypted secrets.
2. It creates the GitHub repo and gives the builder a deploy key.
3. It installs NixOS on the server and waits until the server answers on
   your tailnet.

Setup remembers the server, so later commands don't need it again.

### Only one machine?

```bash
vex setup --here
```

Run on a NixOS machine (your laptop, say), this makes it the fleet server
and its only machine. Nothing is wiped: it keeps its disks, and switches to
the fleet's config with `sudo nixos-rebuild switch`. Type the machine's name
to confirm. There is no Tailscale unless you pass a key (`--no-tailscale` skips it for a
remote server too), so other machines you join must reach it by name on
your network. When you get a real server later, join it and move the
server role to it (section 10).

## 2. Open the dashboard

```bash
ssh -t vex@server
```

`server` is the name you gave it, reachable over Tailscale. The dashboard
lists every machine you may see, with its state:

| Mark | Meaning |
|---|---|
| `●` | up to date |
| `◐` | busy: building, deploying, joining |
| `▲` | needs attention: a warning, or behind |
| `✗` | failed: a deploy, a build, or a failed service |

Press `?` for every key. Any command also works without the dashboard:
`ssh vex@server status`, `ssh vex@server log`, and so on. See the
[command reference](#command-reference).

## 3. Add machines

You need to be an admin to add machines. There are three ways.

### A machine you can install over SSH

Any Linux reachable as root by SSH key. Its disk is erased.

In the dashboard, press `n` and give its address. The first time, let the
server's install key in as root on the new machine:

```bash
ssh vex@server install-key | ssh root@192.168.1.40 'cat >> .ssh/authorized_keys'
```

With a cloud provider, give the output of `ssh vex@server install-key` as
the new machine's SSH key when you create it instead.

Then answer:
- **Name:** the machine's host name.
- **User:** who uses it, or `none`.
- **Kind:** the modules to start with: `laptop`, `desktop`, `server` or
  `none`.
- **Disk:** type the name to confirm the wipe.

The server installs it from its own cache and waits for its first report.
The install keeps going if you close the dashboard: `esc` hides it, `n`
shows it again.

From your own computer instead: `vex join 192.168.1.40`.

### A machine that already runs NixOS

```bash
vex join 192.168.1.40 --keep
```

No wipe. vex puts the machine's new host key in place and switches it to
its fleet configuration.

### A Raspberry Pi (3 or 4)

A new Pi has nothing to log in to, so the server builds an SD card image
for it instead.

1. In the dashboard, press `n` and type `pi4` or `pi3` instead of an
   address. Name it, pick a user and kind, and type the name to confirm.
2. The server builds the image. It builds ARM under emulation, so the first
   image takes a while (an hour on a small server). Later ones reuse most
   of that work.
3. Fetch the image and write it to a card. Check the device first:
   `dd` erases whatever you point it at.
   ```bash
   ssh vex@server image kitchen-pi > kitchen-pi.img.zst
   zstd -dc kitchen-pi.img.zst | sudo dd of=/dev/sdX bs=4M conv=fsync status=progress
   ```
4. Put the card in the Pi, plug in **Ethernet**, and power it on. It grows
   its partition to fill the card, joins your tailnet, and reports. The
   join screen ticks to "Reporting, up to date".

The image holds the Pi's host key: keep it to yourself and delete it once
the card is written. The server deletes its own copy once the Pi reports.

## 4. Change machines

Select a machine, then the **Modules** tab (`2`):
- `space` turns a module on or off.
- `e` sets an option, as `option=value`. An empty value goes back to the
  default.

Modules marked `★` are a user's defaults, on every machine they use.
Changing one asks whether to change it for **this machine only** or **all
of that user's machines**.

Each change is a commit to the fleet repo, made as you. The server builds
it, and each affected machine deploys it once its build is ready. Watch it
in the **Activity** panel or with `ssh vex@server log`.

From the command line:

```bash
ssh vex@server add desk syncthing
ssh vex@server set desk syncthing.gui true
ssh vex@server unset desk syncthing.gui
ssh vex@server remove desk syncthing
ssh vex@server add user:ada git      # a user's default, on all their machines
```

For anything no module covers, edit `hosts/<name>/extra.nix` in the fleet
repo and push. The server builds that like any other commit.

## 5. People and access

Press `p` for people. Everyone in the fleet has an entry in `fleet.json`:
their SSH keys, the machines they may change, and the users whose defaults
they may change.

- **Admins** (`hosts: ["*"]`) may change everything: add and remove
  machines and people, apply updates, revert commits, change settings.
- **Everyone else** sees and changes only the machines listed for them.

In the people view: `+` adds someone, `a`/`d` add or remove a key, `m`
picks their machines, `A` makes them an admin or not, `X` revokes them.
`ssh vex@server whoami` says who you are and what you may change.

## 6. When a deploy goes wrong

| What | Dashboard | Command |
|---|---|---|
| See everything that failed, in full | `E` | `log <machine>` |
| Keep a machine where it is while the fleet moves on | `H` | `hold <machine>` / `release <machine>` |
| Go back to an older deployment (holds it there) | `b` on a History row | `rollback <machine> <commit>` |
| Build the newest commit again (after a network or disk hiccup) | `R` | `retry` |
| Undo a commit for the whole fleet (admins) | `c`, then `R` on it | `revert <commit>` |

## 7. Updates

Nothing changes on your machines until you say so. The server checks for
updates on a schedule (by default every Sunday at 03:00): newer nixpkgs,
newer vex, and the rest of the flake's inputs. It then **builds every
machine against them** before anything deploys. When an update is ready, a
badge says so and the update screen shows what changes on each machine.

Press `u` to open it:
- `U` checks now.
- `d` on a machine shows what changes on it.
- `A` applies the update, `X` drops it.
- `←`/`→` change the schedule, `space` turns an input on or off, `s` saves.

```bash
ssh vex@server updates                 # schedule, and any update waiting
ssh vex@server updates check
ssh vex@server updates apply
ssh vex@server updates set every=week day=sunday at=03:00 then=wait inputs=nixpkgs,vex
```

`every` is `never`, `day`, `week` or `month`. `then=apply` applies what a
check finds without waiting for you.

## 8. Health, reboots and actions

The **Status** tab shows each machine's disks, memory, load, system
generations, and its kernel now and after a reboot. A machine gets `▲`
when:
- a disk or its memory is too full;
- it keeps too many generations;
- it is behind the fleet for days;
- it hasn't reported for a while: an hour for servers, three days for
  laptops and desktops, which sleep and travel.

`W` sets these limits (admins).

**Actions** (`A`) run on the machine itself:
- reboot;
- restart one of its services (failed ones are listed first);
- clean up the Nix store, keeping N generations;
- deploy now.

`B` is a shortcut for reboot. Rebooting the server the dashboard runs on
asks you to type its name. A machine picks its actions up with its next
report, within a minute, and runs only actions signed by the server. One
that is asleep runs them when it wakes. The activity feed says when a
rebooted machine is back.

```bash
ssh vex@server action desk restart syncthing
ssh vex@server action desk gc 5
ssh vex@server action desk reboot
ssh vex@server health set disk=85 server=120
```

## 9. Remove a machine

`X` on the machine (type its name), or `ssh vex@server machine remove
<name>` (admins). Its files and secrets leave the repo, the shared secrets
are re-encrypted without its key, and with a Tailscale OAuth client its
Tailscale device is removed too.

To rejoin a wiped machine under the same name, add it again. vex offers to
replace the old one, in one commit.

Without a Tailscale OAuth client, vex can't remove the old Tailscale
device, and it tells you to. Delete it in the Tailscale admin console
(Machines) before the machine comes back. While the old device holds the
name, the machine joins as `<name>-1`, and the fleet can't reach it by name.

## 10. Move the server

Join the new machine first, and wait until it reports. Then:

```bash
vex server move box        # or: ssh vex@server server move box (admins)
```

One commit moves the `server` module to `box`, points every machine's
agent at `box` for reports and its cache, and re-encrypts the server's
secrets (cache key, builder key) so `box` can read them and the old server
can't. The old server builds that commit for every machine. Each machine
deploys it and then reports to `box`. The old server deploys it last, once
the others have it, because until then they still fetch from its cache.
After that, `box` builds and serves everything. vex saves `vex@box` as your
server.

Things to know:
- `box` must be able to build every machine. An x86_64 machine builds ARM
  under emulation; an ARM machine can't build x86_64.
- The name `box` must lead, from the server, to the machine its reports
  come from. vex refuses the move if an old Tailscale device holds the name.
- Held machines (`hold`, `rollback`) block the move. Release them first.
- A machine that is off for more than a day misses the move. The old server
  stops waiting for it. Join it again afterwards.
- The activity feed and history stay on the old server.

## Command reference

Run as `ssh vex@<server> <command>`. With no command, the dashboard opens.

| Command | What it does |
|---|---|
| `status` | every machine you can see, and how it is doing |
| `log [machine]` | the activity feed |
| `whoami` | who you are and what you may change |
| `list [target]` | modules on each machine, or what one could have |
| `add` / `remove <target> <module>` | turn a module on or off |
| `set <target> <module>.<option> <value>` | set an option |
| `unset <target> <module>.<option>` | back to its default |
| `hold <machine> [commit]` / `release <machine>` | keep a machine where it is, or let it go |
| `rollback <machine> <commit>` | back to an older commit, held there |
| `retry` | build the newest commit again |
| `commits` | the fleet's newest commits |
| `revert <commit>` | (admins) a new commit undoing one |
| `updates [check \| apply \| drop \| set …]` | fleet updates |
| `health [set …]` | warning limits |
| `action <machine> reboot \| restart <unit> \| gc [keep] \| deploy` | run on the machine |
| `install-key` | the key a new machine lets in, for the server to install it |
| `image <machine>` | a Raspberry Pi's SD card image |
| `machine remove <name>` | (admins) take a machine out |
| `server move <machine>` | (admins) make another machine the fleet server |

A `<target>` is a machine name, or `user:<name>` for a user's defaults.

## Limits today

- **The fleet repo must be public.** The agent pulls it over HTTPS without
  credentials. `vex setup --private` makes a private repo, but machines
  can't pull it yet.
- **Tailscale, or one network.** The server and machines find each other
  by name: on a tailnet, or (with `--no-tailscale`) on your own network.
- **One server** does the building, caching and hosting. ARM machines (Pis)
  build under emulation on it, which is slow.
- **Raspberry Pis need Ethernet** for their first boot; Wi-Fi isn't set up.
- **macOS machines** can use vex's Home Manager modules but aren't part of
  the fleet: no agent, reports or deploys.
