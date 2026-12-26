---
name: vex-list-modules
description: List all available vex.* modules/options in this Vex repo, and which ones are currently enabled for the user's config. Use when the user asks "what modules do I have" or "what's available" or "what's enabled".
---

# List Vex modules

Vex modules are one directory each under `modules/`:

- `modules/<name>/manifest.json` — name, description, `platforms`
  (`linux`, `darwin` or full systems) and `optional`
- `modules/<name>/nixos.nix` (or `nixos/`) — the NixOS half, if any
- `modules/<name>/home.nix` (or `home/`) — the home-manager half, if any

Modules not marked `"optional": true` are auto-imported (on macOS, only
those whose `platforms` include `darwin`). Optional ones (e.g. `vex.ai`,
`vex.media`, `vex.server`, `vex.agent`) are exported as
`vex.nixosModules.<name>` / `vex.homeModules.<name>`; a host must add them
to `externalModules` in its `mkHost` call before their `vex.*` options
exist. See `modules/README.md`.

To list what's **available**: grep every `.nix` file under `modules/` for
`options.vex.` and report the option namespace plus its one-line
description.

To list what's **enabled** for the current user: read their config file
(e.g. `users/<name>/default.nix`, `hosts/<name>/default.nix`, or in this
repo's own playground, `playground/users/demo/default.nix` and
`playground/hosts/demo/default.nix`) and report which `vex.*` options are
explicitly set, noting that some modules (e.g. `vex.shell`, `vex.git`) are enabled by default
(`enable = true` by default) even if not explicitly set. For optional
modules, also check the host's `mkHost` call in `flake.nix` for
`externalModules = [ vex.nixosModules.<name> ]` — without it the module
isn't loaded at all.
