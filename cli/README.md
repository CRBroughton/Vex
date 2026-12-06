# vex CLI

The `vex` command, in Go (standard library only for now).

```
cli/
├── cmd/vex/            # entry point and argument handling
└── internal/scaffold/  # `vex new`: copy a template, tailor its devenv.nix
```

| Command | Does |
|---|---|
| `vex new <template> [dir]` | Copies `templates/<template>` into `dir` (default `.`), asks about Postgres, Redis and pre-commit hooks, and edits `devenv.nix` to match. |

The Nix package (`default.nix`, exposed as `packages.vex` and `packages.default`) bakes the store path of `templates/` into the binary with `-ldflags -X main.templatesDir=…`, so `vex new` works offline.

## Development

```bash
just test-cli                                     # go vet, go test, nix build .#vex
cd cli && VEX_TEMPLATES=../templates go run ./cmd/vex new go /tmp/demo
```

`VEX_TEMPLATES` overrides the baked-in templates path. Prompts are shown only when stdin is a terminal, so answers can be piped: `printf 'y\nn\n\n' | vex new go ./app`.

If a dependency is added, set `vendorHash` in `default.nix` (build once with `lib.fakeHash` and copy the hash Nix reports).
