#!/usr/bin/env bash
# Regression test for modules/server/build-fleet.sh against a fixture fleet
# (a local bare repo stands in for GitHub):
#
#   - a good host builds and, with VEX_PUBLISH, is pushed to built/<host>;
#   - a host that doesn't evaluate is reported and fails the run (exit 1)
#     without blocking the good host, and gets no built/ branch;
#   - a host of another system is skipped;
#   - the same commit is not rebuilt; a new commit moves built/<host>;
#   - a failed publish is retried on the next run;
#   - a flake that doesn't evaluate at all fails the run.
#
# Needs: nix, git, jq. Run from the repo root: just test-builder
set -euo pipefail

script=$PWD/modules/server/build-fleet.sh
tmp=$(mktemp -d)
trap 'chmod -R u+w "$tmp" 2>/dev/null; rm -rf "$tmp"' EXIT

pass() { echo "ok: $*"; }
fail() {
  echo "FAIL: $*" >&2
  exit 1
}

git init -q --bare "$tmp/origin.git"
git clone -q "$tmp/origin.git" "$tmp/work" 2>/dev/null
cd "$tmp/work"
git config user.email test@example.com
git config user.name test

fleet() { # $1: text baked into the good host, so each commit changes its build
  cat >flake.nix <<EOF
{
  outputs = _: let
    host = system: name: {
      pkgs.stdenv.hostPlatform.system = system;
      config.system.build.toplevel = derivation {
        inherit name system;
        builder = "/bin/sh";
        args = [ "-c" "echo $1 > \$out" ];
      };
    };
  in {
    nixosConfigurations = {
      good = host "x86_64-linux" "good";
      arm = host "aarch64-linux" "arm";
      broken = { pkgs = throw "boom"; config = throw "boom"; };
    };
  };
}
EOF
  git add -A
  git commit -qm "$1"
  git push -q origin HEAD:main
}

build() { # runs the builder; prints its vex: lines, then exit=<code>
  local code=0
  VEX_REPO="file://$tmp/${ORIGIN:-origin.git}" VEX_BRANCH=main VEX_STATE_DIR="$tmp/state" \
    VEX_KEEP=2 VEX_SYSTEMS=x86_64-linux VEX_PUBLISH="${PUBLISH-1}" \
    bash "$script" >"$tmp/out" 2>&1 || code=$?
  grep '^vex:' "$tmp/out" || true
  echo "exit=$code"
}
branch() { git -C "$tmp/origin.git" rev-parse --verify --quiet "refs/heads/$1" || true; }

fleet one
rev1=$(git rev-parse HEAD)
out=$(build)
grep -q "exit=1" <<<"$out" || fail "a broken host should fail the run: $out"
grep -q "vex: built good" <<<"$out" || fail "good host not built: $out"
grep -q "vex: skipping arm" <<<"$out" || fail "arm host not skipped: $out"
grep -q "vex: FAILED broken" <<<"$out" || fail "broken host not reported: $out"
pass "good host builds, broken host reported, other systems skipped"

[ "$(branch built/good)" = "$rev1" ] || fail "built/good is not at the built commit"
[ -z "$(branch built/broken)" ] || fail "a host that failed got a built/ branch"
[ -z "$(branch built/arm)" ] || fail "a skipped host got a built/ branch"
pass "only built hosts are published to built/<host>"

out=$(build)
[ "$out" = "exit=0" ] || fail "the same commit was rebuilt: $out"
pass "the same commit is not rebuilt"

fleet two
rev2=$(git rev-parse HEAD)
build >/dev/null
[ "$(branch built/good)" = "$rev2" ] || fail "built/good did not move to the new commit"
pass "a new commit moves built/<host>"

# Publishing fails (remote refuses writes): the commit must be retried.
fleet three
rev3=$(git rev-parse HEAD)
chmod -R a-w "$tmp/origin.git/refs" "$tmp/origin.git/objects"
out=$(build)
grep -q "FAILED to publish built/good" <<<"$out" || fail "publish failure not reported: $out"
chmod -R u+w "$tmp/origin.git"
out=$(build)
grep -q "vex: published built/good" <<<"$out" || fail "failed publish not retried: $out"
[ "$(branch built/good)" = "$rev3" ] || fail "built/good not at the retried commit"
pass "a failed publish is retried on the next run"

# VEX_REPO changes after the clone (seen live: https -> SSH for publishing):
# the builder must fetch from and publish to the new URL.
git clone -q --bare "$tmp/origin.git" "$tmp/moved.git"
git remote set-url origin "$tmp/moved.git"
fleet moved
rev_moved=$(git rev-parse HEAD)
out=$(ORIGIN=moved.git build)
grep -q "vex: published built/good" <<<"$out" || fail "did not publish after VEX_REPO changed: $out"
[ "$(git -C "$tmp/moved.git" rev-parse --verify --quiet refs/heads/built/good)" = "$rev_moved" ] ||
  fail "built/good not published to the new VEX_REPO"
git remote set-url origin "$tmp/origin.git"
git push -q origin HEAD:main
pass "a changed VEX_REPO is followed for fetch and publish"

# Without VEX_PUBLISH nothing is pushed.
fleet four
PUBLISH='' build >/dev/null
[ "$(branch built/good)" = "$rev3" ] || fail "published without VEX_PUBLISH"
pass "nothing is published without VEX_PUBLISH"

echo '{ outputs = _: throw "bad flake"; }' >flake.nix
git commit -qam "broken flake" && git push -q origin HEAD:main
out=$(build)
if ! grep -q "exit=1" <<<"$out" || ! grep -q "the fleet flake does not evaluate" <<<"$out"; then
  fail "a broken flake should fail the run: $out"
fi
pass "a flake that doesn't evaluate fails the run"
