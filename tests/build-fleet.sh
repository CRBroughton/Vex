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
#   - status.json records the run and each host's result and failure log.
#   - pins.json holds a host at an older commit (rollback) and releases it;
#     built/<host> only ever moves forward (comin refuses a hard reset);
#   - VEX_RETRY_FILE builds the same commit again.
#   - VEX_PREVIEW_FILE builds every host at a vex/update commit, publishes
#     nothing, and writes preview.json with each host's result and changes.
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
      # Evaluates, but its build fails.
      bad = host "x86_64-linux" "bad" // {
        config.system.build.toplevel = derivation {
          name = "bad";
          system = "x86_64-linux";
          builder = "/bin/sh";
          args = [ "-c" "echo kaboom >&2; exit 1" ];
        };
      };
    };
  };
}
EOF
  git add -A
  git commit -qm "$1"
  git push -q origin "HEAD:${PUSH_TO:-main}"
}

build() { # runs the builder; prints its vex: lines, then exit=<code>
  local code=0
  VEX_REPO="file://$tmp/${ORIGIN:-origin.git}" VEX_BRANCH=main VEX_STATE_DIR="$tmp/state" \
    VEX_KEEP=2 VEX_SYSTEMS=x86_64-linux VEX_PUBLISH="${PUBLISH-1}" VEX_RETRY_FILE="$tmp/retry" \
    VEX_PREVIEW_FILE="$tmp/preview" \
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

# status.json tells the hub what happened to each host, with the log tail of a failure.
s=$(cat "$tmp/state/status.json")
[ "$(jq -r .main <<<"$s")" = "$rev1" ] || fail "status.json main: $s"
jq -e '.run.running == false and .run.finishedAt != null and .run.rev == $r' --arg r "$rev1" <<<"$s" >/dev/null || fail "status.json run: $s"
[ "$(jq -r .hosts.good.result <<<"$s")" = published ] || fail "status.json good: $s"
[ "$(jq -r .hosts.arm.result <<<"$s")" = skipped ] || fail "status.json arm: $s"
jq -e '.hosts.broken.result == "failed" and (.hosts.broken.log | join("\n") | contains("boom"))' <<<"$s" >/dev/null || fail "status.json broken: $s"
jq -e '.hosts.bad.result == "failed" and (.hosts.bad.log | join("\n") | contains("kaboom"))' <<<"$s" >/dev/null || fail "status.json bad: $s"
grep -q kaboom "$tmp/out" || fail "the failed build's log did not reach the journal"
pass "status.json records the run and each host, with failure logs"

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

# Rollback: good is pinned to rev2. built/good gets a commit with rev2's
# files that comes after what it had, so comin takes it.
fleet five
rev5=$(git rev-parse HEAD)
build >/dev/null
[ "$(branch built/good)" = "$rev5" ] || fail "built/good not at rev5"
echo "{\"good\": {\"rev\": \"$rev2\", \"by\": \"test\"}}" >pins.json
git add pins.json && git commit -qm "pin good" && git push -q origin HEAD:main
out=$(build)
grep -q "vex: published built/good at ${rev2:0:12}" <<<"$out" || fail "good not published at its pin: $out"
c=$(branch built/good)
[ "$(git -C "$tmp/origin.git" rev-parse "$c^{tree}")" = "$(git -C "$tmp/origin.git" rev-parse "$rev2^{tree}")" ] ||
  fail "built/good does not have rev2's files"
git -C "$tmp/origin.git" merge-base --is-ancestor "$rev5" "$c" || fail "built/good went back: comin would refuse it"
[ "$(git -C "$tmp/origin.git" log -1 --format=%s "$c")" = "vex: good runs $rev2" ] || fail "commit message"
s=$(cat "$tmp/state/status.json")
jq -e '.hosts.good.rev == $r and .hosts.good.commit == $c' --arg r "$rev2" --arg c "$c" <<<"$s" >/dev/null || fail "status.json pinned good: $s"
pass "a pinned host is rolled back, and built/<host> still moves forward"

fleet six
build >/dev/null
[ "$(branch built/good)" = "$c" ] || fail "a pinned host moved with main"
pass "a pinned host stays while main moves"

git rm -q pins.json && git commit -qm "release good" && git push -q origin HEAD:main
rev7=$(git rev-parse HEAD)
build >/dev/null
d=$(branch built/good)
[ "$(git -C "$tmp/origin.git" rev-parse "$d^{tree}")" = "$(git -C "$tmp/origin.git" rev-parse "$rev7^{tree}")" ] ||
  fail "released, built/good does not have main's files"
git -C "$tmp/origin.git" merge-base --is-ancestor "$c" "$d" || fail "released, built/good went back"
pass "a released host follows main again, forward"

out=$(build)
[ "$out" = "exit=1" ] || [ "$out" = "exit=0" ] || fail "rebuilt without being asked: $out"
touch "$tmp/retry"
out=$(build)
grep -q "vex: building again, as asked" <<<"$out" || fail "retry not done: $out"
[ ! -e "$tmp/retry" ] || fail "retry file left behind"
[ "$(branch built/good)" = "$d" ] || fail "a retry of the same commit moved built/good"
pass "a retry builds the same commit again"

# A preview: an update on vex/update is built for every host, nothing published.
here=$(git rev-parse --abbrev-ref HEAD)
git checkout -q -b update
PUSH_TO=vex/update fleet eight
upd=$(git rev-parse HEAD)
git checkout -q "$here"
echo "$upd" >"$tmp/preview"
out=$(build)
grep -q "vex: previewed ${upd:0:12}" <<<"$out" || fail "no preview: $out"
[ ! -e "$tmp/preview" ] || fail "preview file left behind"
[ "$(branch built/good)" = "$d" ] || fail "a preview published built/good"
p=$(cat "$tmp/state/preview.json")
jq -e --arg r "$upd" '.rev == $r and (.running | not) and .finishedAt != null
  and .hosts.good.result == "built" and (.hosts.good.diff | type) == "array" and (.hosts.good.sizeDelta | type) == "number"
  and .hosts.good.reboot == false and .hosts.good.packages == 1
  and (.hosts.good.diff | join("\n") | test("New store paths \\(1\\):\n  good"))
  and .hosts.bad.result == "failed" and (.hosts.bad.log | join("\n") | test("kaboom"))
  and .hosts.broken.result == "failed" and .hosts.arm.result == "skipped"' <<<"$p" >/dev/null || fail "preview.json: $p"
pass "a preview builds every host at the update and publishes nothing"

echo "{\"good\": {\"rev\": \"$rev7\", \"by\": \"test\"}}" >pins.json
git add pins.json && git commit -qm "hold good" && git push -q origin HEAD:main
build >/dev/null
echo "$upd" >"$tmp/preview"
build >/dev/null
jq -e '.hosts.good.result == "held"' "$tmp/state/preview.json" >/dev/null || fail "a held host was previewed: $(cat "$tmp/state/preview.json")"
pass "a held host is left out of a preview"

echo '{ outputs = _: throw "bad flake"; }' >flake.nix
git commit -qam "broken flake" && git push -q origin HEAD:main
out=$(build)
if ! grep -q "exit=1" <<<"$out" || ! grep -q "the fleet flake does not evaluate" <<<"$out"; then
  fail "a broken flake should fail the run: $out"
fi
pass "a flake that doesn't evaluate fails the run"
