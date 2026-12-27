#!/usr/bin/env bash
# Instantiates templates/fleet against this checkout, as a user would, and
# checks the host-key and secrets workflow with a throwaway admin key:
#
#   - `just new-host` writes host-key.pub and an admins-only private key;
#   - secrets.nix gives the cache key to fleet servers only and the
#     Tailscale key to every host, including hosts added later (rekey);
#   - `just _host-files` (what `just install` hands nixos-anywhere)
#     decrypts the right key and refuses a mismatched one;
#   - both machines build (dry run, no IFD).
#
# Needs: nix, just, ssh-keygen. Run from the repo root: just test-fleet-template
set -euo pipefail

repo=$PWD # given to nix with shallow=1: CI checks out one commit only
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

cp -r templates/fleet/. "$tmp/fleet"
cd "$tmp/fleet"
chmod -R u+w .

pass() { echo "ok: $*"; }
fail() {
  echo "FAIL: $*" >&2
  exit 1
}
# Run the template's recipes with the throwaway admin key.
j() { AGENIX_IDENTITY="$tmp/admin" just "$@"; }
agenix() { nix run github:ryantm/agenix -- "$@"; }

ssh-keygen -q -t ed25519 -N "" -C admin -f "$tmp/admin"
printf '[ "%s" ]\n' "$(cut -d' ' -f1,2 "$tmp/admin.pub")" >secrets/admins.nix

# server first, its secrets, then desktop: adding desktop must rekey them.
j new-host server
printf 'tskey-auth-test\n' | (cd secrets && agenix -e tailscale-key.age)
j cache-key >/dev/null
printf 'builder-deploy-key\n' | (cd secrets && agenix -e builder-key.age)
j new-host desktop

for h in server desktop; do
  [ -f "hosts/$h/host-key.pub" ] && [ -f "secrets/hosts/$h.age" ] || fail "$h: host key files missing"
done
pass "new-host wrote host-key.pub and secrets/hosts/<name>.age"

j new-host server 2>/dev/null && fail "new-host overwrote an existing host key"
pass "new-host refuses to replace a host key"

# What `just install` would put on each machine.
for h in server desktop; do j _host-files "$h" "$tmp/files-$h" >/dev/null; done
key() { echo "$tmp/files-$1/etc/ssh/ssh_host_ed25519_key"; }
[ "$(stat -c %a "$(key server)")" = 600 ] || fail "host key is not mode 600"
pass "_host-files extracts a matching, private host key"

can_read() { (cd secrets && agenix -d "$2" -i "$(key "$1")") >/dev/null 2>&1; }
can_read server cache-key.age || fail "server cannot read cache-key"
can_read server builder-key.age || fail "server cannot read builder-key"
can_read desktop builder-key.age && fail "desktop can read builder-key"
can_read desktop cache-key.age && fail "desktop can read cache-key"
can_read desktop tailscale-key.age || fail "desktop (added later) cannot read tailscale-key"
can_read server tailscale-key.age || fail "server cannot read tailscale-key"
can_read server hosts/desktop.age && fail "a host can read another host's key"
pass "recipients: cache-key and builder-key servers only, tailscale-key every host, host keys admins only"

cp hosts/desktop/host-key.pub hosts/server/host-key.pub
j _host-files server "$tmp/bad" 2>/dev/null && fail "_host-files accepted a mismatched key"
pass "_host-files refuses a key that does not match host-key.pub"
cp "$tmp/files-server/etc/ssh/ssh_host_ed25519_key.pub" hosts/server/host-key.pub

git init -q && git add -A
for host in server desktop; do
  nix build ".#nixosConfigurations.$host.config.system.build.toplevel" --dry-run \
    --option allow-import-from-derivation false \
    --override-input vex "git+file://$repo?shallow=1" --no-write-lock-file 2>"$tmp/err" ||
    { cat "$tmp/err" >&2; fail "$host does not build"; }
done
pass "server and desktop build (dry run)"

keys=$(nix eval --json .#nixosConfigurations.server.config.nix.sshServe.keys \
  --override-input vex "git+file://$repo?shallow=1" --no-write-lock-file 2>/dev/null)
[ "$(echo "$keys" | jq length)" = 2 ] || fail "server nix-ssh keys: $keys"
for h in server desktop; do
  echo "$keys" | jq -e --arg k "$(cat hosts/$h/host-key.pub)" 'index($k) != null' >/dev/null || fail "$h may not fetch from the server"
done
pass "every machine's host key may fetch from the server's store (installs)"

for h in server desktop; do
  ssh=$(nix eval --json .#nixosConfigurations.$h.config.services.openssh --apply 'o: { inherit (o) enable; inherit (o.settings) PasswordAuthentication KbdInteractiveAuthentication PermitRootLogin; }' \
    --override-input vex "git+file://$repo?shallow=1" --no-write-lock-file 2>/dev/null)
  [ "$ssh" = '{"KbdInteractiveAuthentication":false,"PasswordAuthentication":false,"PermitRootLogin":"prohibit-password","enable":true}' ] || fail "$h ssh: $ssh"
