# Isolation checker

Vex modules should only touch their own `vex.<module>.*` options plus a short, declared list of shared surfaces. This folder checks that.

**Status: v1, report-only.** It lists what each module writes outside its namespace and never fails the build on findings. Enforcement comes once modules ship manifests declaring what they own (`owns`) and contribute to (`contributes`).

```bash
just check-isolation          # Markdown report on stdout
nix eval --impure --json --file checker/direct.nix   # raw JSON
```

In CI the report appears in the `check-isolation` job's summary.

## What it checks

`direct.nix` evaluates the playground `server` host (every Vex NixOS module imported, optional ones included) and the playground `demo` user. Then, for every `.nix` file under `modules/`, it:

1. imports the file and calls it with that host's (or user's) real `config`, `options`, `pkgs` and `inputs`;
2. walks the config it returns, unwrapping `mkIf`, `mkMerge`, `mkOverride` and `mkOrder`, down to option boundaries of the evaluated option tree;
3. reports every option path outside `vex.*` (`outside`), and every one of those set with a priority override such as `mkForce` or `mkDefault`, including overrides nested inside a submodule value (`priorityOutside`).

Every `mkIf` branch is walked whatever its condition, so each module is checked as if fully enabled. Upstream modules a file imports are counted, not inspected.

## Known limits

- **Transitive writes are not seen.** If a module sets `programs.niri.enable`, the polkit, portal and graphics settings nixpkgs' niri module turns on are attributed to nixpkgs, not to the Vex module. Catching those needs a value diff against a baseline host (planned).
- **Namespaces are checked at the `vex.` level only.** A module writing another module's `vex.*` options is not flagged yet; manifests will make this precise.
- A full walk of `options` with `definitionsWithLocations` was tried and rejected: Home Manager's option tree has errors `tryEval` cannot catch.
