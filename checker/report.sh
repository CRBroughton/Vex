#!/usr/bin/env bash
# Prints the isolation checker's findings as Markdown. Report-only: exits 0
# whatever it finds, and non-zero only if the evaluation itself fails.
#
#   checker/report.sh            # from the repo root
set -euo pipefail

cd "$(dirname "$0")/.."

json=$(nix eval --impure --json --file checker/direct.nix)

echo "## Vex isolation report"
echo
echo "Writes each module file makes outside its \`vex.*\` namespace. Report-only for now."
echo
jq -r '
  "| Module file | Scope | Writes outside vex.* | Priority overrides outside vex.* | Upstream imports |",
  "|---|---|---|---|---|",
  (.[] | "| `\(.file)` | \(.scope) | \(if .outside == [] then "none" else (.outside | map("`" + .path + "`") | join(", ")) end) | \(if .priorityOutside == [] then "none" else (.priorityOutside | map("`\(.path)` (\(.priority))") | join(", ")) end) | \(.imports | map(select(. == "<upstream module>")) | length) |")
' <<<"$json"
echo
jq -r '
  "**\(length)** module files, **\(map(select(.outside != [])) | length)** writing outside their namespace (\(map(.outside | length) | add) paths), **\(map(.priorityOutside | length) | add)** priority overrides outside a namespace."
' <<<"$json"
