# Builds every host of the fleet repo whenever its branch moves, so the
# server's binary cache already holds each machine's system before the
# machine's agent asks for it. Configured through the environment:
#
#   VEX_REPO       git URL of the fleet repo (required)
#   VEX_BRANCH     branch to follow (required)
#   VEX_STATE_DIR  clone, GC roots and last built revision live here (required)
#   VEX_KEEP       builds to keep per host (required)
#   VEX_SYSTEMS    space-separated systems this server builds, e.g. "x86_64-linux" (required)
#   VEX_HOSTS      space-separated hosts to build; empty means every host whose system is in VEX_SYSTEMS
#   VEX_SSH_KEY    SSH deploy key for a private repo, or with write access for VEX_PUBLISH (optional)
#   VEX_PUBLISH    non-empty: after building a host, push the commit to built/<host> (optional)

set -euo pipefail

: "${VEX_REPO:?}" "${VEX_BRANCH:?}" "${VEX_STATE_DIR:?}" "${VEX_KEEP:?}" "${VEX_SYSTEMS:?}"

repo="$VEX_STATE_DIR/repo"
roots="$VEX_STATE_DIR/gcroots"

if [ -n "${VEX_SSH_KEY:-}" ]; then
  export GIT_SSH_COMMAND="ssh -i $VEX_SSH_KEY -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new"
fi

if [ ! -d "$repo/.git" ]; then
  git clone --quiet --no-checkout "$VEX_REPO" "$repo"
fi
# Follow VEX_REPO even when it changed since the clone (e.g. https -> SSH
# for publishing): otherwise fetches and pushes keep using the old URL.
git -C "$repo" remote set-url origin "$VEX_REPO"
git -C "$repo" fetch --quiet origin "$VEX_BRANCH"
rev=$(git -C "$repo" rev-parse FETCH_HEAD)

if [ "$rev" = "$(cat "$VEX_STATE_DIR/last-rev" 2>/dev/null || true)" ]; then
  exit 0
fi

flake="git+file://$repo?rev=$rev"
short=${rev:0:12}
echo "vex: building $VEX_BRANCH at $short"

if [ -n "${VEX_HOSTS:-}" ]; then
  read -ra candidates <<<"$VEX_HOSTS"
else
  # Names only: evaluating every host here would let one broken host hide
  # all the others. (Not a process substitution: its failure would be lost.)
  if ! names=$(nix eval --json "$flake#nixosConfigurations" --apply builtins.attrNames); then
    echo "vex: FAILED: the fleet flake does not evaluate at $short" >&2
    echo "$rev" >"$VEX_STATE_DIR/last-rev"
    exit 1
  fi
  mapfile -t candidates < <(jq -r '.[]' <<<"$names")
fi

unpublished=
stamp="$(date -u +%Y%m%dT%H%M%SZ)-$short"
failed=()
hosts=()
for host in "${candidates[@]}"; do
  # pkgs' platform is always set, unlike config.nixpkgs.hostPlatform.
  if ! system=$(nix eval --raw "$flake#nixosConfigurations.\"$host\".pkgs.stdenv.hostPlatform.system"); then
    echo "vex: FAILED $host at $short (does not evaluate)" >&2
    failed+=("$host")
  elif [[ " $VEX_SYSTEMS " == *" $system "* ]]; then
    hosts+=("$host")
  else
    echo "vex: skipping $host ($system)"
  fi
done

for host in "${hosts[@]}"; do
  mkdir -p "$roots/$host"
  if nix build --out-link "$roots/$host/$stamp" \
    "$flake#nixosConfigurations.\"$host\".config.system.build.toplevel"; then
    echo "vex: built $host at $short"
    # Agents with vex.agent.waitForBuild follow built/<host>: they only see
    # this commit now that its system is in the cache. Forced, because the
    # branch is derived state: it follows main even across a history rewrite.
    if [ -n "${VEX_PUBLISH:-}" ]; then
      if git -C "$repo" push --quiet --force origin "$rev:refs/heads/built/$host"; then
        echo "vex: published built/$host at $short"
      else
        echo "vex: FAILED to publish built/$host at $short" >&2
        failed+=("$host")
        unpublished=1
      fi
    fi
    # Oldest first by name (names start with a UTC timestamp); drop all but the newest VEX_KEEP.
    find "$roots/$host" -mindepth 1 -maxdepth 1 -printf '%f\n' | sort -r |
      tail -n +"$((VEX_KEEP + 1))" | while read -r old; do rm -f "$roots/$host/$old"; done
  else
    echo "vex: FAILED $host at $short" >&2
    failed+=("$host")
  fi
done

# Recorded even when a host fails: a broken commit is not retried every tick,
# only when the branch moves again. Not when a publish failed (e.g. network):
# the next tick retries, and the builds are already in the store.
if [ -z "$unpublished" ]; then
  echo "$rev" >"$VEX_STATE_DIR/last-rev"
fi

if [ "${#failed[@]}" -gt 0 ]; then
  echo "vex: failed hosts at $short: ${failed[*]}" >&2
  exit 1
fi
