# List available commands
default:
    @just --list

# Build the test VM (via the playground, a real external consumer of vex)
build-vm:
    cd playground && nix build '.#nixosConfigurations.vm.config.system.build.vm'

# Run the test VM
run-vm:
    cd playground && ./result/bin/run-vm-vm

# Build and run the test VM
vm:
    just build-vm
    just run-vm

# Build a specific host VM in the playground
vm-host host:
    cd playground && nix build ".#nixosConfigurations.{{host}}.config.system.build.vm"
    cd playground && ./result/bin/run-{{host}}-vm

# Build a bootable Vex ISO (boots into the config directly, installs nothing)
build-iso:
    cd playground && nix build '.#nixosConfigurations.iso.config.system.build.isoImage'

# Boot the built ISO in a local QEMU VM, to test it before flashing to USB
run-iso:
    qemu-system-x86_64 -m 4096 -enable-kvm -cdrom playground/result/iso/vex.iso

# Flash the built ISO to a USB device (DESTRUCTIVE - erases the target device)
install-iso device:
    #!/usr/bin/env bash
    set -euo pipefail
    echo "WARNING: this will permanently erase all data on {{device}}."
    read -rp "Type the device path again to confirm: " confirm
    if [ "$confirm" != "{{device}}" ]; then
        echo "Confirmation mismatch, aborting."
        exit 1
    fi
    sudo dd if=playground/result/iso/vex.iso of="{{device}}" bs=4M status=progress conv=fsync

# Check flake for errors
check:
    nix flake check -L

# Vet, test and build the Go CLI (the Nix build runs the tests too)
test-cli:
    cd cli && nix shell nixpkgs#go --command go vet ./...
    cd cli && nix shell nixpkgs#go --command go test ./...
    nix build .#vex --no-link
    VEX=$(nix build .#vex --no-link --print-out-paths) && "$VEX/bin/vex" check templates/fleet && "$VEX/bin/vex" check playground

# Build what a GitHub release holds: the one-file vex, and install.sh
test-release:
    nix shell nixpkgs#shellcheck --command shellcheck install.sh
    nix build .#release --out-link result-release
    cd result-release && sha256sum -c SHA256SUMS

# Build the Vex Home activation package (proves mkUser evaluates/builds)
test-home:
    cd playground && nix build '.#homeConfigurations.demo.activationPackage'

# Build the Vex Home activation package for macOS (proves mkUser evaluates/builds on Darwin)
test-home-darwin:
    cd playground && nix build '.#homeConfigurations.demo-darwin.activationPackage'

# Build the VexOS system, evaluation only (proves mkHost evaluates, with no import-from-derivation)
test-os:
    cd playground && nix build '.#nixosConfigurations.demo.config.system.build.toplevel' --dry-run --option allow-import-from-derivation false

# Build the fleet server host, evaluation only (proves vex.server and vex.agent evaluate)
test-os-server:
    cd playground && nix build '.#nixosConfigurations.server.config.system.build.toplevel' --dry-run --option allow-import-from-derivation false

# Switch every module on and check it sets what it says (evaluation only)
test-modules:
    #!/usr/bin/env bash
    set -euo pipefail
    failed=$(nix eval --impure --json --file tests/modules.nix)
    [ "$failed" = "[]" ] || { echo "failed: $failed"; exit 1; }
    echo "modules: all checks pass"

# Evaluate the data-driven playground host and the data-driven macOS user (no IFD)
test-data:
    cd playground && nix build '.#nixosConfigurations.data-demo.config.system.build.toplevel' --dry-run --option allow-import-from-derivation false
    cd playground && nix eval --raw '.#homeConfigurations.ada-mac.activationPackage.drvPath' --option allow-import-from-derivation false



# Regression test for the fleet builder script (fixture fleet, local bare repo)
test-builder:
    nix shell nixpkgs#jq --command tests/build-fleet.sh
# VM tests: fleet cache (substitution, signatures, firewall) and fleet hub (signed reports, events) (need KVM; also run by `check`)
test-vm:
    nix build .#checks.x86_64-linux.fleet-cache .#checks.x86_64-linux.fleet-hub -L
# Run the fleet template as a user would: host keys, secret recipients, both machines build
test-fleet-template:
    nix shell nixpkgs#jq nixpkgs#just --command tests/fleet-template.sh

# Report writes each module makes outside its vex.* namespace (report-only, see checker/)
check-isolation:
    nix shell nixpkgs#jq --command checker/report.sh

# Regenerate each module manifest's `options` block from its Nix option declarations
manifests:
    nix shell nixpkgs#jq nixpkgs#check-jsonschema --command checker/manifests.sh --write

# Fail if any manifest is stale or does not match schema/manifest.schema.json (CI-safe)
check-manifests:
    nix shell nixpkgs#jq nixpkgs#check-jsonschema --command checker/manifests.sh

# Format all Nix and Go files
fmt:
    nix shell nixpkgs#nixfmt --command find . -name '*.nix' -exec nixfmt {} +
    nix shell nixpkgs#go --command gofmt -w cli

# Lint all Nix files, auto-fixing what statix can
lint:
    nix shell nixpkgs#statix --command statix fix .

# Find and remove dead Nix code
dead:
    nix shell nixpkgs#deadnix --command deadnix --edit .

# Verify formatting without writing changes (CI-safe)
fmt-check:
    nix shell nixpkgs#nixfmt --command find . -name '*.nix' -exec nixfmt --check {} +
    test -z "$(nix shell nixpkgs#go --command gofmt -l cli)"

# Verify lint without writing changes (CI-safe)
lint-check:
    nix shell nixpkgs#statix --command statix check .

# Verify no dead code without writing changes (CI-safe)
dead-check:
    nix shell nixpkgs#deadnix --command deadnix --fail .

# Run all checks, auto-fixing along the way (local use)
ci:
    just fmt
    just lint
    just dead
    just check
    just check-manifests
    just test-home
    just test-os
    just test-os-server
    just test-data
    just test-cli
    just test-fleet-template
    just test-builder
    just test-home-darwin

# Run all checks without modifying files (use in CI pipelines)
ci-check:
    just fmt-check
    just lint-check
    just dead-check
    just check
    just check-manifests
    just test-home
    just test-os
    just test-os-server
    just test-data
    just test-cli
    just test-fleet-template
    just test-builder
    just test-home-darwin

# Update flake inputs
update:
    nix flake update

# Show flake outputs
show:
    nix flake show