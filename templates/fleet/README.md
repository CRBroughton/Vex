# My fleet

Every machine in one repo. The fleet server builds each machine on every push and serves the results from a signed binary cache. Every machine (the server included) runs the Vex agent, which pulls this repo and switches to its own configuration. Rollback is `git revert`.

```
hosts/<machine>/vex.json      what the machine runs (modules and their options)
hosts/<machine>/disk.nix      disk layout the install partitions (disko)
hosts/<machine>/hardware.nix  written by `just install`
hosts/<machine>/extra.nix     hand-written Nix: bootloader, network, secrets, anything else
hosts/<machine>/host-key.pub  the machine's SSH host key (public half)
users/<name>/vex.json         your Home Manager modules, on every machine you're on
users/<name>/common.nix       your system account
secrets/admins.nix            your SSH public key(s): admins can decrypt everything
secrets/secrets.nix           who can decrypt what; worked out from hosts/, no editing needed
secrets/hosts/<machine>.age   the machine's private host key, for admins only
secrets/*.age                 the cache signing key, the Tailscale auth key
```

## Host keys

Secrets are encrypted to each machine's SSH host key, so the key has to exist before the machine does. `just new-host <machine>` generates it once: the public half goes in `hosts/<machine>/host-key.pub` (which makes the machine a recipient of the secrets it needs), the private half is encrypted for admins into `secrets/hosts/<machine>.age`. `just install` decrypts it into a temporary directory, hands it to nixos-anywhere, and deletes it, so the machine can decrypt its secrets on first boot. Reinstalling reuses the same key; nothing needs re-encrypting.

## Set up

Needs `nix`, `just` and `ssh-keygen` on your machine, and root SSH (by key) to each target running any Linux.

1. **Repo.** Push this directory to a git repo and replace `https://github.com/YOU/fleet.git` in every `hosts/*/vex.json`. For a private repo, also give each machine a read-only deploy key (`agent.auth.sshDeployKeyFile`, and `server.builder.sshDeployKeyFile` on the server) and use the `git@` URL.
2. **You.** Put your SSH public key in `secrets/admins.nix`. Rename `users/me` to your user name, and `"me"` in each host's `users`.
3. **Each machine's config.** Copy a host directory per machine (the directory name is the host name) and edit its `vex.json`. Then:
   ```bash
   just probe root@<address>   # read-only: boot mode, disks, network
   ```
   Set the disk in `disk.nix` (BIOS machines need the EF02 partition and GRUB, see the comment there) and, if `probe` printed a static network block, paste it into `extra.nix`.
4. **Host keys and secrets.**
   ```bash
   just new-host server        # once per machine
   just new-host desktop
   just tailscale-key          # paste a reusable, pre-approved auth key
   just cache-key              # prints the cache's public key
   ```
   Put the printed key in `agent.cache.publicKey` of every machine except the server. `just check`, commit, push.
5. **Install the server first**, then each other machine. This **wipes the disk**:
   ```bash
   just install server root@<address>
   git add hosts/server/hardware.nix && git commit -m "add server hardware config" && git push
   ```
   The server joins the tailnet, starts the cache, and from then on builds every machine on each push. Every machine then follows the repo on its own.

To add a machine later: copy a host directory, `just new-host <machine>`, add it to `flake.nix`, then step 5. To retire one, delete its directory and `secrets/hosts/<machine>.age`, then `just rekey`.

For a machine that already runs NixOS and shouldn't be wiped: `just new-host <machine>`, put the key on it (`just _host-files <machine> keys && scp keys/etc/ssh/ssh_host_ed25519_key* root@<address>:/etc/ssh/ && rm -rf keys`), then `just deploy <machine> you@<address>`.

## Day to day

- **Change something:** edit, commit, push. The server builds within a minute; each machine pulls and switches (it fetches from the cache, so it builds nothing itself).
- **Roll back:** `just rollback` (`git revert HEAD` + push). Machines switch back to the previous configuration, already in the cache.
- **Kernel or bootloader changes:** set `"operation": "boot"` in a machine's `agent` options to apply on next reboot instead of switching live.
- **Status:** on any machine, `comin status`; on the server, `systemctl status vex-build-fleet` and `journalctl -u vex-build-fleet`.

Options for every module are in its `manifest.json` in the [Vex repo](https://github.com/CRBroughton/vex/tree/master/modules).
