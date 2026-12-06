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
echo "What each module file writes, checked against its manifest (\`owns\`, \`contributes\`). Package lists, assertions and warnings are always allowed. Report-only for now."
echo
jq -r '
  def paths: if . == [] then "none" else map("`" + .path + "`") | join(", ") end;
  "| Module file | Undeclared writes | Other modules'"'"' vex.* options | Undeclared contributions | Priority overrides outside vex.* |",
  "|---|---|---|---|---|",
  (.files[] | "| `\(.file)` | \(.undeclared | paths) | \(.foreign | paths) | \(.undeclaredContrib | paths) | \(if .priorityOutside == [] then "none" else (.priorityOutside | map("`\(.path)` (\(.priority))") | join(", ")) end) |")
' <<<"$json"
echo
jq -r '
  if .conflicts == [] then "No ownership conflicts between manifests."
  else "**Ownership conflicts:**\n" + (.conflicts | map("- \(.modules | join(" and ")) both own `\(.patterns[0])` / `\(.patterns[1])`") | join("\n"))
  end
' <<<"$json"
echo
jq -r '
  .files as $f |
  "**\($f | length)** module files; **\($f | map(.undeclared | length) | add)** undeclared writes, **\($f | map(.foreign | length) | add)** writes to other modules'"'"' options, **\($f | map(.undeclaredContrib | length) | add)** undeclared contributions, **\($f | map(.priorityOutside | length) | add)** priority overrides outside a namespace, **\(.conflicts | length)** ownership conflicts."
' <<<"$json"
