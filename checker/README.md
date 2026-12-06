# Isolation checker

Vex modules should only touch their own `vex.<module>.*` options, the raw options their manifest says they `owns`, and the contribution points they say they `contributes` to. This folder checks that.

**Status: report-only.** It never fails the build on findings (only on an evaluation error). Enforcement comes later.

```bash
just check-isolation        # Markdown report on stdout
nix eval --impure --json --file checker/direct.nix   # raw JSON
just check-manifests        # manifests in sync with Nix and valid (this one does fail CI)
just manifests              # regenerate manifest `options` blocks
```

In CI the report appears in the `check-isolation` job's summary.

## Files

| File | Does |
|---|---|
| `eval.nix` | One host and one user with every Vex module imported, optional ones too (playground `server` host, `demo` user). Shared by the others. |
| `direct.nix` | Lists what each module file writes and compares it with its manifest. |
| `report.sh` | Turns `direct.nix`'s JSON into the Markdown report. |
| `manifest-options.nix` | Generates each manifest's `options` block (JSON Schema) from the Nix option declarations. |
| `manifests.sh` | Writes (`--write`) or checks those blocks, and validates manifests against `schema/manifest.schema.json`. |

## What it checks

For every `.nix` file under `modules/`, `direct.nix`:

1. imports the file and calls it with the evaluated host's (or user's) real `config`, `options`, `pkgs` and `inputs`;
2. walks the config it returns, unwrapping `mkIf`, `mkMerge`, `mkOverride` and `mkOrder`, down to option boundaries of the evaluated option tree; for keyed options (`systemd.services`, `home.file`, …) it records each key, so a module can own `systemd.services.vex-build-fleet` alone;
3. reports, per file:
   - `undeclared`: writes outside `vex.*` not covered by the manifest's `owns` (package lists, `assertions` and `warnings` are always allowed);
   - `foreign`: writes to another module's `vex.*` options;
   - `undeclaredContrib`: `vex.contrib.<point>` writes whose point is not in `contributes`;
   - `priorityOutside`: writes outside `vex.*` made with `mkForce`, `mkDefault` or another override, including ones nested inside a submodule value.

Across all manifests it reports **ownership conflicts**: two modules whose `owns` patterns overlap.

Every `mkIf` branch is walked whatever its condition, so each module is checked as if fully enabled. Upstream modules a file imports are counted, not inspected.

## Known limits

- **Transitive writes are not seen.** If a module sets `programs.niri.enable`, the polkit, portal and graphics settings nixpkgs' niri module turns on are attributed to nixpkgs, not to the Vex module. Catching those needs a value diff against a baseline host (planned).
- **Platform-specific branches are evaluated on Linux only.** A write made only on Darwin (e.g. `vscode`'s `home.file` app link) is not seen, though it should still be listed in `owns`.
- A full walk of `options` with `definitionsWithLocations` was tried and rejected: Home Manager's option tree has errors `tryEval` cannot catch.
