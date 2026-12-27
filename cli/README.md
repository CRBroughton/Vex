# vex CLI

The `vex` command, in Go.

```
cli/
├── cmd/vex/            # entry point and argument handling
└── internal/
    ├── scaffold/       # `vex new`: copy a template, tailor its devenv.nix
    ├── jsonx/          # JSON that keeps key order, so edits don't reformat a vex.json
    ├── schema/         # the JSON Schema subset Vex's schemas and manifests use
    ├── catalog/        # module manifests (mirrors lib/modules.nix)
    ├── fleet/          # a fleet repo's hosts/ and users/ data: load, check, edit, publish
    ├── status/         # a machine's report: collected from comin and systemd, signed with its host key
    ├── hub/            # the server's hub: accepts reports, activity feed, the only writer to the repo
    ├── onboard/        # vex setup and join: keys, age secrets, the probe, a new machine's files, Tailscale keys
    ├── access/         # fleet.json: who may ssh vex@server, and what they may see and change
    ├── fleetview/      # one state per host from reports, builder and repo (status, dashboard)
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
| `vex install` | Installs NixOS with Vex on the computer it runs on, from the NixOS installer: one machine, no fleet. Its repo (`~/vex`) has one host, so there `add`, `set`, `unset`, `rm`, `ls`, `inspect` and `apply` need no target. [`install.sh`](../install.sh) runs it from a one-file vex that each merge to master releases (`release.nix`, `cmd/vex/standalone.go`). Code: `cmd/vex/install.go`, `cmd/vex/solo.go`, `internal/onboard/solo.go`. |
| `vex setup <address>`, `vex join <address>` | Start a fleet (its GitHub repo, keys, secrets, and the server at `<address>`, installed with nixos-anywhere), then add each machine to it: probed, its files, host key and secrets written by the server (`ssh vex@server machine new`, admins only), installed, and watched until its first report. Code: `cmd/vex/setup.go`, `cmd/vex/join.go`, `internal/onboard` (keys, age encryption to `secrets.nix` recipients, the probe, machine files, Tailscale keys), `internal/hub/machine.go`. |
| `vex report`, `vex hub`, `vex keys`, `vex serve` | The fleet services the NixOS modules run: a machine's reporter, the server's hub, sshd's key lookup, and the `ssh vex@server` session (see [modules/README.md](../modules/README.md#fleet-server-vexserver--vexos-only)). |

Edits keep the file's key order and layout, and are refused (the file untouched) if they would add a problem `vex check` reports. Removing `agent` from a host is always refused: it is how the machine deploys, so it could never receive the change that turns it back on (to retire a machine, edit its `vex.json` by hand). They only edit by default; `--commit` commits the one file with a one-line message (`✨ feat: add git to desktop`), `--push` also pushes. `--dir=<fleet>` points at a fleet repo elsewhere. The server uses the same edits through `fleet.Publish`, which syncs, edits, commits and pushes, and redoes the edit when someone else pushed first.

`ssh -t vex@server` opens the fleet dashboard (`internal/tui`), in the style of lazygit: hosts down the left coloured by state (a spinner while one evaluates, builds, switches or waits for the server), the selected host's Status, Modules, Log and History tabs on the right, and the fleet's activity along the bottom. The Modules tab lists everything the machine could run: `●` on for this machine, `★` on through its user's defaults, `✦` a default this machine changes (its options in cyan), `○` off. `space` turns a module on or off, after asking (a module with required options asks for them as `key=value`, quoted when a value has spaces); for a default, or a personal module being turned on, it asks whether for this machine only (`"neovim": false` in the host file, or the module listed there) or all of that user's machines (their `users/<name>/vex.json`). `e` sets an option, with the same question for a default. `agent` is not listed. Changes go through the hub as the person signed in, as `ssh vex@server add …` does, and only to hosts and users `fleet.json` lets them edit; `?` lists the keys.

The Nix package (`default.nix`, exposed as `packages.vex` and `packages.default`) bakes the store paths of `templates/`, `modules/` and `schema/` into the binary with `-ldflags -X`, so it works offline and checks against the module manifests of the Vex version it was built from. A fleet repo runs the version its `flake.lock` pins: `nix run --inputs-from . vex -- check`.

## Development

```bash
just test-cli                                     # go vet, go test, nix build .#vex, vex check on the fleet template and playground
cd cli && VEX_TEMPLATES=../templates go run ./cmd/vex new go /tmp/demo
cd cli && VEX_MODULES=../modules VEX_SCHEMA=../schema go run ./cmd/vex check ../templates/fleet
```

`VEX_TEMPLATES`, `VEX_MODULES` and `VEX_SCHEMA` override the baked-in paths. Prompts are shown only when stdin is a terminal, so answers can be piped: `printf 'y\nn\n\n' | vex new go ./app`.

After changing `go.mod`, update `vendorHash` in `default.nix` (set `lib.fakeHash`, build, copy the hash Nix reports).
