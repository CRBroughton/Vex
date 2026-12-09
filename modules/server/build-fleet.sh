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
#   VEX_RETRY_FILE build again even if the branch has not moved, when this file exists;
#                  the builder removes it (optional; the hub's retry writes it)
#   VEX_PREVIEW_FILE holds a commit to build every host at without publishing
#                  anything: a fleet update waiting for an OK. The result, with
#                  what changes on each host, goes to VEX_STATE_DIR/preview.json
#                  and the file is removed (optional; the hub writes it)
#
# pins.json at the branch's head holds machines at a commit of their own
# (hold, rollback): {"<host>": {"rev": "<commit>", ...}}. Such a machine is
# built and published at that commit, not the head.
#
# built/<host> only ever moves forward, because comin refuses a branch that
# went back ("hard reset"). Going back to an older commit, or forward again
# after one, publishes a merge of the branch's head and the commit, with the
# commit's files: comin deploys exactly that commit's system.
#
# Writes VEX_STATE_DIR/status.json for the fleet hub: the newest commit, the
# run in progress, each host's last result (with its log tail on failure)
# and, under deploy, each host's newest published system: its commit and
# store path, which the hub tells agents that deploy themselves to run.

# jq programs are single-quoted on purpose.
# shellcheck disable=SC2016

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

# status.json, read by the fleet hub (vex hub) to show what the builder is
# doing: the run in progress and each host's last result. Written whole and
# renamed into place, so a reader never sees half a file.
status="$VEX_STATE_DIR/status.json"
now() { date -u +%Y-%m-%dT%H:%M:%SZ; }
status_update() {
  local current
  current=$(cat "$status" 2>/dev/null || echo '{}')
  jq "$@" <<<"$current" >"$status.tmp" && mv "$status.tmp" "$status"
}
# host_status HOST RESULT [LOGFILE]: at the host's commit ($target, or the
# head), and what was published to built/<host> ($published).
host_status() {
  local log='[]'
  if [ -n "${3:-}" ] && [ -s "$3" ]; then
    log=$(tail -n 30 "$3" | jq -R . | jq -s .)
  fi
  status_update --arg h "$1" --arg r "$2" --arg rev "${target:-$rev}" --arg c "${published:-}" \
    --arg at "$(now)" --argjson log "$log" \
    '.hosts[$h] = {rev: $rev, result: $r, at: $at, log: $log} + (if $c != "" then {commit: $c} else {} end)'
}

# deployable HOST OUT: at the host's commit ($target), the system agents
# that deploy themselves run; built for the branch at $rev (the hub hands
# out only what was built for the newest).
deployable() {
  status_update --arg h "$1" --arg rev "$target" --arg main "$rev" --arg out "$2" --arg at "$(now)" \
    --arg m "$(git -C "$repo" log -1 --format=%s "$target")" \
    '.deploy[$h] = {rev: $rev, main: $main, message: $m, out: $out, at: $at}'
}

# publish HOST COMMIT: moves built/HOST forward to COMMIT's files and prints
# what built/HOST now points at.
publish() {
  local host=$1 want=$2 head commit
  git -C "$repo" fetch --quiet origin "+refs/heads/built/$host:refs/remotes/origin/built/$host" 2>/dev/null || true
  head=$(git -C "$repo" rev-parse --quiet --verify "refs/remotes/origin/built/$host" || true)
  commit=$want
  if [ -n "$head" ] && ! git -C "$repo" merge-base --is-ancestor "$head" "$want"; then
    if [ "$(git -C "$repo" rev-parse "$head^{tree}")" = "$(git -C "$repo" rev-parse "$want^{tree}")" ] &&
      git -C "$repo" merge-base --is-ancestor "$want" "$head"; then
      commit=$head # there already
    else
      commit=$(GIT_AUTHOR_NAME="vex builder" GIT_AUTHOR_EMAIL=builder@vex GIT_COMMITTER_NAME="vex builder" \
        GIT_COMMITTER_EMAIL=builder@vex git -C "$repo" commit-tree "$want^{tree}" -p "$head" -p "$want" \
        -m "vex: $host runs $want")
    fi
  fi
  if [ "$commit" != "$head" ]; then
    git -C "$repo" push --quiet origin "$commit:refs/heads/built/$host" || return 1
  fi
  echo "$commit"
}

