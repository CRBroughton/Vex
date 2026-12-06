agenix := "nix run github:ryantm/agenix --"

# List recipes
default:
    @just --list

# Generate the cache signing key: encrypts the secret, prints the public key
cache-key:
    #!/usr/bin/env bash
    set -euo pipefail
    tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
    nix-store --generate-binary-cache-key fleet-cache-1 "$tmp/secret" "$tmp/public"
    cd secrets && {{ agenix }} -e cache-key.age < "$tmp/secret"
    echo "Public key (put it in each machine's agent.cache.publicKey):"
    cat "$tmp/public"; echo

# Store a Tailscale auth key (reusable, pre-approved; from the admin console)
tailscale-key:
    #!/usr/bin/env bash
    set -euo pipefail
    read -rsp "Tailscale auth key: " key; echo
    cd secrets && printf '%s' "$key" | {{ agenix }} -e tailscale-key.age

# Re-encrypt every secret after editing secrets/secrets.nix (e.g. a new host key)
rekey:
    cd secrets && {{ agenix }} -r

# Evaluate every machine
check:
    nix flake check

# First deploy of HOST to a fresh NixOS install at TARGET (a sudo user: you@address)
install HOST TARGET:
    nix run nixpkgs#nixos-rebuild -- switch --flake .#{{ HOST }} --target-host {{ TARGET }} --ask-sudo-password

# Undo the last commit and deploy that (every agent follows within a minute)
rollback:
    git revert --no-edit HEAD
    git push
