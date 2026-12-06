# My fleet

Every machine in one repo. The fleet server builds each machine on every push and serves the results from a signed binary cache. Every machine (the server included) runs the Vex agent, which pulls this repo and switches to its own configuration. Rollback is `git revert`.

```
hosts/<machine>/vex.json     what the machine runs (modules and their options)
hosts/<machine>/hardware.nix from nixos-generate-config
hosts/<machine>/extra.nix    hand-written Nix: bootloader, secrets, anything else
users/<name>/vex.json        your Home Manager modules, on every machine you're on
users/<name>/common.nix      your system account
secrets/                     agenix-encrypted secrets
```

## Set up

1. **Repo.** Push this directory to a git repo; replace `https://github.com/YOU/fleet.git` in every `hosts/*/vex.json`. For a private repo, also give each machine a read-only deploy key (`agent.auth.sshDeployKeyFile`, and `server.builder.sshDeployKeyFile` on the server) and use the `git@` URL.
2. **You.** Rename `users/me` to your user name, and `"me"` in each host's `users`. Put your SSH public key in `users/<name>/common.nix` and `secrets/secrets.nix`.
3. **Install NixOS** on each machine (any installer). On each, copy `nixos-generate-config --show-hardware-config` into `hosts/<machine>/hardware.nix`, and add its host key (`ssh-keyscan -t ed25519 <machine>`) to `secrets/secrets.nix`.
4. **Secrets.**
   ```bash
   just tailscale-key   # paste a reusable, pre-approved auth key
   just cache-key       # prints the cache's public key
   ```
   Put the printed key in `agent.cache.publicKey` of every machine except the server.
5. **Server first.** `just check`, commit, push, then `just install server you@<server-address>` (any user with sudo on the fresh install). It joins the tailnet, starts the cache, and builds every machine from now on.
6. **Each other machine.** `just install <machine> you@<address>`. Then it follows the repo on its own.

To add a machine later: copy a host directory, edit `vex.json`, add it to `flake.nix` and `secrets/secrets.nix`, then repeat step 6.

## Day to day

- **Change something:** edit, commit, push. The server builds within a minute; each machine pulls and switches (it fetches from the cache, so it builds nothing itself).
- **Roll back:** `just rollback` (`git revert HEAD` + push). Machines switch back to the previous configuration, already in the cache.
- **Kernel or bootloader changes:** set `"operation": "boot"` in a machine's `agent` options to apply on next reboot instead of switching live.
- **Status:** on any machine, `comin status`; on the server, `systemctl status vex-build-fleet` and `journalctl -u vex-build-fleet`.

Options for every module are in its `manifest.json` in the [Vex repo](https://github.com/CRBroughton/vex/tree/master/modules).