# preview REV: builds every host at REV, a commit of the vex/update branch,
# publishing nothing, and writes preview.json: per host the result, what
# changes against the system it was last built with (nix store
# diff-closures), the closure's size change, and whether its kernel changes
# (a reboot). Held hosts (pins.json) are not built: the update passes them.
preview() {
  local prev=$1 out="$VEX_STATE_DIR/preview.json" plog flake names host system cur new diff
  pupdate() {
    jq "$@" <"$out" >"$out.tmp" && mv "$out.tmp" "$out"
  }
  jq -n --arg rev "$prev" --arg at "$(now)" '{rev: $rev, startedAt: $at, running: true, hosts: {}}' >"$out"
  echo "vex: previewing ${prev:0:12}"
  if ! git -C "$repo" fetch --quiet origin "+refs/heads/vex/update:refs/remotes/origin/vex/update" ||
    ! git -C "$repo" cat-file -e "$prev^{commit}" 2>/dev/null; then
    pupdate --arg at "$(now)" '.running = false | .finishedAt = $at | .error = "the update commit is not on the vex/update branch"'
    rm -f "$VEX_PREVIEW_FILE"
    return 0
  fi
  plog=$(mktemp -d)
  flake="git+file://$repo?rev=$prev"
  if ! names=$(nix eval --json "$flake#nixosConfigurations" --apply builtins.attrNames 2>"$plog/flake"); then
    pupdate --arg at "$(now)" --arg e "$(tail -n 20 "$plog/flake")" '.running = false | .finishedAt = $at | .error = "the fleet flake does not evaluate: " + $e'
    rm -rf "$plog" "$VEX_PREVIEW_FILE"
    return 0
  fi
  pins=$(git -C "$repo" show "$rev:pins.json" 2>/dev/null || echo '{}')
  phost() { # phost HOST RESULT [LOGFILE] [extra jq object]
    local log='[]' extra=${4:-}
    [ -n "$extra" ] || extra='{}'
    if [ -n "${3:-}" ] && [ -s "$3" ]; then
      log=$(tail -n 30 "$3" | jq -R . | jq -s .)
    fi
    pupdate --arg h "$1" --arg r "$2" --argjson log "$log" --argjson x "$extra" '.hosts[$h] = {result: $r, log: $log} + $x'
  }
  while read -r host; do
    if [ -n "$(jq -r --arg h "$host" '.[$h].rev // empty' <<<"$pins")" ]; then
      phost "$host" held
      continue
    fi
    if [ -n "${VEX_HOSTS:-}" ] && [[ " $VEX_HOSTS " != *" $host "* ]]; then
      continue
    fi
    if ! system=$(nix eval --raw "$flake#nixosConfigurations.\"$host\".pkgs.stdenv.hostPlatform.system" 2>"$plog/$host"); then
      phost "$host" failed "$plog/$host"
      continue
    fi
    if [[ " $VEX_SYSTEMS " != *" $system "* ]]; then
      phost "$host" skipped
      continue
    fi
    phost "$host" building
    mkdir -p "$roots/preview"
    if ! nix build --out-link "$roots/preview/$host" \
      "$flake#nixosConfigurations.\"$host\".config.system.build.toplevel" 2>"$plog/$host"; then
      phost "$host" failed "$plog/$host"
      continue
    fi
    new=$(readlink -f "$roots/preview/$host")
    # What the host was last built with: its newest GC root.
    cur=$(find "$roots/$host" -mindepth 1 -maxdepth 1 -printf '%f\n' 2>/dev/null | sort -r | head -n 1)
    if [ -z "$cur" ]; then
      phost "$host" built "" '{"new": true}'
      continue
    fi
    cur=$(readlink -f "$roots/$host/$cur")
    if [ "$cur" = "$new" ]; then
      phost "$host" built "" '{"packages": 0, "sizeDelta": 0, "reboot": false}'
      continue
    fi
    # diff-closures names version and size changes; a package rebuilt at the
    # same version and size (e.g. vex itself) only shows as a new store path.
    nix path-info -r "$cur" 2>/dev/null | sort >"$plog/cur.paths" || true
    nix path-info -r "$new" 2>/dev/null | sort >"$plog/new.paths" || true
    comm -13 "$plog/cur.paths" "$plog/new.paths" | sed -E 's|^/nix/store/[a-z0-9]{32}-||' | sort -u >"$plog/changed"
    {
      nix store diff-closures "$cur" "$new" 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g' || true
      if [ -s "$plog/changed" ]; then
        echo ""
        echo "New store paths ($(wc -l <"$plog/changed")):"
        sed 's/^/  /' "$plog/changed"
      fi
    } >"$plog/diff.all"
    head -n 400 "$plog/diff.all" >"$plog/diff"
    diff=$(jq -R . <"$plog/diff" | jq -s .)
    size() { nix path-info -S "$1" 2>/dev/null | awk '{print $2}' | grep . || echo 0; }
    reboot=false
    if [ "$(readlink -f "$cur/kernel" 2>/dev/null)" != "$(readlink -f "$new/kernel" 2>/dev/null)" ]; then
      reboot=true
    fi
    phost "$host" built "" "$(jq -n --argjson d "$diff" --argjson s "$(($(size "$new") - $(size "$cur")))" --argjson r "$reboot" \
      --argjson n "$(wc -l <"$plog/changed")" '{diff: $d, packages: $n, sizeDelta: $s, reboot: $r}')"
  done < <(jq -r '.[]' <<<"$names")
  pupdate --arg at "$(now)" '.running = false | .finishedAt = $at'
  echo "vex: previewed ${prev:0:12}"
  rm -rf "$plog" "$VEX_PREVIEW_FILE"
}

