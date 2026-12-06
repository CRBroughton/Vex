# Admin identity for decrypting (default: ~/.ssh/id_ed25519 or id_rsa).
identity := env("AGENIX_IDENTITY", "")
agenix := "nix run github:ryantm/agenix -- " + if identity == "" { "" } else { "-i " + identity }

# List recipes
default:
    @just --list

# Public half: hosts/NAME/host-key.pub. Private half: secrets/hosts/NAME.age
# (admins only). Re-encrypts every secret so NAME can read its own.
# Create the host key for hosts/NAME (once, before install)
new-host NAME:
    #!/usr/bin/env bash
    set -euo pipefail
    [ -f hosts/{{ NAME }}/vex.json ] || { echo "hosts/{{ NAME }}/vex.json not found: copy an existing host directory first" >&2; exit 1; }
    [ ! -e hosts/{{ NAME }}/host-key.pub ] || { echo "hosts/{{ NAME }} already has a host key" >&2; exit 1; }
    tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
    ssh-keygen -q -t ed25519 -N "" -C "root@{{ NAME }}" -f "$tmp/key"
    cut -d' ' -f1,2 "$tmp/key.pub" > hosts/{{ NAME }}/host-key.pub
    mkdir -p secrets/hosts
    (cd secrets && {{ agenix }} -e hosts/{{ NAME }}.age < "$tmp/key")
    (cd secrets && {{ agenix }} -r)
    echo "{{ NAME }}: host key ready; commit hosts/{{ NAME }}/host-key.pub and secrets/"

# Show what a machine needs in its config: network, boot mode, disks (read-only)
probe TARGET:
    ssh {{ TARGET }} bash -s < scripts/probe.sh

# Partitions per hosts/NAME/disk.nix, writes hosts/NAME/hardware.nix, and puts
# the host key in place so the machine can decrypt its secrets on first boot.
# Install NixOS on TARGET (root@address) over SSH; WIPES its disk
install NAME TARGET:
    #!/usr/bin/env bash
    set -euo pipefail
    [ -f secrets/hosts/{{ NAME }}.age ] || { echo "no host key for {{ NAME }}: run 'just new-host {{ NAME }}' first" >&2; exit 1; }
    tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
    {{ just_executable() }} _host-files {{ NAME }} "$tmp"
    nix run github:nix-community/nixos-anywhere -- \
      --flake .#{{ NAME }} \
      --extra-files "$tmp" \
      --generate-hardware-config nixos-generate-config hosts/{{ NAME }}/hardware.nix \
      --build-on remote \
      {{ TARGET }}
    # The machine's key is known in advance: trust it, not whatever answers.
    host="{{ TARGET }}"; host="${host#*@}"
    ssh-keygen -R "$host" >/dev/null 2>&1 || true
    echo "$host $(cat hosts/{{ NAME }}/host-key.pub)" >> ~/.ssh/known_hosts
    echo "{{ NAME }} installed. Commit hosts/{{ NAME }}/hardware.nix and push."

# Decrypt NAME's host key into DIR/etc/ssh, as nixos-anywhere --extra-files expects
_host-files NAME DIR:
    #!/usr/bin/env bash
    set -euo pipefail
    umask 077
    mkdir -p "{{ DIR }}/etc/ssh"
    (cd secrets && {{ agenix }} -d hosts/{{ NAME }}.age) > "{{ DIR }}/etc/ssh/ssh_host_ed25519_key"
    cp hosts/{{ NAME }}/host-key.pub "{{ DIR }}/etc/ssh/ssh_host_ed25519_key.pub"
    chmod 644 "{{ DIR }}/etc/ssh/ssh_host_ed25519_key.pub"
    # Refuse a key that doesn't match the public half.
    [ "$(ssh-keygen -y -f "{{ DIR }}/etc/ssh/ssh_host_ed25519_key" | cut -d' ' -f1,2)" = "$(cat hosts/{{ NAME }}/host-key.pub)" ] \
      || { echo "secrets/hosts/{{ NAME }}.age does not match hosts/{{ NAME }}/host-key.pub" >&2; exit 1; }

# Deploy to a machine that already runs NixOS, without wiping (TARGET: a sudo user)
deploy NAME TARGET:
    nix run nixpkgs#nixos-rebuild -- switch --flake .#{{ NAME }} --target-host {{ TARGET }} --ask-sudo-password

# Generate the cache signing key: encrypts the secret, prints the public key
cache-key:
    #!/usr/bin/env bash
    set -euo pipefail
    tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
    nix-store --generate-binary-cache-key fleet-cache-1 "$tmp/secret" "$tmp/public"
    (cd secrets && {{ agenix }} -e cache-key.age < "$tmp/secret")
    echo "Public key (put it in each machine's agent.cache.publicKey):"
    cat "$tmp/public"; echo

# Lets the server's builder push built/<host> branches (vex.agent.waitForBuild):
# an SSH key, encrypted for servers, added to the repo as a write deploy key.
# Create the builder's deploy key for REPO (owner/name on GitHub)
builder-key REPO:
    #!/usr/bin/env bash
    set -euo pipefail
    tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
    ssh-keygen -q -t ed25519 -N "" -C "vex-builder@{{ REPO }}" -f "$tmp/key"
    (cd secrets && {{ agenix }} -e builder-key.age < "$tmp/key")
    if command -v gh >/dev/null; then
      gh repo deploy-key add "$tmp/key.pub" --repo {{ REPO }} --title vex-builder --allow-write
      echo "Added a write deploy key to {{ REPO }}."
    else
      echo "Add this as a deploy key WITH write access (GitHub: Settings > Deploy keys):"
      cat "$tmp/key.pub"
    fi

# fleet.json, read by the server at every login: a change applies once pushed.
# Let NAME `ssh vex@server` (dashboard and edits): KEY is a public key or .pub file, HOSTS "*" (admin) or e.g. "desktop,laptop"
person NAME KEY HOSTS="*":
    #!/usr/bin/env bash
    set -euo pipefail
    key="{{ KEY }}"
    [ -f "$key" ] && key=$(cat "$key")
    nix shell nixpkgs#jq --command jq --arg n "{{ NAME }}" --arg k "$key" --arg h "{{ HOSTS }}" \
      '.people[$n] = {keys: (((.people[$n].keys // []) + [$k]) | unique), hosts: ($h | split(","))}' \
      fleet.json >fleet.json.tmp && mv fleet.json.tmp fleet.json
    echo "{{ NAME }} may use ssh vex@server; commit and push fleet.json"

# Store a Tailscale auth key (reusable, pre-approved; from the admin console)
tailscale-key:
    #!/usr/bin/env bash
    set -euo pipefail
    read -rsp "Tailscale auth key: " key; echo
    (cd secrets && printf '%s' "$key" | {{ agenix }} -e tailscale-key.age)

# Re-encrypt every secret (after changing admins.nix or removing a host)
rekey:
    cd secrets && {{ agenix }} -r

# Check every vex.json against the modules (seconds, with hints), then evaluate every machine
check:
    nix run --inputs-from . vex -- check
    nix flake check

# Undo the last commit and deploy that (every agent follows within a minute)
rollback:
    git revert --no-edit HEAD
    git push
