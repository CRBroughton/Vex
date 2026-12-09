---
name: vex-modules
description: List the modules a Vex fleet's machines can have, and walk the user through turning one on, secrets included. Use when the user asks what Vex modules exist, what a machine runs, or wants to add or set up a module (calendar, backups, syncthing, …) on a fleet machine.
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