# Every run, so the hub can tell the builder is alive and which commit is newest.
status_update --arg rev "$rev" --arg at "$(now)" '.main = $rev | .checkedAt = $at'

retry=
if [ -n "${VEX_RETRY_FILE:-}" ] && [ -e "$VEX_RETRY_FILE" ]; then
  rm -f "$VEX_RETRY_FILE"
  retry=1
  echo "vex: building again, as asked"
fi
if [ -z "$retry" ] && [ "$rev" = "$(cat "$VEX_STATE_DIR/last-rev" 2>/dev/null || true)" ]; then
  # Nothing new to build: a preview, if one is asked for.
  if [ -n "${VEX_PREVIEW_FILE:-}" ] && [ -s "$VEX_PREVIEW_FILE" ]; then
    preview "$(tr -d '[:space:]' <"$VEX_PREVIEW_FILE")"
  fi
  exit 0
fi
pins=$(git -C "$repo" show "$rev:pins.json" 2>/dev/null || echo '{}')
# target_of HOST: the commit HOST is built at.
target_of() {
  local pinned
  pinned=$(jq -r --arg h "$1" '.[$h].rev // empty' <<<"$pins" 2>/dev/null || true)
  if [ -n "$pinned" ] && git -C "$repo" cat-file -e "$pinned^{commit}" 2>/dev/null; then
    git -C "$repo" rev-parse "$pinned"
  else
    echo "$rev"
  fi
}

flake="git+file://$repo?rev=$rev"
short=${rev:0:12}
echo "vex: building $VEX_BRANCH at $short"
status_update --arg rev "$rev" --arg at "$(now)" '.run = {rev: $rev, startedAt: $at, running: true, error: ""}'
logs=$(mktemp -d)
# Whatever happens below, the run is over when the script exits.
finish() {
  status_update --arg at "$(now)" '.run.running = false | .run.finishedAt = $at'
  rm -rf "$logs"
}
trap finish EXIT

if [ -n "${VEX_HOSTS:-}" ]; then
  read -ra candidates <<<"$VEX_HOSTS"
else
  # Names only: evaluating every host here would let one broken host hide
  # all the others. (Not a process substitution: its failure would be lost.)
  if ! names=$(nix eval --json "$flake#nixosConfigurations" --apply builtins.attrNames); then
    echo "vex: FAILED: the fleet flake does not evaluate at $short" >&2
    status_update --arg e "the fleet flake does not evaluate" '.run.error = $e'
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
  target=$(target_of "$host")
  published=
  # pkgs' platform is always set, unlike config.nixpkgs.hostPlatform.
  if ! system=$(nix eval --raw "git+file://$repo?rev=$target#nixosConfigurations.\"$host\".pkgs.stdenv.hostPlatform.system" 2>"$logs/$host"); then
    cat "$logs/$host" >&2
    echo "vex: FAILED $host at $short (does not evaluate)" >&2
    host_status "$host" failed "$logs/$host"
    failed+=("$host")
  elif [[ " $VEX_SYSTEMS " == *" $system "* ]]; then
    hosts+=("$host")
  else
    echo "vex: skipping $host ($system)"
    host_status "$host" skipped
  fi
done

for host in "${hosts[@]}"; do
  target=$(target_of "$host")
  published=
  hshort=${target:0:12}
  mkdir -p "$roots/$host"
  host_status "$host" building
  # stderr goes to the journal live and to a file for status.json. A pipeline,
  # not a process substitution: bash waits for tee, and pipefail keeps nix's
  # exit status.
  if { nix build --out-link "$roots/$host/$stamp" \
    "git+file://$repo?rev=$target#nixosConfigurations.\"$host\".config.system.build.toplevel" 2>&1 >&3 |
    tee "$logs/$host" >&2; } 3>&1; then
    echo "vex: built $host at $hshort"
    host_status "$host" built
    # Agents with vex.agent.waitForBuild follow built/<host>: they only see
    # this commit now that its system is in the cache.
    if [ -n "${VEX_PUBLISH:-}" ]; then
      if published=$(publish "$host" "$target"); then
        echo "vex: published built/$host at $hshort"
        host_status "$host" published
        deployable "$host" "$(readlink -f "$roots/$host/$stamp")"
      else
        published=
        echo "vex: FAILED to publish built/$host at $hshort" >&2
        host_status "$host" unpublished
        failed+=("$host")
        unpublished=1
      fi
    else
      deployable "$host" "$(readlink -f "$roots/$host/$stamp")"
    fi
    # Oldest first by name (names start with a UTC timestamp); drop all but the newest VEX_KEEP.
    find "$roots/$host" -mindepth 1 -maxdepth 1 -printf '%f\n' | sort -r |
      tail -n +"$((VEX_KEEP + 1))" | while read -r old; do rm -f "$roots/$host/$old"; done
  else
    echo "vex: FAILED $host at $hshort" >&2
    host_status "$host" failed "$logs/$host"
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
