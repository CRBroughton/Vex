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
    ├── fleet/          # a fleet repo's hosts/ and users/ data: load, check, edit, publish
    └── gitrepo/        # the git operations edits need: commit, push, detect a lost race
```

| Command | Does |
|---|---|
| `vex new <template> [dir]` | Copies `templates/<template>` into `dir` (default `.`), asks about Postgres, Redis and pre-commit hooks, and edits `devenv.nix` to match. |
| `vex add <target> <module> [opt=value …]` | Turns a module on for a host, or for a user with `user:<name>`, with optional options (`cache.port=5001`). |
| `vex remove <target> <module>` | Turns it off. |
| `vex set <target> <module>.<option> <value>` / `vex unset …` | Sets an option (the value is JSON if it parses, else text) or returns it to its default. |
| `vex list [target]` | Every host and user with its modules; for one target, every module it could have, marked when on. |
| `vex check [dir]` | Checks every `hosts/*/vex.json` and `users/*/vex.json` of the fleet repo in `dir` (default `.`): file shape (`schema/`), unknown or misplaced modules, platforms, and each module's options against its manifest, with "did you mean" hints. No Nix evaluation, so it takes milliseconds. |

Edits keep the file's key order and layout, and are refused (the file untouched) if they would add a problem `vex check` reports. They only edit by default; `--commit` commits the one file with a one-line message (`✨ feat: add git to desktop`), `--push` also pushes. `--dir=<fleet>` points at a fleet repo elsewhere. The server uses the same edits through `fleet.Publish`, which syncs, edits, commits and pushes, and redoes the edit when someone else pushed first.

The Nix package (`default.nix`, exposed as `packages.vex` and `packages.default`) bakes the store paths of `templates/`, `modules/` and `schema/` into the binary with `-ldflags -X`, so it works offline and checks against the module manifests of the Vex version it was built from. A fleet repo runs the version its `flake.lock` pins: `nix run --inputs-from . vex -- check`.

## Development

```bash
just test-cli                                     # go vet, go test, nix build .#vex, vex check on the fleet template and playground
cd cli && VEX_TEMPLATES=../templates go run ./cmd/vex new go /tmp/demo
cd cli && VEX_MODULES=../modules VEX_SCHEMA=../schema go run ./cmd/vex check ../templates/fleet
```

`VEX_TEMPLATES`, `VEX_MODULES` and `VEX_SCHEMA` override the baked-in paths. Prompts are shown only when stdin is a terminal, so answers can be piped: `printf 'y\nn\n\n' | vex new go ./app`.

If a dependency is added, set `vendorHash` in `default.nix` (build once with `lib.fakeHash` and copy the hash Nix reports).
