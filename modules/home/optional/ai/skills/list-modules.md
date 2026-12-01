---
name: vex-list-modules
description: List all available vex.* modules/options in this Vex repo, and which ones are currently enabled for the user's config. Use when the user asks "what modules do I have" or "what's available" or "what's enabled".
---

# List Vex modules

Vex modules are auto-discovered directory trees, each file defining one or
more `options.vex.*` blocks:

- `modules/system/core/` — always-on NixOS system modules
- `modules/system/services/` — opt-in NixOS services (e.g. `vex.autoUpgrade`)
- `modules/system/desktop/` — opt-in desktop sessions (e.g. `vex.desktop.niri`)
- `modules/system/optional/` — **not** auto-discovered. Heavier modules
  (e.g. `vex.ai`, `vex.media`) exported as `vex.nixosModules.<name>`; a host must add
  them to `externalModules` in its `mkHost` call before their `vex.*`
  options exist. See `modules/system/optional/README.md`.
- `modules/home/core/` — always-on home-manager modules (e.g. `vex.shell`, `vex.git`, `vex.devenv`)
- `modules/home/desktop/` — home-manager side of desktop sessions
- `modules/home/optional/` — **not** auto-discovered. Home side of optional
  modules (e.g. `modules/home/optional/ai/`, this module), exported as
  `vex.homeModules.<name>` for standalone `mkUser`, and pulled in
  automatically on VexOS by the matching `vex.nixosModules.<name>`.

To list what's **available**: grep every `.nix` file under `modules/` for
`options.vex.` and report the option namespace plus its one-line
description.

To list what's **enabled** for the current user: read their config file
(e.g. `users/<name>/default.nix`, `hosts/<name>/default.nix`, or in this
repo's own playground, `playground/users/demo/default.nix` and
`playground/hosts/demo/default.nix`) and report which `vex.*` options are
explicitly set, noting that modules under `*/core` are enabled by default
(`enable = true` by default) even if not explicitly set. For optional
modules, also check the host's `mkHost` call in `flake.nix` for
`externalModules = [ vex.nixosModules.<name> ]` — without it the module
isn't loaded at all.
