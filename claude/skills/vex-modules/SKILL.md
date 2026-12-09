---
name: vex-modules
description: List the modules Vex has, and walk the user through turning one on, secrets included: on a fleet machine, or on any NixOS machine with no fleet (vex.lib.machine and a vex.json). Use when the user asks what Vex modules exist, what a machine runs, or wants to add or set up a module (calendar, backups, syncthing, …).
---

# Vex modules

A Vex fleet is a git repo of machines (`hosts/<name>/vex.json`) run by a
fleet server. A module is a feature a machine can have: switching one on
is adding it to the machine's `vex.json`. The server builds the change
and the machine deploys it by itself, usually within minutes (a
Raspberry Pi builds under emulation, which takes longer).

## Find the fleet

The server is in `~/.config/vex/config.json` (`"server": "vex@<host>"`),
saved by `vex setup`. If it is not there, ask the user. Check access first:

```bash
ssh vex@<server> whoami      # admins may change everything
ssh vex@<server> status      # every machine, and whether it is up to date
```

## List modules

```bash
ssh vex@<server> list                 # modules on each machine
ssh vex@<server> list <machine>       # everything it could have
```

In `list <machine>`, `●` means on, `★` a user default. Show the user the
list in plain words and ask what they want; don't switch anything on
unasked.

To see a module's options, read its manifest in the vex the fleet is
pinned to. From a clone of the fleet repo:

```bash
vex=$(nix eval --raw --impure --expr '(builtins.getFlake (toString ./.)).inputs.vex.outPath')
jq .options "$vex/modules/<module>/manifest.json"
```

## Turn one on

If there is a guide for the module in `guides/` (listed below), follow it:
those modules need secrets or steps on other devices. Otherwise:

```bash
ssh vex@<server> add <machine> <module> [option=value ...]
ssh vex@<server> set <machine> <module>.<option> <value>
```

Each command is a commit to the fleet repo, as the user. Then wait for
the machine to deploy it: `ssh vex@<server> status` shows
`up to date at <commit>`. Run waits in the background, not as a blocking
loop.

Guides:
- [calendar](guides/calendar.md): Radicale, your own calendars and
  contacts, for GNOME Calendar and phones; a way off Google Calendar.

A module that needs a password, key or token: follow
[guides/secrets.md](guides/secrets.md).

## No fleet: one machine

Any NixOS flake can use vex modules without a fleet: it imports
`(inputs.vex.lib.machine ./vex.json)`, and the `vex` CLI edits that
`vex.json` and rebuilds the machine. Use this when there is no
`~/.config/vex/config.json`, the user says they have no fleet, or their
flake already has a `vex.json` next to it. Run the commands in the
directory holding `vex.json` (or pass `--file=<path>`).

```bash
vex init                      # first time: writes vex.json, prints the flake lines to add
vex ls -a                     # every module this machine could have
vex inspect <module>          # options, current values, defaults, (required)
vex add <module> [option=value ...]
vex set <module> option=value ...
vex ls                        # on: applied, or pending until the next apply
vex apply --dry               # build it, show what changes; switches nothing
vex apply                     # build, show the change, switch (asks for sudo)
```

- After `vex init`, show the user the lines it printed and where they go
  in their `flake.nix`; they edit it, or ask you to.
- Before `vex apply`, run `vex apply --dry` and tell the user what it
  will change. The switch asks for their sudo password: they run
  `vex apply` themselves (`! vex apply` in this session).
- Secrets: no agenix unless their flake already has it (then use it, as
  in a fleet). Otherwise a file only root and the service can read; the
  module's guide says where.
- `agent`, `server`, `desktop` and personal (Home Manager) modules need a
  fleet.

## Rules

- **Never ask for a password, key or token in chat**, and never print
  one. Give the user a command that writes it to a file; encrypt the
  file; delete the plain copy.
- The user may not have tools installed: give commands as
  `nix shell nixpkgs#<package> -c <command>`, with any redirect inside
  `sh -c '…'`.
- Tell the user what each step changes before you commit it, and what
  they do on their own devices (phone, desktop) after.
- After a change, confirm on the machine that it works (the service
  answers), not only that the deploy finished.
