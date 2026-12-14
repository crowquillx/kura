#!/usr/bin/env bash
# Prints the section of CHANGELOG.md for one version, without its heading.
#
#   scripts/changelog.sh 0.1.0        # the "## [0.1.0]" section
#   scripts/changelog.sh v0.1.0       # the same
#   scripts/changelog.sh Unreleased
#
# Exits 1 when the section does not exist or is empty, so that a release
# cannot be published without notes.
set -euo pipefail

version=${1:?usage: changelog.sh VERSION [FILE]}
version=${version#v}
file=${2:-"$(dirname "${BASH_SOURCE[0]}")/../CHANGELOG.md"}

section=$(awk -v want="[$version]" '
  /^## / {
    if (found) exit
    if (index($0, "## " want) == 1) { found = 1; next }
  }
  # Link reference definitions at the foot of the file end a section too.
  found && /^\[[^]]+\]: / { exit }
  found { print }
' "$file")

# Trim leading and trailing blank lines.
section=$(printf '%s\n' "$section" | sed -e '/./,$!d' | tac | sed -e '/./,$!d' | tac)

if [[ -z $section ]]; then
  echo "error: no section \"## [$version]\" with content in $file" >&2
  exit 1
fi
printf '%s\n' "$section"
