#!/usr/bin/env bash
# Keeps each modules/<name>/manifest.json `options` block in sync with the
# module's Nix option declarations, and validates every manifest against
# schema/manifest.schema.json, and the playground's vex.json files against
# schema/host.schema.json and schema/user.schema.json.
#
#   checker/manifests.sh          # check: fail if any manifest is stale or invalid
#   checker/manifests.sh --write  # regenerate the options blocks
set -euo pipefail

cd "$(dirname "$0")/.."

write=false
[ "${1:-}" = "--write" ] && write=true

generated=$(nix eval --impure --json --file checker/manifest-options.nix)
stale=()

for manifest in modules/*/manifest.json; do
  name=$(basename "$(dirname "$manifest")")
  updated=$(jq --argjson all "$generated" --arg name "$name" '.options = $all[$name]' "$manifest")
  if [ "$updated" != "$(jq . "$manifest")" ]; then
    if $write; then
      printf '%s\n' "$updated" >"$manifest"
      echo "updated $manifest"
    else
      stale+=("$manifest")
    fi
  fi
done

check-jsonschema --schemafile schema/manifest.schema.json modules/*/manifest.json

# Data files in the playground and the fleet template.
check-jsonschema --schemafile schema/host.schema.json playground/hosts/*/vex.json templates/fleet/hosts/*/vex.json
check-jsonschema --schemafile schema/user.schema.json playground/users/*/vex.json templates/fleet/users/*/vex.json

if [ "${#stale[@]}" -gt 0 ]; then
  echo "stale options in: ${stale[*]}" >&2
  echo "run 'just manifests' and commit the result" >&2
  exit 1
fi