done
pass "every machine runs ssh with keys only: no passwords, root by key"

# A machine is its directory: no flake.nix edit, and no hardware.nix until
# the install writes one.
mkdir hosts/laptop
jq '.host = "laptop" | del(.modules.server)' hosts/desktop/vex.json > hosts/laptop/vex.json
cp hosts/desktop/disk.nix hosts/desktop/extra.nix hosts/laptop/
git add -A
names=$(nix eval --json .#nixosConfigurations --apply builtins.attrNames \
  --override-input vex "git+file://$repo?shallow=1" --no-write-lock-file 2>/dev/null)
[ "$names" = '["desktop","laptop","server"]' ] || fail "hosts found: $names"
nix eval --raw .#nixosConfigurations.laptop.config.system.build.toplevel.drvPath \
  --override-input vex "git+file://$repo?shallow=1" --no-write-lock-file >/dev/null 2>&1 \
  || fail "a machine with no hardware.nix does not evaluate"
git rm -rqf hosts/laptop
pass "every hosts/*/vex.json is a machine, hardware.nix or not"

# vex check accepts the generated fleet and names a mistake in it.
vex=$(nix build "git+file://$repo?shallow=1#vex" --no-link --print-out-paths 2>/dev/null)
"$vex/bin/vex" check . >/dev/null || fail "vex check rejects the generated fleet"
cp hosts/desktop/vex.json "$tmp/desktop.json"
jq '.modules.agent.waitForBild = true' "$tmp/desktop.json" >hosts/desktop/vex.json
out=$("$vex/bin/vex" check . 2>&1) && fail "vex check accepted a misspelt option"
grep -q 'unknown option "waitForBild" (did you mean "waitForBuild"?)' <<<"$out" || fail "vex check gave no hint: $out"
cp "$tmp/desktop.json" hosts/desktop/vex.json
pass "vex check accepts the fleet and catches a misspelt option"

# The race fix is wired up: the server publishes built/<host>; agents deploy
# what the server names, or with comin follow built/<host>.
ov=(--override-input vex "git+file://$repo?shallow=1" --no-write-lock-file)
[ "$(nix eval --json ".#nixosConfigurations.desktop.config" "${ov[@]}" \
  --apply 'c: [ c.vex.agent.deployer c.services.comin.enable ]' 2>/dev/null)" = '["vex",false]' ] ||
  fail "desktop does not deploy what the server built"
[ "$(nix eval --raw ".#nixosConfigurations.desktop" "${ov[@]}" \
  --apply 's: (builtins.head (s.extendModules { modules = [ { vex.agent.deployer = "comin"; } ]; }).config.services.comin.remotes).branches.main.name' 2>/dev/null)" = built/desktop ] ||
  fail "desktop's agent, deploying with comin, does not follow built/desktop"
[ "$(nix eval --raw ".#nixosConfigurations.server.config.systemd.services.vex-build-fleet.environment.VEX_PUBLISH" "${ov[@]}" 2>/dev/null)" = 1 ] ||
  fail "the server's builder does not publish"
pass "builder publishes built/<host>; agents deploy only what was built for them"

# Every machine reports to the hub on the server; the server runs it.
[ "$(nix eval --raw ".#nixosConfigurations.desktop.config.vex.agent.hubUrl" "${ov[@]}" 2>/dev/null)" = http://server:5001 ] ||
  fail "desktop does not report to the hub"
[ "$(nix eval --json ".#nixosConfigurations.server.config.systemd.services" "${ov[@]}" --apply 's: s ? vex-hub && s ? vex-report' 2>/dev/null)" = true ] ||
  fail "the server does not run the hub and report to it"
pass "machines report to the hub the server runs"

# A machine adjusts its user's defaults: neovim off on the server only, and
# a different git email there; the user's file and the desktop are untouched.
cp hosts/server/vex.json "$tmp/server.json"
jq '.modules.neovim = false | .modules.git = {"userEmail": "ops@example.com"}' "$tmp/server.json" >hosts/server/vex.json
"$vex/bin/vex" check . >/dev/null || fail "vex check rejects machine-level personal modules: $("$vex/bin/vex" check . 2>&1)"
hm() { nix eval --json ".#nixosConfigurations.$1.config.home-manager.users.me.vex" "${ov[@]}" --apply "$2" 2>/dev/null; }
[ "$(hm server 'v: [v.neovim.enable v.git.userName v.git.userEmail]')" = '[false,"Your Name","ops@example.com"]' ] ||
  fail "server: want neovim off and the server's git email over the default, got $(hm server 'v: [v.neovim.enable v.git.userName v.git.userEmail]')"
[ "$(hm desktop 'v: [v.neovim.enable v.git.userEmail]')" = '[true,"you@example.com"]' ] ||
  fail "desktop lost its user's defaults: $(hm desktop 'v: [v.neovim.enable v.git.userEmail]')"
cp "$tmp/server.json" hosts/server/vex.json
pass "a machine turns off and changes its user's defaults for itself only"
