# vex CLI

The `vex` command, in Go (standard library only for now).

```
cli/
├── cmd/vex/            # entry point and argument handling
└── internal/
    ├── scaffold/       # `vex new`: copy a template, tailor its devenv.nix
    ├── jsonx/          # JSON that keeps key order, so edits don't reformat a vex.json
    ├── schema/         # the JSON Schema subset Vex's schemas and manifests use
    ├── catalog/        # module manifests (mirrors lib/modules.nix)
    └── fleet/          # a fleet repo's hosts/ and users/ data: load, check
```

| Command | Does |
|---|---|
| `vex new <template> [dir]` | Copies `templates/<template>` into `dir` (default `.`), asks about Postgres, Redis and pre-commit hooks, and edits `devenv.nix` to match. |
| `vex check [dir]` | Checks every `hosts/*/vex.json` and `users/*/vex.json` of the fleet repo in `dir` (default `.`): file shape (`schema/`), unknown or misplaced modules, platforms, and each module's options against its manifest, with "did you mean" hints. No Nix evaluation, so it takes milliseconds. |

The Nix package (`default.nix`, exposed as `packages.vex` and `packages.default`) bakes the store paths of `templates/`, `modules/` and `schema/` into the binary with `-ldflags -X`, so it works offline and checks against the module manifests of the Vex version it was built from. A fleet repo runs the version its `flake.lock` pins: `nix run --inputs-from . vex -- check`.

## Development

```bash
just test-cli                                     # go vet, go test, nix build .#vex, vex check on the fleet template and playground
cd cli && VEX_TEMPLATES=../templates go run ./cmd/vex new go /tmp/demo
cd cli && VEX_MODULES=../modules VEX_SCHEMA=../schema go run ./cmd/vex check ../templates/fleet
```

`VEX_TEMPLATES`, `VEX_MODULES` and `VEX_SCHEMA` override the baked-in paths. Prompts are shown only when stdin is a terminal, so answers can be piped: `printf 'y\nn\n\n' | vex new go ./app`.

If a dependency is added, set `vendorHash` in `default.nix` (build once with `lib.fakeHash` and copy the hash Nix reports).
